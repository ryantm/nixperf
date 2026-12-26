# Real-World Nix Build Performance Case Study {#build-case-study}

This case study documents end-to-end Nix **build-time** dogfooding and verified build optimization using `nixperf`'s build-performance suite (`internal/closure.AuditPlan`, `internal/buildfix.TraceFindings` + `PlanFixes` + `VerifyDrvParity`, and `internal/buildprof.Run` + `AnalyzeLog` + `CompareBuilds`) across three real repositories — **`nixperf`** itself, a live multi-host NixOS fleet (**`/home/ryantm/p/nixfiles`**, 5,022 derivations for `home1`), and upstream **`nixpkgs`** (`hello`, `jq`, `cmake`, `ripgrep`) — plus three self-contained, reproducible Nix build optimization benchmarks in [`benchmarks/build_dogfood/`](https://github.com/ryantm/nixperf/tree/main/benchmarks/build_dogfood) ([`results.json`](https://github.com/ryantm/nixperf/blob/main/benchmarks/build_dogfood/results.json)).

Every measurement below was collected **live** on Determinate Nix `2.35.6` (`Linux x86_64`, 20 CPU cores) against pinned `nixpkgs`, backed by **`VerifyDrvParity`** checks and **byte-for-byte output SHA-256 + runtime stdout parity** on all 3 optimization cases.

---

## Executive Summary

