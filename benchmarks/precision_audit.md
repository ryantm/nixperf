# Wave 9 Exhaustive 242-Rule Precision & Auto-Fix Safety Audit

**Date:** 2026-12-26  
**Tool Binary:** `nixperf` (Wave 9 HEAD, standalone build, default preset = all 242 rules `PERF001`–`PERF242`)  
**Corpora Scanned:**
- `nixpkgs` (`/home/ryantm/p/nixpkgs`): **45,995 `.nix` files** (119.87 MB), **1,171 ms**, **0 parse errors**, **21,162 diagnostics** across **165 firing rules** (77 zero-hit rules).
- `nixfiles` (`/home/ryantm/p/nixfiles`): **56 `.nix` files**, **0 parse errors**, **8 diagnostics** across **4 firing rules**.

Machine-readable per-rule audit data for all 242 rules: [`benchmarks/precision_audit.json`](precision_audit.json).

---

## 1. Executive Summary & Headline Metrics

| Metric | Value | Notes |
|---|---|---|
| Total rules audited | **242** (`PERF001`–`PERF242`) | 165 fired on `nixpkgs`; 77 had 0 hits |
| Manual source samples inspected | **786** real `nixpkgs` hits + **8** `nixfiles` hits | 10/rule for Top-30, 4–5/rule for medium-volume, 100% of hits for low-volume (1–4 hits) |
| Overall volume-weighted precision (`nixpkgs`) | **76.69%** (16,230 TP / 21,162 hits) | Dominated by 5–7 noisy rules |
| Precision excluding Top-5 FP rules (`PERF018`, `PERF093`, `PERF079`, `PERF090`, `PERF104`) | **98.14%** (15,375 TP / 15,667 hits) | Top-5 FP rules account for **94.1% of all FPs** (4,640 / 4,932) |
| Precision excluding Top-7 FP rules (+ `PERF023`, `PERF081`) | **99.18%** (15,290 TP / 15,417 hits) | Top-7 FP rules account for **97.4% of all FPs** (4,805 / 4,932) |
| Empirical precision (`nixfiles`) | **75.0%** (6 TP / 8 hits) | Both FPs are `PERF079` matching standalone formal default `pkgs ? import <nixpkgs> { }` |
| Genuine matcher/semantic FP rules (< 90% precision) | **17 rules** | 19 additional rules dipped below 90% solely because hits landed in `nixpkgs/lib/tests/` unit tests |
| Auto-fix parse-check pass rate (`nix-instantiate --parse`) | **99.97%** (2,969 / 2,970 across all 120 fix-emitting rules) | **1 parse failure**: `PERF002` (`safe=false`) introducing undefined `lib` |
| Multi-fix `-fix` stress test (30 files with overlapping edits) | **0 / 30 parse failures** (265 fixes applied) | Overlapping-edit resolver is syntactically sound |
| **CRITICAL `safe=true` semantic auto-fix bugs discovered** | **7 rules** (`PERF098`, `PERF152`, `PERF159`, `PERF164`, `PERF146`, `PERF161`, `PERF173`) | Pass `nix-instantiate --parse` cleanly but **silently corrupt runtime semantics** |
| Metadata `auto_fixable` mismatches | **5 rules** | `PERF058`, `PERF233` emit fixes with `auto_fixable=false`; `PERF066`, `PERF118`, `PERF231` emit 0 fixes with `auto_fixable=true` |
| Zero-hit rules verified functional | **76 / 77** | 72 fire on own `bad_example`; 4 require flake/cross-file context; **1 (`PERF043`) is shadowed by `PERF136`** |

---

## 2. Corpus Statistical Breakdown

### 2.1 Distribution by Severity, Category, and Evaluator Impact

| Dimension | Breakdown (Rules / `nixpkgs` Hits) |
|---|---|
| **Severity** | `info`: 90 rules / 15,248 hits (72.1%) · `warning`: 142 rules / 5,836 hits (27.6%) · `error`: 10 rules / 78 hits (0.4%) |
| **Category** | `nixpkgs`: 14 / 12,067 · `scope`: 1 / 3,081 · `evaluation`: 74 / 2,156 · `build`: 6 / 1,755 · `memory`: 99 / 1,315 · `complexity`: 28 / 587 · `io`: 18 / 185 · `nixos`: 1 / 15 · `algorithmic`: 1 / 1 *(anomalous singleton category on `PERF222`)* |
| **Evaluator Impact** | `both`: 166 / 19,556 (92.4%) · `iets-amplified`: 74 / 1,585 (7.5%) · `legacy-nix-only`: 1 (`PERF111`) / 21 (0.1%) · `nix-boehm-gc`: 1 (`PERF235`) / 0 |
| **Auto-Fixable** | Declared `auto_fixable: true`: 183 rules (121 fired on `nixpkgs`, 118 emitted fixes) · Declared `false` but emitted fixes: 2 (`PERF058`, `PERF233`) -> **120 fix-emitting rules** on `nixpkgs` |

### 2.2 `nixfiles` Audit (All 8 Diagnostics)

| # | Rule | Location | Verdict | Notes |
|---|---|---|---|---|
| 1 | `PERF079` | `flake.nix:53` | **FP** | Paired with standalone default arg in `tools/email-review/default.nix:1` |
| 2 | `PERF021` | `flake.nix:55` | **TP** | Loop-invariant `import ./home/nixpkgs-config.nix` inside `genAttrs` |
| 3 | `PERF021` | `flake.nix:56` | **TP** | Loop-invariant `import ./packages/no-rdp-overlay.nix` inside `genAttrs` |
| 4 | `PERF079` | `modules/common.nix:36` | **TP** | Parameterized `import ../packages/quickshell-pam-response.nix { inherit lib; }` repeated with identical args |
| 5 | `PERF111` | `modules/network.nix:47` | **TP** | 6 dynamic keys in `networking.hosts` (accurately tagged `legacy-nix-only`, `info`) |
| 6 | `PERF079` | `systems/nixarchy-desktop.nix:13` | **TP** | Same repeated `quickshell-pam-response.nix { inherit lib; }` call |
| 7 | `PERF102` | `systems/replit2.nix:181` | **TP** | `lib.all ... ([ "dm_crypt" "ecb" ] ++ config.boot.initrd.luks.cryptoModules)` |
| 8 | `PERF079` | `tools/email-review/default.nix:1` | **FP** | Standalone default formal parameter `{ pkgs ? import <nixpkgs> { } }:` |

---

## 3. Top-30 Highest-Volume Rules on `nixpkgs`

These 30 rules account for **19,820 / 21,162 diagnostics (93.7%)** on `nixpkgs`. At least 10 real source hits were manually inspected per rule (plus full-corpus programmatic breakdowns for high-FP rules).

| Rank | Rule | Name | Hits | Sev | AF | Sample TP/FP | Est. Prec. | Key Finding |
|---:|---|---|---:|---|---|---:|---:|---|
| 1 | `PERF022` | `mkderivation-rec` | 7,682 | info | N | 10/0 | 100.0% | Accurate (`buildPythonPackage` 5,584; `stdenv.mkDerivation` 1,255; `stdenvNoCC` 255; `buildGoModule` 214) |
| 2 | `PERF191` | `static-build-flag-helper` | 3,680 | info | Y | 10/0 | 100.0% | Accurate (`cmakeBool` 2,428; `cmakeFeature` 569; `enableFeature` 165); noisy stylistically in `recommended` |
| 3 | `PERF018` | `expensive-with-scope` | 3,081 | warning | N | 1/9 | **12.0%** | **MAJOR FP**: 2,287/3,081 (74.2%) flag leaf `with lib.maintainers;`/`with lib.licenses;`/`with types;` inside outer `with lib;` |
| 4 | `PERF093` | `fetch-unnecessary-dotgit-or-submodules` | 1,285 | info | N | 1/9 | **10.0%** | **MAJOR FP**: 1,169/1,285 (91.0%) are `fetchSubmodules = true` (needed by upstream); only 116 are `leaveDotGit = true` |
| 5 | `PERF079` | `repeated-cross-file-import-call` | 529 | warning | N | 2/8 | **20.0%** | **MAJOR FP**: 477/529 (90.2%) flag factory/builder imports called with DIFFERENT args across files + formal defaults |
| 6 | `PERF105` | `chained-string-plus` | 415 | info | N | 10/0 | 100.0% | Accurate 3–8 operator string `+` chains |
| 7 | `PERF090` | `mkderivation-missing-skip-phases` | 407 | info | N | 4/6 | **45.0%** | **NOTABLE FP**: 124/407 use `stdenvNoCC` (no CC toolchain), 56/407 already set `dontBuild = true`, 10 non-stdenv |
| 8 | `PERF038` | `chained-list-concat` | 365 | warning | Y | 10/0 | 100.0% | Accurate 6–11 `++` chains; **auto-fix drops `#` comments in 56/365 (15.3%) fixes** |
| 9 | `PERF126` | `lib-bool-to-string-over-if` | 249 | info | Y | 10/0 | 100.0% | Accurate; 249/249 fixes parsed cleanly |
| 10 | `PERF057` | `list-to-attrs-name-value-pair` | 232 | info | Y | 10/0 | 100.0% | Accurate; 232/232 fixes parsed cleanly |
| 11 | `PERF068` | `optional-helper-in-loop` | 210 | info | Y | 10/0 | 100.0% | Accurate; 210/210 fixes parsed cleanly |
| 12 | `PERF104` | `inline-attrset-dispatch-in-lambda` | 193 | warning | N | 3/7 | **35.0%** | **NOTABLE FP**: 118/193 (61.1%) are in top-level package `{ ... }:` / `finalAttrs:` lambdas evaluated once |
| 13 | `PERF023` | `lib-flatten-over-concat` | 161 | warning | Y | 4/6 | **39.0%** | **NOTABLE FP**: 98/161 (60.9%) flag Python `optional-dependencies` which may contain nested lists (only 4/161 emit fixes) |
| 14 | `PERF120` | `lib-singleton-over-list-literal` | 147 | info | Y | 10/0 | 100.0% | Accurate; 147/147 fixes parsed cleanly |
| 15 | `PERF175` | `complementary-optional-pair` | 139 | warning | Y | 10/0 | 100.0% | Accurate; 139/139 fixes parsed cleanly (drops comments in 15/139) |
| 16 | `PERF121` | `head-or-last-of-split-string` | 120 | warning | N | 10/0 | 100.0% | Accurate; mostly cold 1-shot derivations -> recommend `info` outside loops |
| 17 | `PERF027` | `length-empty-list-check` | 113 | info | N | 10/0 | 100.0% | Accurate |
| 18 | `PERF153` | `lib-flip-full-application` | 112 | info | Y | 10/0 | 100.0% | Accurate; 112/112 fixes parsed cleanly |
| 19 | `PERF070` | `strict-attrs-of-in-module-option` | 109 | info | N | 10/0 | 100.0% | Accurate `attrsOf (submodule/attrsOf/package)` |
| 20 | `PERF030` | `map-attrs-to-list-unused-key` | 102 | warning | Y | 10/0 | 100.0% | Accurate; 102/102 fixes parsed cleanly |
| 21 | `PERF196` | `lib-trivial-inline-helpers` | 102 | warning | Y | 10/0 | 100.0% | Accurate (94 `boolToYesNo`, 8 `mapNullable`); calibrate severity to `info` (matches `PERF126`) |
| 22 | `PERF112` | `unhoisted-lib-selects-in-loop` | 97 | info | N | 8/2 | **80.0%** | Minor FP: fires on 2 lazy assertion-msg lookups or inside shadowed local `forEach` |
| 23 | `PERF081` | `impure-eval-cache-buster` | 89 | warning | N | 2/8 | **25.0%** | **MAJOR FP**: 65/89 (73.0%) are formal default args `{ system ? builtins.currentSystem }:` in standalone tests |
| 24 | `PERF005` | `elem-in-loop` | 88 | warning | N | 9/1 | 90.0% | High precision (1/10 is constant-needle `elem "lit" list` that should be hoisted) |
| 25 | `PERF045` | `static-attr-path-helper` | 78 | warning | Y | 10/0 | 100.0% | Accurate; 78/78 fixes parsed cleanly and preserve `null`-safety |
| 26 | `PERF098` | `lib-foreach-over-map` | 72 | info | Y | 8/2 | **87.5%** | **CRITICAL UNSAFE AUTO-FIX**: 9/72 (12.5%) match locally shadowed `forEach` and corrupt code with `safe=true` |
| 27 | `PERF119` | `lib-replace-string-over-builtins` | 63 | info | Y | 10/0 | 100.0% | Accurate; 63/63 fixes parsed cleanly |
| 28 | `PERF095` | `single-attr-inherit-from-in-loop` | 45 | info | Y | 10/0 | 100.0% | Accurate; 45/45 fixes parsed cleanly |
| 29 | `PERF097` | `unused-value-attrset-traversal` | 44 | warning | Y | 10/0 | 100.0% | Accurate; 44/44 fixes parsed cleanly |
| 30 | `PERF064` | `lib-remove-over-filter` | 40 | info | Y | 10/0 | 100.0% | Accurate; 40/40 fixes parsed cleanly (properly alpha-renames `x` -> `x1`) |