| Optimization Case | Rule | Key Metric | Before | After | Measured Improvement | Parity Proof |
| --- | --- | --- | ---: | ---: | --- | --- |
| **Case 1: Unfiltered `src = ./.` → `lib.fileset.toSource`** | [`BLD001`](#bld001) | Post-`README.md`-edit build phase & wall time | `225.03 ms` build / `1,742.89 ms` wall (`0%` cache hit, `.drv` changed) | **`0.00 ms` build / `245.85 ms` wall (`100%` cache hit, identical `.drv`)** | **`-100.0%` build phase**, **`-85.89%` wall time (`7.09×` faster)** | `VerifyDrvParity` PASS; identical binary SHA-256 `ba02cb1b437da89b` |
| **Case 2: Missing `enableParallelBuilding = true`** | [`BLD005`](#bld005) | 20-TU C project (median of 3 live `--rebuild` runs on 20 cores) | `9,159.23 ms` `buildPhase` / `9,585.51 ms` wall | **`2,033.04 ms` `buildPhase` / `2,434.05 ms` wall** | **`-77.80%` `buildPhase` (`4.51×`)**, **`-76.61%` critical path (`4.28×`)**, **`-74.61%` wall (`3.94×`)** | `VerifyDrvParity` PASS; identical binary SHA-256 `894f2122c4337254` |
| **Case 3: Full `stdenv` → `stdenvNoCC`** | [`BLD006`](#bld006) | Build-env closure & median build time (3 live `--rebuild` runs) | `412.44 MiB` (`59` paths) / `140.78 ms` build / `421.71 ms` wall | **`78.94 MiB` (`46` paths) / `107.28 ms` build / `382.17 ms` wall** | **`-333.50 MiB` (`-80.86%`, `5.22×` smaller)**, **13 toolchain paths dropped**, **`-23.80%` build time (`1.31×`)** | `VerifyDrvParity` PASS; identical 3-file tree SHA-256 `bbea818902949bbf` |

---

## 1. Real-World Repository Dogfooding (Zero-Build Plan Audits & Live Build Profile)

Running `closure.AuditPlan` (`nixperf build -plan-only` / `nixperf closure -audit`) inspects instantiated `.drv` ATerms across hundreds to thousands of derivations in milliseconds without building anything.

### Static `.drv` Plan Audit Across Real Targets

| Target | Total `.drv`s | Inspect Time | Audit Time | Total Findings | Auto-Fixable | Notable Findings |
| --- | ---: | ---: | ---: | ---: | ---: | --- |
| `nixperf#default` | `662` | `117.8 ms` | `59.3 ms` | `370` | `139` | **`0` `BLD001`** (uses `lib.fileset.toSource`); **`1` `BLD012`** on `nixperf-0.1.0` (`CGO_ENABLED` not set to `0` despite no C libraries in `buildInputs`) |
| `nixfiles#home1` (NixOS toplevel) | `5,022` | `1,580.3 ms` | `666.9 ms` | `2,105` | `1,596` | 12 rules fired (`BLD001`: 9, `BLD003`: 593, `BLD005`: 278, `BLD006`: 25, `BLD008`: 579, `BLD011`: 71); 3-channel trace isolated **2,100 upstream** drvs from **5 local workspace hits** (`1 user`, `4 overlay`) and planned **2 dry-run patches** |
| `nixpkgs#hello` | `621` | `288.3 ms` | `63.3 ms` | `361` | `134` | `0` root findings; bootstrap/transitive findings (`BLD002`: 217, `BLD003`: 119, `BLD006`: 6, `BLD010`: 9) |
| `nixpkgs#jq` | `650` | `299.7 ms` | `68.2 ms` | `367` | `136` | `0` root findings (`BLD005`: 5, `BLD006`: 7, `BLD009`: 2, `BLD010`: 9 in closure) |
| `nixpkgs#cmake` | `735` | `328.0 ms` | `71.4 ms` | `378` | `145` | `0` root findings (`BLD005`: 9, `BLD008`: 7, `BLD011`: 1 in closure) |
| `nixpkgs#ripgrep` | `1,074` | `488.4 ms` | `114.4 ms` | `464` | `200` | **Root finding `BLD008`** on `ripgrep-16.0.0` (`doCheck = true` with cargo without `enableParallelChecking`); transitive `BLD005`: 27, `BLD011`: 10 |

### Real Dry-Run Source-Traced Auto-Fix on `/home/ryantm/p/nixfiles` (`home1`)

On the 5,022-derivation `home1` NixOS system closure, `buildfix.TraceFindings` + `PlanFixes` (dry-run, read-only) safely skipped all 2,100 upstream nixpkgs derivations and generated a parse-verified, pass-2 idempotent patch directly targeting a trivial glue derivation in `modules/emudhra.nix:17`:

```diff
--- a/modules/emudhra.nix
+++ b/modules/emudhra.nix
@@ -14,7 +14,7 @@
     extraCertificateFiles = config.security.pki.certificateFiles;
     extraCertificateStrings = config.security.pki.certificates;
   };
-  trustSource = pkgs.runCommand "fleet-ca-trust-source" { } ''
+  trustSource = pkgs.runCommand "fleet-ca-trust-source" { allowSubstitutes = false; preferLocalBuild = true; } ''
     mkdir -p $out/blocklist
     cp -r ${caCertificates.p11kit}/etc/ssl/trust-source/. $out/
     cp ${blocked} $out/blocklist/emudhra-compromised.pem
```

- **Verification**: `scope = "user"`, `match_method = "ast-index"`, `parse_ok = true`, `idempotent = true` — avoids remote binary-cache round-trip queries for a ~20 ms local file-copy derivation.

### Live Build Profile of `nixperf .#default` (`nix build --log-format internal-json --no-link --rebuild`)

Profiling `nixperf` building itself live (`buildprof.Run`, loading the full 662-node `.drv` DAG from `/nix/store`):

- **Total wall time**: `10,639.93 ms` (`eval_time_ms: 20.64 ms`, `build_phase_wall_ms: 10,568.25 ms`, `dag_node_count: 662`, `event_count: 97`)
- **Critical path (`dag`)**: `nixperf-0.1.0` — `10,568.25 ms`

| `stdenv` Phase | Duration | Share of Build |
| --- | ---: | ---: |
| `checkPhase` | `5,274.65 ms` | `50.10%` |
| `buildPhase` | `5,084.26 ms` | `48.30%` |
| `fixupPhase` | `119.39 ms` | `1.13%` |
| `unpackPhase` | `21.67 ms` | `0.21%` |
| `installPhase` | `10.33 ms` | `0.10%` |
| `updateAutotoolsGnuConfigScriptsPhase` | `6.44 ms` | `0.06%` |
| `configurePhase` | `5.60 ms` | `0.05%` |
| `patchPhase` | `4.97 ms` | `0.05%` |

---

## 2. Case 1 (`BLD001`): Cache-Busting Unfiltered `src = ./.` vs `lib.fileset.toSource`

**Harness**: [`benchmarks/build_dogfood/case1_clean_source/`](https://github.com/ryantm/nixperf/tree/main/benchmarks/build_dogfood/case1_clean_source) — a real C CLI (`bld001-hashcheck`, `Makefile` + `src/{main.c,hash.c,hash.h}`) alongside non-build documentation (`README.md`, `docs/architecture.md`).

### Diagnosis & Source-Traced Auto-Fix

`closure.AuditPlan` immediately catches `BLD001` on `before.nix` (`before_ws: artifacts=[README.md]`), `TraceFindings` resolves it via Channel 1 (`user / meta.position`) to `before.nix:5`, and `PlanFixes` emits a parse-verified, idempotent dry-run patch:

```diff
--- a/before.nix
+++ b/before.nix
@@ -3,7 +3,7 @@
 stdenv.mkDerivation {
   pname = "bld001-hashcheck";
   version = "1.0.0";
-  src = ./.;
+  src = lib.cleanSource ./.;
   makeFlags = [ "CC=${stdenv.cc.targetPrefix}cc" ];
   enableParallelBuilding = true;
```

> [!IMPORTANT]
> **Dogfooding Insight (`lib.cleanSource` vs `lib.fileset.toSource`)**: Testing BOTH fixes live revealed that `lib.cleanSource ./.` strips `.git`, editor backups, and `result*` symlinks, **but does NOT exclude `README.md` or `docs/`** — its `.drv` hash still changed on our `README.md` edit (`cxmxy2q5...` → `12s35w82...`). Switching to an explicit allowlist via `lib.fileset.toSource` (`after.nix`, including only `./Makefile` and `./src`) completely eliminates `BLD001` (`0` root findings) and guarantees **100% cache immunity** on documentation edits.

### Live Cache-Invalidation & Build Measurements (After Editing `README.md` & `docs/architecture.md`)

| Metric | Before (`src = ./.`) | Intermediate (`lib.cleanSource ./.`) | After (`lib.fileset.toSource`) | Delta (`Before` → `After`) |
| --- | --- | --- | --- | --- |
| Root `BLD001` Finding | `1` warning (`artifacts=[README.md]`) | `1` warning (`README.md` still copied) | **`0`** | Resolved |
| Initial `.drv` Hash | `qzvnyknx…-bld001-hashcheck-1.0.0.drv` | `cxmxy2q5…-bld001-hashcheck-1.0.0.drv` | `y6ffly4m…-bld001-hashcheck-1.0.0.drv` | — |
| Post-`README.md`-Edit `.drv` Hash | `dmqvm1yc…` (**CHANGED**) | `12s35w82…` (**CHANGED**) | **`y6ffly4m…` (IDENTICAL)** | **100% cache hit** |
| Local Builds Triggered | `1` (full recompile) | `1` (full recompile) | **`0`** | **`-1` build** |
| Derivation Build Phase Wall | `225.03 ms` (`buildPhase: 78.19 ms`, `fixupPhase: 46.10 ms`) | Rebuilds | **`0.00 ms`** | **`-225.03 ms` (`-100.0%`)** |
| End-to-End `nix build` Wall | `1,742.89 ms` | Rebuilds | **`245.85 ms`** | **`-1,497.04 ms` (`-85.89%`, `7.09×` faster)** |
| `buildprof.CompareBuilds` Verdict | — | — | **`improved`** | `critical_path_delta_pct = -100.0%` |
| Output Binary SHA-256 & Stdout | `ba02cb1b437da89b…` / `hashcheck=edf80ef21fad8cf5` | — | **`ba02cb1b437da89b…` / `hashcheck=edf80ef21fad8cf5`** | **100% byte-for-byte identical** |

Offline `buildprof.AnalyzeLog` verification on a timestamp-captured `internal-json` build log of `after.nix` (`--rebuild`) also succeeded with `dag_loaded = true` (`579` nodes) and `build_phase_wall_ms = 223.33 ms` (`buildPhase: 79.03 ms`, `fixupPhase: 47.77 ms`).

---

## 3. Case 2 (`BLD005`): Missing `enableParallelBuilding = true` on Multi-TU C Build

**Harness**: [`benchmarks/build_dogfood/case2_parallel_build/`](https://github.com/ryantm/nixperf/tree/main/benchmarks/build_dogfood/case2_parallel_build) — a 20-translation-unit C project (`src/tu_00.c`–`src/tu_19.c` + `src/main.c` + `Makefile`, compiled with `gcc -O2`) built live 3 times each with `nix build --log-format internal-json --no-link --rebuild` on a 20-core Linux host.

### Diagnosis & Source-Traced Auto-Fix

`closure.AuditPlan` flags `BLD005` on `before.nix` (`build_system=make, enableParallelBuilding=unset`), `TraceFindings` attributes it to `before.nix:5` (`user / meta.position`), and `PlanFixes` emits the exact single-line fix (`parse_ok = true`, `idempotent = true`):

```diff
--- a/before.nix
+++ b/before.nix
@@ -18,4 +18,5 @@
     install -m755 parallel-bench $out/bin/parallel-bench
     runHook postInstall
   '';
+  enableParallelBuilding = true;
 }
```

Re-auditing `after.nix` produces **`0` root findings**. `VerifyDrvParity` passes (`name_match = true`, `outputs_match = true`, `system_match = true`) with exact env delta `+[enableParallelBuilding=1, enableParallelChecking=1, enableParallelInstalling=1]`.

### Live Multi-Core Build Speedup & Phase Breakdown (Median of 3 `--rebuild` Runs)

| Metric | Before (Serial `-j1`) | After (`enableParallelBuilding = true`) | Delta | Speedup |
| --- | ---: | ---: | ---: | ---: |
| **Wall Time (3 runs, ms)** | `9,563.90 / 9,585.51 / 9,641.85` | `2,019.07 / 2,434.05 / 2,605.91` | — | — |
| **Median End-to-End Wall Time** | `9,585.51 ms` | **`2,434.05 ms`** | **`-7,151.46 ms` (`-74.61%`)** | **`3.94×` faster** |
| **Median Critical Path (`bld005-parallel-bench`)** | `9,304.52 ms` | **`2,176.06 ms`** | **`-7,128.46 ms` (`-76.61%`)** | **`4.28×` faster** |
| **`buildPhase` (Median)** | `9,159.23 ms` (`99.02%`) | **`2,033.04 ms` (`95.87%`)** | **`-7,126.19 ms` (`-77.80%`)** | **`4.51×` faster** |
| `fixupPhase` | `48.42 ms` | `46.99 ms` | `-1.43 ms` (`-2.95%`) | `1.03×` |
| `unpackPhase` | `16.39 ms` | `14.26 ms` | `-2.13 ms` (`-13.00%`) | `1.15×` |
| `configurePhase` | `9.58 ms` | `10.17 ms` | `+0.59 ms` (`+6.16%`) | — |
| `installPhase` | `6.37 ms` | `6.29 ms` | `-0.08 ms` (`-1.26%`) | — |
| `buildprof.CompareBuilds` Verdict | — | **`improved`** | — | — |
| Output Binary SHA-256 & Stdout | `894f2122c4337254…` / `parallel-bench=22686b1c27294ff2` | **`894f2122c4337254…` / `parallel-bench=22686b1c27294ff2`** | **100% byte-for-byte identical** | — |

---

## 4. Case 3 (`BLD006`): Unnecessary Full `stdenv` → `stdenvNoCC`

**Harness**: [`benchmarks/build_dogfood/case3_stdenv_nocc/`](https://github.com/ryantm/nixperf/tree/main/benchmarks/build_dogfood/case3_stdenv_nocc) — a pure shell script and JSON/TOML asset bundle (`bld006-asset-bundle`) with `dontConfigure = true; dontBuild = true;` and zero compiler usage.

### Diagnosis & Source-Traced Auto-Fix

`closure.AuditPlan` flags `BLD006` (`dontBuild=1, stdenv=stdenv-linux`), `TraceFindings` resolves it to `before.nix:5` (`user / meta.position`), and `PlanFixes` automatically adds `stdenvNoCC` to the top-level formal parameters and rewrites `stdenv.mkDerivation` → `stdenvNoCC.mkDerivation` (`parse_ok = true`, `idempotent = true`):

```diff
--- a/before.nix
+++ b/before.nix
@@ -1,6 +1,6 @@
-{ stdenv, lib }:
-
-stdenv.mkDerivation {
+{ stdenv, stdenvNoCC, lib }:
+
+stdenvNoCC.mkDerivation {
   pname = "bld006-asset-bundle";
   version = "1.0.0";
   src = lib.fileset.toSource {
```

Re-auditing `after.nix` produces **`0` root findings**. `VerifyDrvParity` passes (`name_match = true`, `outputs_match = true`, `system_match = true`), recording exact root `inputDrvs` swap:
- Removed: `5h52m0smx4wmlqidfqymb5xlpj5yrvqd-stdenv-linux.drv`
- Added: `8zy5xvcncihy3jdkaq376r8bh32h37lx-stdenv-linux-no-cc.drv`

### Build-Environment Closure & Live Build-Time Comparison (Median of 3 `--rebuild` Runs)

| Metric | Before (`stdenv.mkDerivation`) | After (`stdenvNoCC.mkDerivation`) | Delta | Improvement |
| --- | ---: | ---: | ---: | --- |
| **Build-Env Store Closure Size (`nix path-info -r -S`)** | `412.44 MiB` (`432,473,640 B`) | **`78.94 MiB` (`82,774,008 B`)** | **`-333.50 MiB`** | **`-80.86%` (`5.22×` smaller)** |
| **Build-Env Store Path Count (`nix-store -qR`)** | `59` store paths | **`46` store paths** | **`-13` paths** | Drops entire C/C++ toolchain |
| **Median Derivation Build Time (`critical_path_ms`)** | `140.78 ms` | **`107.28 ms`** | **`-33.50 ms`** | **`-23.80%` (`1.31×` faster)** |
| **Median End-to-End `nix build` Wall Time** | `421.71 ms` (`413.6 / 421.7 / 423.2`) | **`382.17 ms` (`377.7 / 382.2 / 383.7`)** | **`-39.54 ms`** | **`-9.38%`** |
| `fixupPhase` | `51.37 ms` | `45.76 ms` | `-5.61 ms` | `-10.92%` |
| `buildprof.CompareBuilds` Verdict | — | **`improved`** | — | — |
| Output 3-File Tree SHA-256 & Stdout | `bbea818902949bbf…` / `schema=128, policy=5` | **`bbea818902949bbf…` / `schema=128, policy=5`** | **100% byte-for-byte identical** | — |

**13 compiler/linker/header store paths dropped from the build environment**: `binutils-2.46`, `binutils-2.46-lib`, `binutils-wrapper-2.46`, `expand-response-params`, `gcc-16.2.0`, `gcc-wrapper-16.2.0`, `glibc-2.44-57-bin`, `glibc-2.44-57-dev`, `gmp-6.3.0`, `isl-0.20`, `libmpc-1.4.1`, `linux-headers-7.3`, `mpfr-4.2.2`.

> [!NOTE]
> Both `.drv` graphs report `579` total transitive `.drv`s because `nixpkgs` includes the same bootstrap `disallowedRequisites` reference set inside `stdenv-linux-no-cc.drv`. At realization/substitution time, however, Nix only fetches the realized output closures of direct `inputDrvs` — where `stdenvNoCC` cuts `333.50 MiB` (`-80.86%`) of compiler/linker downloads, skips `cc-wrapper`/`binutils-wrapper` setup hooks (`-23.80%` build time), and insulates the package from GCC/binutils mass-rebuild cascades.

---

## 5. Reproducing This Case Study

Every measurement and parity check can be reproduced locally from the `nixperf` repository:

```bash
# 1. Zero-build static plan audit + dry-run auto-fix preview on nixperf itself
nixperf build -plan-only -fix-dry-run .#default

# 2. Live build profiling + interactive HTML Gantt & Chrome Trace export
nixperf build -live -format json -out nixperf-build.json -- .#default --rebuild
nixperf build -from-log ci-build.log -format html -out build-report.html

# 3. Audit and compare Case 2 (BLD005) before vs after
NIXPKGS=$(nix eval --impure --raw --expr '(builtins.getFlake ".").inputs.nixpkgs.outPath')
nixperf build -plan-only -fix-dry-run -workspace benchmarks/build_dogfood/case2_parallel_build \
  --impure --expr "let pkgs = import $NIXPKGS {}; in pkgs.callPackage ./benchmarks/build_dogfood/case2_parallel_build/before.nix {}"

nixperf build -format json -out /tmp/before.json \
  --impure --expr "let pkgs = import $NIXPKGS {}; in pkgs.callPackage ./benchmarks/build_dogfood/case2_parallel_build/before.nix {}"
nixperf build -format json -out /tmp/after.json \
  --impure --expr "let pkgs = import $NIXPKGS {}; in pkgs.callPackage ./benchmarks/build_dogfood/case2_parallel_build/after.nix {}"
nixperf compare /tmp/before.json /tmp/after.json

# 4. Inspect full measured dataset (all 3 cases + repo dogfooding)
cat benchmarks/build_dogfood/results.json
```

---

## See also

[Build Performance & Auto-Fixing](#build-performance), [NixOS Evaluation Case Study](#nixos-case-study), [BLD001](#bld001), [BLD005](#bld005), [BLD006](#bld006), [BRT001](#brt001)