---

## 4. Detailed False Positive Audit (All 17 Genuine FP Rules)

*(Note: 19 additional low-volume rules had sampled precision < 90% purely because `nixpkgs/lib/tests/misc.nix` and `lib/tests/modules/` intentionally call `lib.mkIf true`, `lib.splitString`, `lib.foldlAttrs`, `lib.versions.pad`, `lib.cartesianProduct`, etc. on constant inputs to unit-test those functions. Their AST matchers are accurate; users auditing `nixpkgs` should exclude `lib/tests/`.)*

### 4.1 High-Volume & Severe FP Rules

1. **`PERF018` (`expensive-with-scope`) — 3,081 hits, ~12% precision, `warning`**
   - **Examples:** `pkgs/top-level/perl-packages.nix:6192` (`license = with lib.licenses; [ artistic1 gpl1Plus ];`), `nixos/modules/services/networking/znc/default.nix:111` (`meta.maintainers = with maintainers; [ infinisil sorki ];`), `nixos/modules/services/networking/easytier.nix:73` (`type = with types; nullOr str;`).
   - **Root Cause:** 2,823/3,081 (91.6%) fire the "Nested `with` scope" branch whenever any inner `with` sits lexically under a file-top `with lib;`. 2,287/3,081 (74.2%) are tiny leaf `with` expressions wrapping literal lists or short type expressions with **zero lambdas/closures** inside.
   - **Wave 10 Fix:** For nested `with`, do not flag leaf `with` expressions whose body is a small literal list/value (<= 8 lines) containing no `LambdaExpr` or loop, OR whose namespace is a known metadata namespace (`*.maintainers`, `*.licenses`, `*.platforms`, `*.sourceTypes`, `types`). Flag only the outer wide `with` (already flagged) or inner `with`s that enclose lambdas/loops or span > 15 lines.

2. **`PERF093` (`fetch-unnecessary-dotgit-or-submodules`) — 1,285 hits, ~10% precision, `info`**
   - **Examples:** `pkgs/by-name/wa/wayfire/package.nix:47`, `pkgs/by-name/si/six-sines/package.nix:41`, `pkgs/development/python-modules/fastjet/default.nix:34` (all `fetchSubmodules = true`).
   - **Root Cause:** 1,169/1,285 (91.0%) flag `fetchSubmodules = true`, which is almost always mandatory when an upstream repo depends on git submodules. Only 116/1,285 (9.0%) are `leaveDotGit = true` (which genuinely inflates store paths and risks git-version hash drift unless cleaned in `postFetch`, e.g. `pkgs/by-name/pr/prjoxide/package.nix:19-20` which already runs `postFetch = "rm -rf $out/.git"`).
   - **Wave 10 Fix:** Remove `fetchSubmodules = true` from default presets (or split into an opt-in strict audit check), and for `leaveDotGit = true` skip calls that strip `$out/.git` in `postFetch`.

3. **`PERF079` (`repeated-cross-file-import-call`) — 529 hits (`nixpkgs`) + 4 hits (`nixfiles`), ~20% precision, `warning`**
   - **Examples:** `nixos/tests/sssd-legacy-config.nix:1` (`import ./make-test-python.nix ({ ... }: ...)` — 79 hits), `pkgs/development/compilers/ocaml/4.12.nix:1` (`import ./generic.nix { major_version = "4"; ... }` — 30 hits), `nixos/modules/virtualisation/linode-image.nix:64` (`import ../../lib/make-disk-image.nix { name = "linode-image"; ... }` — 20 hits), `lib/path/tests/default.nix:4` (`pkgs ? import nixpkgs { ... }`), `nixfiles/tools/email-review/default.nix:1` (`{ pkgs ? import <nixpkgs> { } }:`).
   - **Root Cause:** Three distinct bugs in `rules_crossfile.go`:
     1. Flags any parameterized `import ./file.nix <arg>` called across >= 2 files even when callers pass **completely different arguments** (builder/factory functions like `generic.nix`, `make-test-python.nix`, `make-disk-image.nix` cannot be shared/memoized across calls!).
     2. Treats `<nixpkgs/subpath>` search-path imports as full Nixpkgs instantiations (`rules_crossfile.go:381`: `strings.HasPrefix(sp.Raw, "<nixpkgs/")`).
     3. Includes optional formal default parameters (`{ pkgs ? import nixpkgs { ... } }:`) in standalone scripts/tests that are never evaluated together.
   - **Wave 10 Fix:** (a) Match exact `sp.Raw == "<nixpkgs>"` only (exclude `<nixpkgs/...>` subpaths); (b) exclude `import` inside `Formal.Default`; (c) for parameterized local imports, only fire when callers pass **syntactically identical arguments** (e.g., `{ inherit lib; }` or `pkgs`) — or supersede entirely with `PERF241` (`cross-file-unshared-heavy-module-call`), which inspects callee ASTs for heavy I/O and achieved 100% precision.

4. **`PERF090` (`mkderivation-missing-skip-phases`) — 407 hits, ~45% precision, `info`**
   - **Examples:** `pkgs/by-name/db/dbip-city-lite/package.nix:6` (`stdenvNoCC.mkDerivation`), `pkgs/development/tools/continuous-integration/buildbot/master.nix:49` (`buildPythonApplication` with `dontBuild = true;`), `nixos/tests/crowdsec/full.nix:10` (already sets `dontBuild = true;`).
   - **Root Cause:** 124/407 (30.5%) use `stdenvNoCC.mkDerivation` (while the rule summary claims it "pulls in the C compiler toolchain"), 56/407 (13.8%) ALREADY set `dontBuild = true;`, and 10/407 use `buildPythonApplication` or non-stdenv builders.
   - **Wave 10 Fix:** Skip derivations that already set `dontBuild = true` (default `configurePhase` is a near-zero-cost no-op without `./configure`); restrict to `stdenv.mkDerivation` (exclude `stdenvNoCC` when recommending `stdenvNoCC`, and exclude `buildPythonApplication`/language builders).

5. **`PERF104` (`inline-attrset-dispatch-in-lambda`) — 193 hits, ~35% precision, `warning`**
   - **Examples:** `pkgs/by-name/ff/fftw/package.nix:112`, `pkgs/development/ocaml-modules/zarith/default.nix:20`, `pkgs/development/ocaml-modules/sedlex/default.nix:41`, `pkgs/os-specific/linux/minimal-bootstrap/mes/default.nix:32`.
   - **Root Cause:** Fires inside ANY lambda, including top-level package file functions `{ stdenv, ... }:` and `stdenv.mkDerivation (finalAttrs: { ... })` that execute **once per derivation** and cannot be hoisted outside the file. 118/193 (61.1%) are in `pkgs/.../(package|default).nix`.
   - **Wave 10 Fix:** Require `a.loopDepth > 0` OR an inner non-root, non-`finalAttrs` lambda (depth >= 2 from file root, excluding `mkDerivation`/`overrideAttrs` fixpoint callbacks).

6. **`PERF023` (`lib-flatten-over-concat`) — 161 hits, ~39% precision, `warning`**
   - **Examples:** `pkgs/development/python-modules/qcelemental/default.nix:55`, `pkgs/development/python-modules/schema-salad/default.nix:61` (`lib.flatten (builtins.attrValues finalAttrs.passthru.optional-dependencies)`).
   - **Root Cause:** 98/161 (60.9%) target Python `optional-dependencies`, where extras like `all` frequently reference nested lists of dependencies; blindly replacing `lib.flatten` with single-level `builtins.concatLists` breaks those derivations.
   - **Wave 10 Fix:** Only flag `lib.flatten (builtins.attrValues ...)` when the attrset values are statically known flat lists, or exclude `optional-dependencies` / downgrade unprovably-flat `attrValues` to `info`.

7. **`PERF081` (`impure-eval-cache-buster`) — 89 hits, ~25% precision, `warning`**
   - **Examples:** `nixos/tests/agnos.nix:2`, `pkgs/top-level/release-lib.nix:3`, `ci/eval/default.nix:93` (all `{ system ? builtins.currentSystem, ... }:`).
   - **Root Cause:** 65/89 (73.0%) are optional default formal arguments for CLI convenience in standalone test/release entrypoints; CI, Hydra, and flakes always pass `system` explicitly so the default thunk is never forced.
   - **Wave 10 Fix:** Skip `builtins.currentSystem` when it appears inside a `LambdaExpr` formal default (`Formal.Default`); keep flagging unconditional `builtins.currentSystem`, `builtins.currentTime`, and `builtins.getEnv`.

### 4.2 Medium- and Low-Volume Genuine FP Rules

| Rule | Hits | Est. Prec. | Concrete `nixpkgs` Examples | Root Cause & Wave 10 Fix |
|---|---:|---:|---|---|
| `PERF112` | 97 | 80.0% | `nixos/modules/system/boot/loader/systemd-boot/systemd-boot.nix:566`, `pkgs/by-name/dw/dwarf-fortress/wrapper/default.nix:128` | Fires on only 2 lazy assertion-string lookups and inside locally shadowed `forEach`. Raise threshold to >= 3 of same attr or >= 4 total `lib.*` selects, and check loop callee shadowing. |
| `PERF098` | 72 | 87.5% | `nixos/modules/services/networking/nsd.nix:101,140,177,187,188,190,192`, `pkgs/by-name/dw/dwarf-fortress/wrapper/default.nix:127,137` | **CRITICAL:** Matches unqualified `forEach` without lexical scope check (9/72 shadowed by custom local helpers). Check lexical scope before matching unqualified `forEach`. |
| `PERF092` | 28 | 80.0% | `nixos/tests/docker-tools.nix:45` | Flags `dockerTools.buildImage` even when `runAsRoot` is passed (`buildLayeredImage` does not support `runAsRoot` in the same way). Skip when `runAsRoot` is present. |
| `PERF123` | 16 | **25.0%** | `pkgs/by-name/cu/cups-brother-hl3150cdn/package.nix:81` (6 calls), `pkgs/by-name/si/signing-party/package.nix:159` (20 calls) | **Counts `--prefix`/`--suffix VAR` across the entire shell string** instead of per `wrapProgram`/`makeWrapper` invocation (12/16 are multiple separate binaries!). Split shell string by `wrapProgram`/`makeWrapper` command boundaries before counting. |
| `PERF016` | 14 | **71.0%** | `doc/doc-support/package.nix:79`, `maintainers/scripts/convert-to-import-cargo-lock/default.nix:7`, `pkgs/build-support/node/prefetch-npm-deps/default.nix:26`, `pkgs/misc/documentation-highlighter/default.nix:14` | **4/14 (28.6%) flag `src = ./.;` INSIDE `lib.cleanSourceWith { src = ./.; filter = ...; }`!** Check parent `AppExpr` and skip `src` attrsets passed to `cleanSourceWith` / `lib.sources.cleanSourceWith`. |
| `PERF004` | 6 | **25.0%** | `nixos/modules/services/web-apps/invidious.nix:109`, `mjolnir.nix:38`, `vdirsyncer.nix:205` | **`error` severity FP!** 3/4 sampled hits fold `recursiveUpdate` over a **fixed 2–3 element literal list** (O(1), not quadratic!). Skip `ListExpr` literals with `len(Elems) <= 3`. |
| `PERF021` | 6 | **33.0%** | `pkgs/top-level/release.nix:184,208,209`, `pkgs/development/web/playwright/browser-downloads-test.nix:18` | Flags `import ./file.nix { ... loopVar ... }`: Nix's `fileEvalCache` already memoizes `import <path>`, and the application depends on the loop variable. Restrict `import` branch of `PERF021` to unapplied `import ./const.nix` or applications with zero loop-bound free vars. |
| `PERF014` | 5 | **80.0%** | `nixos/tests/installer/byAttrWithChannel.nix:10` | **`error` severity FP!** Flags `import <nixpkgs/nixos/modules/testing/test-instrumentation.nix>` as instantiating a full Nixpkgs fixpoint. Require exact `<nixpkgs>`, not `<nixpkgs/...>` subpaths. |
| `PERF152` | 5 | **75.0%** | `nixos/modules/services/networking/strongswan-swanctl/param-lib.nix:27` | **CRITICAL:** Matches unqualified `replicate` shadowed by local string-returning `replicate = n: c: concatStrings ...`. Check lexical scope before matching unqualified `replicate`. |
| `PERF229` | 1 | **0.0%** | `nixos/modules/services/x11/redshift.nix:37` | Flags two `builtins.fromJSON value` calls in two DIFFERENT `mkChangedOptionModule` lambdas that both name their parameter `value:`. Track lexical binding identity (not raw identifier string) when grouping repeated calls. |

---

## 5. Risky Auto-Fix Audit (ALL 120 Fix-Emitting Rules)

### 5.1 Exhaustive `nix-instantiate --parse` Verification

We applied **2,970 auto-fixes across all 120 fix-emitting rules** (all emitted fixes for every rule except capping `PERF191` at 200 representative fixes) on real `nixpkgs` files in a temporary directory and verified each modified file with `nix-instantiate --parse`:

- **Passed:** **2,969 / 2,970 (99.97%)** across 119/120 rules.
- **Failed (1 rule, 1 fix):**
  - **`PERF002` (`safe=false`)** on `pkgs/pkgs-lib/tests/default.nix:38`:
    ```diff
    -    foldl' mergeAttrs { } (
    +    lib.mergeAttrsList (
    ```
    **Error:** `error: undefined variable 'lib' at ...:38:5` — the file binds `inherit (pkgs.lib) foldl' mergeAttrs ...;` without binding `lib` in scope!
    **Fix:** Before emitting any `lib.<fn>` replacement (applies to `PERF001`, `PERF002`, `PERF041`, `PERF125`, `PERF128`, etc.), verify that `lib` is bound in lexical scope (or emit `mergeAttrsList` / fall back to `nil` fix when `lib` is absent).

We also ran `/tmp/nixperf-audit lint -fix` end-to-end on temp copies of **30 files with overlapping/multi-fix diagnostics** (applying 265 fixes): **0/30 parse errors**.

### 5.2 CRITICAL: 7 `safe=true` Semantic Auto-Fix Bugs (Silent Runtime Corruption)

Manual inspection of unified diffs and systemic static checks uncovered **7 `safe=true` auto-fix rules that pass `nix-instantiate --parse` yet silently corrupt real `nixpkgs` files at evaluation/runtime**. They stem from **3 systemic root causes**:

#### Root Cause A: Matching Unqualified Helper Names Without Checking Lexical Shadowing (2 Rules, 10 Corrupted Sites)
1. **`PERF098` (`lib-foreach-over-map`, `safe=true`)** — **9 corrupted sites in `nixpkgs`**:
   - `nixos/modules/services/networking/nsd.nix:101,140,177,187,188,190,192` defines local `forEach = pre: l: concatMapStrings (x: pre + x + "\n") l;`. Auto-fix rewrites `${forEach "  rrl-whitelist: " zone.rrlWhitelist}` to `${builtins.map zone.rrlWhitelist "  rrl-whitelist: "}` -> **eval crash** (applies list to string!).
   - `pkgs/by-name/dw/dwarf-fortress/wrapper/default.nix:127,137` defines local `forEach = attrs: f: lib.concatStrings (lib.mapAttrsToList f attrs);`. Auto-fix rewrites `forEach settings' (file: kv: ...)` to `builtins.map (file: kv: ...) settings'` -> **eval crash** (passes attrset to `builtins.map`!).
2. **`PERF152` (`lib-replicate-over-genlist`, `safe=true`)** — **1 corrupted site in `nixpkgs`**:
   - `nixos/modules/services/networking/strongswan-swanctl/param-lib.nix:27` defines local `replicate = n: c: concatStrings (builtins.genList (_x: c) n);` (returns a **string**). Auto-fix rewrites `replicate indent " "` to `builtins.genList (_: " ") indent` (returns a **list**) -> **runtime type error**!
- **Systemic Wave 10 Fix:** Maintain a lexical scope table in `analyzer` tracking all `let` bindings, `rec` bindings, and lambda parameters; **never** match an unqualified identifier (`forEach`, `replicate`, `flip`, `optional`, `remove`, `singleton`, `boolToYesNo`, `nameValuePair`, etc.) as a `lib.*` helper if that name is locally bound in an enclosing scope!

#### Root Cause B: Operating on Raw Un-Unescaped `StringLit` Source Bytes (4 Rules Confirmed Broken + 2 Latent)
`nixparse` stores raw source bytes inside `StringLit` without unescaping Nix escape sequences (`\"`, `\\`, `\n`, `\t`, `\r`, `\$`). Four constant-folding/inlining rules operate directly on those raw bytes:
3. **`PERF159` (`lib-has-prefix-static-in-loop`, `safe=true`)** — **Broken on `nixos/modules/services/monitoring/ups.nix:60`**:
   - Original: `lib.hasPrefix "\"" str` (1-character quote `"`)
   - Auto-fix: `builtins.substring 0 2 str == "\\\""` (**length 2 instead of 1, compares against literal `\"`!**)
4. **`PERF164` (`lib-has-suffix-static-in-loop`, `safe=true`)** — **Broken on `nixos/modules/services/monitoring/ups.nix:60`**:
   - Original: `lib.hasSuffix "\"" str`
   - Auto-fix: `builtins.match ".*\\\\\"" str != null` (**double-escaped backslash matching literal `\"` instead of `"`!**)
5. **`PERF146` (`static-string-to-characters`, `safe=true`)** — **Broken on 2/5 `nixpkgs` hits**:
   - `nixos/modules/services/logging/logcheck.nix:59`: `lib.stringToCharacters "\\[]{}()^$?*+|."` -> `[ "\\" "\\" "[" "]" ... ]` (**emits TWO backslashes instead of ONE!**)
   - `pkgs/build-support/dotnet/build-dotnet-package/default.nix:25`: `lib.stringToCharacters "\\ ';$`()|<>\t"` -> `[ "\\" "\\" " " ... "\\" "t" ]` (**splits `\t` tab into `"\\"` and `"t"`, escaping the letter `t` and breaking tab escaping!**)
6. **`PERF173` (`static-string-primop-fold`, `safe=true`)** — **100% broken on its only `nixpkgs` hit (`nixos/tests/prometheus-exporters.nix:234`)**:
   - Original: `lib.replaceStrings [ "\n" ] [ "" ] ''\n  [{\n    "values":[23], ... ''`
   - Auto-fix: `"\n              [{\n                \"values\":[23],..."` — **failed to remove a single newline** (searched for literal 2-char `\n` instead of `0x0A`) AND preserved raw 14-space indentation from `''...''`!
- *(Latent same-cause risk in `PERF165` `lib-has-infix-static-in-loop` and `PERF220` `static-escape-shell-arg-and-nix-id` whenever the literal contains `\"`, `\\`, `\n`, `\t`.)*
- **Systemic Wave 10 Fix:** Add a shared `nixparse.EvalStaticString(e *StringExpr) (string, bool)` helper that properly decodes both `"..."` escapes (`\n`, `\r`, `\t`, `\\`, `\"`, `\$`) AND `''...''` indented-string dedenting + `'''`/`''$`/`''\` escapes (and rejects non-static strings), and route ALL string-folding rules through it + a proper `quoteNixString(s string)` encoder!

#### Root Cause C: Merging Indented `''...''` Strings as Raw Double-Quoted `"..."` Strings (1 Rule, 5/5 = 100% Broken)
7. **`PERF161` (`chained-same-cond-optional-string-lit`, `safe=true`)** — **Corrupts ALL 5/5 `nixpkgs` hits** (`brlcad/package.nix:158`, `git/package.nix:508`, `jogl/package.nix:55`, `libepoxy/package.nix:31`, `triton-llvm/package.nix:196`):
   - Concatenates raw `''...''` source interiors directly into a double-quoted `"..."` literal, preserving leading `\n    ` indentation, mangling `\` line continuations and `''${` escapes, and deleting 100% of inter-operand comments.
   - **Wave 10 Fix:** Decode each `StringExpr` via `EvalStaticString`, or when both operands are `''...''` indented strings, merge them into a single `''...''` block (or skip `''...''` auto-fix until indented-string dedent is implemented).

### 5.3 Metadata Mismatches & Comment-Dropping Auto-Fixes

- **Auto-Fix Metadata Mismatches (5 rules):**
  - Emit fixes while declaring `auto_fixable: false`: **`PERF058`** (1 `safe=false` fix), **`PERF233`** (2 `safe=false` fixes).
  - Declare `auto_fixable: true` while emitting **0 fixes** on all hits: **`PERF066`** (0/4), **`PERF118`** (0/5), **`PERF231`** (0/1).
- **Subtle Strictness Issue (`PERF200`):** Rewriting `lib.foldl' f init [ ]` -> `init` drops `lib.foldl'`'s eager `seq init` evaluation on empty lists (`lib/tests/misc.nix:1608`). Restrict to `builtins.foldl'` or pure/literal `init`.
- **Silent Comment Stripping:** 15 auto-fix rules reconstruct code from AST sub-spans and drop `#` comment lines sitting between operands/elements:
  - `PERF038`: **56 / 365 fixes (15.3%)** (e.g., `chromium/common.nix:513-519` loses a 7-line cross-compilation note)
  - `PERF175`: **15 / 139 fixes (10.8%)** · `PERF239`: **7 / 30 (23.3%)** · `PERF069`: **7 / 19 (36.8%)** · `PERF096`: **5 / 7 (71.4%)** · `PERF161`: **5 / 5 (100%)** · `PERF155`: **5 / 13 (38.5%)** · `PERF145`: **3 / 3 (100%)** · `PERF201`: **2 / 5 (40.0%)**.
  - **Wave 10 Fix:** Either preserve inter-operand trivia/comments when synthesizing replacements, or mark `Safe: false` whenever comments exist inside replaced inter-token spans.

---

## 6. Redundant & Overlapping Rule Pairs

### 6.1 Conceptually Overlapping / Subsumed Rules

| Rule Pair / Group | Hits (`nixpkgs`) | Overlap Analysis & Recommended Consolidation |
|---|---:|---|
| **`PERF043`** (`filter-of-filter`) ↔ **`PERF136`** (`nested-filter-over-and`) | 0 vs 1 | **Direct shadowing!** `PERF043`'s own `bad_example` fires `PERF136` instead. `PERF043` is only reachable for named predicates where fusing *regresses* performance (+9–28%). **Consolidate `PERF043` into `PERF136` (or retire `PERF043`).** |
| **`PERF032`** (`filter-attrs-intersect-attrs`) ↔ **`PERF166`** (`filter-attrs-has-attr-over-intersect`) ↔ **`PERF222`** (`filter-attrs-single-key-eq`) | 16 / 1 / 1 | `PERF032` and `PERF166` describe the exact same `filterAttrs (k: _: other ? ${k}) s` pattern; `PERF222` is just the 1-key special case of `PERF032`'s `k == "a" || k == "b"` matcher (and has anomalous category `algorithmic`). **Consolidate `PERF166` and `PERF222` into `PERF032`.** |
| **`PERF037`** (`elem-any-all-of-map`) ↔ **`PERF135`** (`elem-of-map-over-any`) | 0 vs 3 | `PERF037` is named `elem-any-all-of-map` while `PERF135` handles `elem val (map f xs)`. **Consolidate or rename `PERF037` to `any-all-of-map`.** |
| **`PERF079`** (`repeated-cross-file-import-call`) ↔ **`PERF241`** (`cross-file-unshared-heavy-module-call`) | 529 vs 7 | `PERF241` is the AST-aware successor to `PERF079`'s parameterized-import branch (100% precision vs 20%). **Narrow `PERF079` to repeated `import nixpkgs` + identical-arg calls; let `PERF241` own heavy-I/O parameterized imports.** |
| **`PERF069`** (`redundant-or-fusable-pipe`) ↔ **`PERF239`** (`egraph-multi-step-fusion`) | 19 vs 30 | Both rewrite `lib.pipe` chains and emit overlapping edits on the same expression (e.g. `pkgs/by-name/mp/mpv/package.nix:142-146`). Coordinate so `PERF239` suppresses inner `PERF069` when it covers the whole `lib.pipe`. |
| **`PERF126`** (`lib-bool-to-string-over-if`, `info`) ↔ **`PERF196`** (`lib-trivial-inline-helpers`, `warning`) | 249 vs 102 | `boolToString` is `info` while `boolToYesNo` (92% of `PERF196`) is `warning`. **Align both to `info`.** |

### 6.2 Highest-Frequency Co-Firing / Overlapping-Span Pairs on `nixpkgs`

- **Same-line overlaps:** `PERF022` ↔ `PERF090` (78 same-line — `mkDerivation rec` without `dontBuild`), `PERF018` ↔ `PERF079` (21 same-line — `with import ../lib/testing-python.nix { ... };`), `PERF079` ↔ `PERF085` (10 same-line — `recursiveUpdate (import .../vhost-options.nix { ... }) { }`), `PERF005` ↔ `PERF032` (5 same-line — `filterAttrs` using `elem`), `PERF023` ↔ `PERF030` (4 same-line — `flatten (mapAttrsToList (_: v: ...) s)`).
- **Overlapping auto-fix edits (57 files total):** Top pairs are `PERF038` ↔ `PERF097` (9), `PERF030` ↔ `PERF038` (6), `PERF057` ↔ `PERF239` (5), `PERF057` ↔ `PERF084` (4), `PERF038` ↔ `PERF038` (4). All 30 tested overlapping multi-fix files applied cleanly with 0 parse errors.

---

## 7. Zero-Hit Rules Audit (77 Rules with 0 Hits on `nixpkgs`)

We smoke-tested **all 77 zero-hit rules** against their own `bad_example` from `nixperf rules -format json`:

| Classification | Count | Rules | Verdict |
|---|---:|---|---|
| **Shadowed / Subsumed** | **1** | `PERF043` (`filter-of-filter`) | **Broken/Shadowed:** Own `bad_example` triggers `PERF136` instead. Consolidate with `PERF136`. |
| **Flake / Multi-File / Module-Root Specific** | **5** | `PERF072` (`flake-import-nixpkgs-system-only`), `PERF078` (`duplicate-nixpkgs-flake-input`), `PERF083` (`module-dynamic-imports`), `PERF240` (`cross-file-interprocedural-quadratic-fold`), `PERF242` (`nixos-module-eager-top-level-io`) | **Legitimately 0 hits on `nixpkgs`:** Require user flake repos with `flake.lock`, dynamic `imports = readDir/listFilesRecursive`, or cross-file quadratic fold helpers. Verified working in isolation. |
| **Verified Working, Legitimately Rare/Clean in `nixpkgs`** | **71** | `PERF013`, `PERF015`, `PERF019`, `PERF024`, `PERF029`, `PERF037`, `PERF044`, `PERF052`, `PERF053`, `PERF055`, `PERF067`, `PERF080`, `PERF086`–`PERF088`, `PERF100`, `PERF107`, `PERF108`, `PERF110`, `PERF116`, `PERF133`, `PERF137`, `PERF140`, `PERF147`, `PERF148`, `PERF150`, `PERF151`, `PERF154`, `PERF160`, `PERF162`, `PERF168`, `PERF170`–`PERF172`, `PERF174`, `PERF176`–`PERF179`, `PERF181`–`PERF183`, `PERF186`, `PERF188`–`PERF190`, `PERF194`, `PERF195`, `PERF198`, `PERF199`, `PERF204`–`PERF208`, `PERF211`–`PERF213`, `PERF215`–`PERF218`, `PERF221`, `PERF223`, `PERF225`–`PERF228`, `PERF234`, `PERF235`, `PERF238` | **Healthy:** All 71 fired cleanly on their own `bad_example`. `nixpkgs` has already eliminated these patterns (e.g., `PERF019` unnecessary `rec`, `PERF080` `"${./.}/subpath"`, `PERF100` non-shallow `fetchGit`, `PERF234`/`PERF235`/`PERF238` Wave 8 PLT patterns). |

---

## 8. Prioritized Wave 10 Action List

### P0 — Critical Unsafe Auto-Fix Fixes (Ship First — Data/Semantic Corruption)
1. **Add `nixparse.EvalStaticString` + `quoteNixString` helper** and migrate **`PERF146`, `PERF159`, `PERF161`, `PERF164`, `PERF165`, `PERF173`, `PERF220`** off raw `StringLit` bytes so `\n`, `\t`, `\"`, `\\`, and `''...''` indented strings are properly unescaped/dedented before length, char-splitting, regex, `replaceStrings`, or concatenation.
2. **Add lexical shadowing guard for all unqualified `lib.*` matchers** — fixes **`PERF098`** (9 corrupted `forEach` sites) and **`PERF152`** (1 corrupted `replicate` site), and prevents future shadowing bugs across all unqualified helper rules.
3. **Check `lib` lexical scope before emitting `lib.*` in auto-fixes** — fixes **`PERF002`** parse error on `pkgs/pkgs-lib/tests/default.nix:38` (and hardens `PERF001`, `PERF041`, `PERF125`, `PERF128`).
4. **Restrict `PERF200` empty-list `foldl'` auto-fix** to `builtins.foldl'` (not `lib.foldl'`, which strictly forces `init`).

### P1 — High-Volume False Positive Fixes (Lifts Overall `nixpkgs` Precision from 76.7% -> ~97%+)
5. **`PERF018` (`expensive-with-scope`, 3,081 hits, 12% prec):** Ignore small leaf `with` expressions (literal lists / metadata namespaces / <= 8 lines with no lambdas) when nested inside an outer `with`.
6. **`PERF093` (`fetch-unnecessary-dotgit-or-submodules`, 1,285 hits, 10% prec):** Stop flagging `fetchSubmodules = true` by default; keep `leaveDotGit = true` (skipping when `postFetch` removes `$out/.git`).
7. **`PERF079` (`repeated-cross-file-import-call`, 529 hits, 20% prec) + `PERF014` (5 hits, `error`):** Fix `<nixpkgs/...>` subpath bug in `rules_crossfile.go:381` & `PERF014`; skip formal defaults (`pkgs ? import ...`); require identical arguments for cross-file parameterized imports (or delegate to `PERF241`).
8. **`PERF090` (`mkderivation-missing-skip-phases`, 407 hits, 45% prec):** Skip derivations that already set `dontBuild = true`, use `stdenvNoCC`, or use non-stdenv builders (`buildPythonApplication`).
9. **`PERF104` (`inline-attrset-dispatch-in-lambda`, 193 hits, 35% prec):** Restrict to `loopDepth > 0` or non-root/non-`finalAttrs` lambdas.
10. **`PERF023` (`lib-flatten-over-concat`, 161 hits, 39% prec):** Exclude `optional-dependencies` or require provably flat inner lists for `flatten (attrValues ...)`.
11. **`PERF081` (`impure-eval-cache-buster`, 89 hits, 25% prec):** Ignore `builtins.currentSystem` inside `Formal.Default` (`{ system ? builtins.currentSystem }:`).
12. **`PERF123` (16 hits, 25% prec), `PERF016` (14 hits, 71% prec), `PERF004` (6 hits, 25% prec, `error`), `PERF021` (6 hits, 33% prec), `PERF229` (1 hit, 0% prec):**
    - `PERF123`: count `--prefix`/`--suffix` flags per `wrapProgram`/`makeWrapper` command, not per whole phase string.
    - `PERF016`: skip `src = ./.;` inside `lib.cleanSourceWith { ... }`.
    - `PERF004`: skip literal lists of length <= 3.
    - `PERF021`: ignore `import ./path <args>` when `<args>` depends on loop variables.
    - `PERF229`: track lexical binding identity instead of raw variable names.

### P2 — Metadata, Severity, Preset, & Comment-Preservation Calibrations
13. **Sync `auto_fixable` metadata** on `PERF058`, `PERF233` (emit fixes -> `true` or remove advisory fixes) and `PERF066`, `PERF118`, `PERF231` (emit 0 fixes -> `false` or implement fixes).
14. **Preserve comments (or mark `Safe: false`)** when auto-fixes replace spans containing `#` comment lines (`PERF038`, `PERF175`, `PERF239`, `PERF069`, `PERF096`, `PERF155`, `PERF201`).
15. **Severity / Category / Preset hygiene:**
    - Normalize `PERF222` category from `algorithmic` -> `complexity`.
    - Calibrate `PERF196` severity `warning` -> `info` (matching `PERF126`) and `PERF121` to `info` outside loops.
    - Move `PERF191` (`static-build-flag-helper`, 3,680 hits) to `strict` preset only (keeps `recommended` ergonomic for `nixpkgs` style).
    - Fix `PERF239` trace label on `pkgs/development/libraries/mesa/default.nix:131` (claimed `map-map-fuse` when only `pipe-unfold` applied).

### P3 — Redundant Rule Consolidations
16. **Retire/merge `PERF043`** (`filter-of-filter`, shadowed 0-hit) into **`PERF136`**.
17. **Consolidate `PERF166` and `PERF222`** into **`PERF032`** (`filter-attrs-intersect-attrs`).
18. **Consolidate `PERF037` and `PERF135`** (or rename `PERF037` to `any-all-of-map`).
