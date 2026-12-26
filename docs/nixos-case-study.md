# Real-World NixOS Evaluation Case Study {#nixos-case-study}

This case study walks through an end-to-end NixOS evaluation audit using the full `nixperf` toolkit on a real multi-host NixOS flake repository (`/home/ryantm/p/nixfiles`, 56 `.nix` files, 7 NixOS hosts, 92 `flake.lock` nodes) and live upstream `nixpkgs` (`nixos/lib/eval-config.nix`, `lib/modules.nix`, `lib/types.nix`, `lib/options.nix`). Every number below is **100% directly measured** across both **Determinate Nix 2.35.6** (C++ Boehm GC) and **Rust `iets 0.4.1`** (bump-arena evaluator), backed by **26 / 26 byte-for-byte parity checks** (including exact `.drv` store path identity) and reproducible harnesses in [`benchmarks/nixos_dogfood/`](https://github.com/ryantm/nixperf/tree/main/benchmarks/nixos_dogfood) (`results.json`).

---

## 1. End-to-End NixOS Audit Workflow on a Real Fleet (`nixfiles`)

Before touching any code, running `nixperf`'s zero-evaluator static passes maps the entire NixOS repository in **under 35 ms total**:

```bash
# 1. Static lint (default & NixOS preset) — 4.9–5.7 ms across 56 files (148.5 KiB)
nixperf lint -preset nixos /home/ryantm/p/nixfiles

# 2. Static symbolic complexity & strictness scan — 4.4 ms (0 false positives)
nixperf complexity -static /home/ryantm/p/nixfiles

# 3. Structural hoisting & advisory flake.lock .follows RAM simulation — 17.8 ms (dry-run)
nixperf refactor /home/ryantm/p/nixfiles

# 4. Whole-repo dependency graph, overlay chain depth & import diamonds — 4.2 ms
nixperf graph /home/ryantm/p/nixfiles
```

### Static Audit Findings on `nixfiles` (56 files, 148.5 KiB)

| Engine | Runtime | Key Findings |
| --- | ---: | --- |
| `nixperf lint` | `5.7 ms` | 0 parse errors, 0 errors, 7 warnings (`PERF021`, `PERF079`, `PERF102`), 1 info (`PERF111`). Respects inline `# nixperf: ignore[PERF078]` on `determinate`. |
| `nixperf complexity -static` | `4.4 ms` | 0 findings on idiomatic NixOS modules (`fleet.nix`, `network.nix`, `common.nix`). Running on `nixpkgs/lib/{modules,types,options}.nix` + 4 hot NixOS modules (`382.1 KiB` in `10.8 ms`) surfaces **22 superlinear findings** + **4 `PERF002`/`PERF004` errors** in `lib/{modules,types,options}.nix`. |
| `nixperf refactor` (dry-run) | `17.8 ms` | 0 unsafe structural edits; **advisory `flake.lock` `.follows` audit** detects **92 lock nodes**, **5 `nixpkgs` nodes (4 duplicates)**, estimating **600–1400 MiB** (Nix) / **320–720 MiB** (`iets`) potential eval RAM savings across `determinate.inputs.*` (explicitly warning about binary-cache tradeoffs — never auto-edits `flake.nix`). |
| `nixperf graph` | `4.2 ms` | 52/56 reachable files (44 NixOS modules, 62 static edges), **1 parameterized import diamond** (`packages/quickshell-pam-response.nix` called from `modules/common.nix` and `systems/nixarchy-desktop.nix`), **4 overlay chains (max depth 3)** across `modules/common.nix`, `modules/graphical.nix`, and `systems/nixarchy-desktop.nix`, and **2 `import nixpkgs` fixpoint sites**. |

---

## 2. Profiling a Real NixOS Host (`nixosConfigurations.home1`)

Next, we profile a full real NixOS system evaluation (`home1`, running systemd, OpenSSH, Tailscale, agenix, Prometheus exporters, Minecraft server, and fleet management) across both evaluators, plus `iets` dual Time × Alloc correlation, Google `pprof` export, `.drv` closure blast-radius analysis, and a statistical Nix vs `iets` duel:

```bash
TARGET=/home/ryantm/p/nixfiles#nixosConfigurations.home1.config.system.build.toplevel

# C++ Nix profile with auto-detected NixOS module/option attribution
nixperf profile -runs 3 -warmup 1 -json-out home1-nix.json "${TARGET}.drvPath"

# Rust iets profile (microsecond-resolution flamegraph + bump-arena breakdown)
nixperf profile -evaluator iets -runs 3 -warmup 1 -json-out home1-iets.json "${TARGET}.drvPath"

# Rust iets Dual Time x Alloc correlation matrix
nixperf profile -dual "${TARGET}.drvPath"

# Native Google pprof (.pb.gz) export verified with go tool pprof
nixperf profile -format pprof -out home1.pb.gz "${TARGET}.drvPath"
CGO_ENABLED=0 go tool pprof -top home1.pb.gz

# Derivation (.drv) closure bloat, critical path & rebuild blast-radius simulation
nixperf closure -evaluator nix -blast-radius systemd,pam,sshd "${TARGET}"

# Head-to-head Nix 2.35.6 vs iets 0.4.1 differential benchmark
nixperf compare -duel -runs 3 -warmup 1 "${TARGET}.drvPath"
```

### Head-to-Head Duel: Determinate Nix 2.35.6 vs Rust `iets 0.4.1` (`home1`, median of 3 runs + 1 warmup)

- **Output Equivalence**: **PASS** — Exact match on `home1` `.drvPath` (`/nix/store/1y7lww4549nm87mh85mav9ambhsi38sm-nixos-system-home1-26.11.20261212.ff8c166.drv`, SHA-256 `80dfe564a36c`).

| Metric | Determinate Nix 2.35.6 | Rust `iets 0.4.1` | Delta / Ratio | Statistical Confidence |
| --- | ---: | ---: | ---: | --- |
| **Wall Time** | `3,802.3 ms` | `1,748.2 ms` | **-2,054.1 ms (2.17× faster)** | `-54.0%`, Welch $p = 0.00057$, 95% CI `[-55.4%, -49.5%]` |
| **Peak RSS** | `911.0 MiB` | `639.0 MiB` | **-272.0 MiB (-29.9%)** | Welch $p = 0.0014$, 95% CI `[-30.3%, -26.8%]` |
| **Memory Allocated** | `619.26 MiB` (Boehm GC, 1 cycle / 40 ms) | `520.14 MiB` (bump arena, 132.1 ms IR compile) | **0.84×** (`-99.1 MiB`) | Deterministic |
| **Thunks Created** | `5,470,922` | `5,077,899` | `0.93×` | Deterministic |
| **Function Calls** | `3,472,416` | `3,470,763` | `1.00×` | Deterministic |

### Auto-Detected NixOS `evalModules` Phase & Option Attribution (`home1`)

`nixperf profile` automatically detects NixOS evaluations (`module_share_pct = 100.0%`) and breaks down evaluation time across the 7 `evalModules` phases and individual NixOS options:

| `evalModules` Phase | Nix 2.35.6 (99 Hz, 320 samples) | `iets 0.4.1` (2,054,437 samples) |
| --- | ---: | ---: |
| `package_eval` (Package / Derivation Eval) | `65.3%` | `58.6%` |
| `config_merge` (Config Merging) | `10.0%` | `26.2%` |
| `module_discovery` (Module Discovery & Imports) | `10.3%` | — |
| `type_checking` (Option Type Checking) | `4.7%` | `9.1%` |
| `mkif_pushdown` (`mkIf` / Property Pushdown) | `4.4%` | `1.7%` |
| `option_decls` (Option Declarations) | `1.6%` | `3.5%` |
| `fixed_point` (Fixed-Point Resolution) | `3.8%` | `0.9%` |

Top `iets` NixOS option paths (`TopOptions`) attributed on `home1`:

| Option Path | Module | Share | Triggering Source |
| --- | --- | ---: | --- |
| `assertions` | `nixos/modules/system/activation/top-level.nix` | `25.9%` | `lib.asserts.checkAssertWarn config.assertions config.warnings systemBuilder` |
| `systemd.services.*.serviceConfig.Type` (`type`) | `nixos/modules/system/boot/systemd.nix` | `25.4%` | `type = service.serviceConfig.Type or "";` |
| `systemd.services` | `nixos/modules/system/boot/systemd.nix` | `0.8%` | `) cfg.services` |
| `environment.etc` | `nixos/modules/system/etc/etc.nix` | `0.1%` | `etc' = lib.filter (f: f.enable) (lib.attrValues config.environment.etc);` |

### `iets` Dual Time × Alloc Correlation (`nixperf profile -dual`) & `pprof`

Running `nixperf profile -dual` (`1,869.4 ms` eval pass + `1,846.7 ms` alloc pass across `520.14 MiB` bump arena) separates **allocation-heavy bloat** from **inclusive CPU hotspots** on `home1`:

- **Allocation-Heavy Bloat (`alloc-heavy-bloat`)**:
  - `lib/types.nix:2214:13:value` (`submoduleWith`): **17.0% of all arena bytes** vs `6.3%` time (**2.70× ratio**).
  - `nixos/modules/security/pam.nix:934-948` (`formatRules` sort/filter): **10.6% of all arena bytes** vs `5.1%` time (**2.05×–2.40× ratio**; also the #1 NixOS module on C++ Nix at `6.9%`).
  - `pkgs/top-level/default.nix:221:3:fixedPoint`: **9.2% of all arena bytes** vs `4.5%` time (**2.03× ratio**).
- **Inclusive CPU Hotspots**:
  - `nixos/modules/services/networking/ssh/sshd.nix:66-79` + `lib/generators.nix:205` (`17.1%` inclusive time, `0.41×` alloc/time ratio) — driven by `sshd.conf-settings` being the first site that forces `config.services.openssh.package` (`ModuliFile`).
- **Google `pprof` Export**: `nixperf profile -format pprof` emitted a `43.9 KiB` `.pb.gz` file directly readable by `CGO_ENABLED=0 go tool pprof -top`, confirming `lib/modules.nix:applyModuleArgs` (`8.59%` flat), `make-derivation.nix` (`4.29%` flat), and `lib/trivial.nix:primop functionArgs` (`3.68%` flat) as the hottest leaf frames on C++ Nix (`lib/modules.nix` accounts for **30.3% of all self time** and **81.2% inclusive**).

### Derivation Closure & Rebuild Blast Radius (`nixperf closure`)

Inspecting `nixosConfigurations.home1.config.system.build.toplevel` (`1.63 s` analysis time) reveals the build-time graph behind the evaluated `.drv`:

- **Closure Graph**: **5,022 derivations**, **31,023 edges**, **604 distinct `inputSrcs`** (`193.54 MiB` local source footprint), **19.10 MiB** raw ATerm, **2,143 CA/FOD derivations**.
- **Critical Path Depth**: **318 serial stages**, dominated by `system-path -> agenix-0.15.0 -> shellcheck-0.11.0 -> pandoc-cli-3.11 -> ...` (Haskell build chain pulled into `agenix`'s build check path).
- **Rebuild Blast Radius (`-blast-radius systemd,pam,sshd`)**: Touching `move-systemd-user-units.sh` invalidates **4,542 / 5,022 derivations (90.4% of the entire closure)**; touching `4.x-fix-systemd-detection.patch` invalidates `30 / 5,022` (`0.6%`); `systemd-boot-builder.py` invalidates `4 / 5,022` (`0.1%`).
- **Heavy & Duplicate Content**: One `190.52 MiB` (`56,050` files) `source` inputSrc; **74 duplicate `env` payloads** wasting **662.3 KiB** across ATerms (led by identical `configurePhase` / `checkPhase` / `compileBuildDriverPhase` scripts repeated across ~442 Haskell derivations).

---

## 3. Verified NixOS & `evalModules` Optimizations (100% Parity)

Guided directly by the `nixperf graph`, `nixperf profile`, and `nixperf lint -preset nixos` findings above, we built **four self-contained before/after harnesses across three distinct NixOS optimization classes** in `benchmarks/nixos_dogfood/`.

### Testbed & Statistical Methodology

| Property | Value |
| --- | --- |
| **Host / OS** | `Linux-7.3.0-x86_64-with-glibc2.44` (NixOS) |
| **C++ Nix Evaluator** | `nix (Determinate Nix 3.25.0) 2.35.6` (`--no-eval-cache`, `NIX_SHOW_STATS=1`) |
| **Rust `iets` Evaluator** | `iets 0.4.1` (`--no-cache --workers 1`, `IETS_STATS=1`) |
| **Pinned `nixpkgs` Input** | Locked `nixos-26.11` rev `ff8c166` (`/nix/store/plv709pf2qpqbqbzs22ymisasyxryy4k-source`) |
| **Statistical Harness** | `nixperf profile -runs 5 -warmup 1` + `nixperf compare -format json` (Welch's $t$-test / Mann-Whitney $U$, 95% bootstrap CI) |
| **Parity Verification** | `benchmarks/nixos_dogfood/parity.nix`: **26 / 26 PASS (100%)**, byte-for-byte identical JSON (`sha256=5907abb330222ce1`) across `before == after == upstream` AND `Nix 2.35.6 == iets 0.4.1` |

### Headline Summary (Median of 5 Measured Runs + 1 Warmup)

| Case Study | Nix 2.35.6 Wall (B → A) | Nix Speedup ($p$-value, 95% CI) | Nix Peak RSS / GC | `iets 0.4.1` Wall (B → A) | `iets` Speedup ($p$-value, 95% CI) | `iets` Peak RSS / Arena |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| **1. 4-Host Fleet Shared `pkgs`** (`eval-config.nix`) | `7,738.9 → 5,448.3 ms` | **1.42×** ($p = 1.1\times 10^{-6}$, `[-34.0%, -27.3%]`) | `1,897.4 → 1,334.7 MiB` (**-29.7%**) · GC `-33.4%` | `3,536.3 → 2,567.0 ms` | **1.38×** ($p = 0.0079$, `[-34.3%, -19.2%]`) | `1,325.4 → 1,016.3 MiB` (**-23.3%**) · Arena `-25.3%` |
| **2. Fleet Registry `lazyAttrsOf`** (`PERF070`/`RT021`) | `3,894.8 → 2,946.9 ms` | **1.32×** ($p = 0.0159$, `[-46.4%, -5.2%]`) | `750.9 → 666.2 MiB` (**-11.3%**) · `-3,165` drvs (`-35.0%`) | `1,716.0 → 1,612.3 ms` | `1.06×` ($p = 0.548$, noisy wall) | Arena `439.7 → 390.4 MiB` (**-11.2%**, det.) · Thunks `-12.3%` |
| **3a. `types.attrs.merge`** (`lib/types.nix:854`, $N=8{,}000$) | `305.6 → 89.3 ms` | **3.42×** ($p = 0.0079$, `[-71.5%, -67.8%]`) | `111.8 → 51.4 MiB` (**-54.0%**) · GC **-86.7%** | `50.2 → 28.9 ms` | **1.74×** ($p = 2.6\times 10^{-5}$, `[-44.5%, -32.7%]`) | `113.9 → 43.9 MiB` (**-61.5%**) · Arena **-90.1%** |
| **3b. `types.attrListWith`** (`lib/types.nix:1242`, $N=8{,}000$) | `478.3 → 199.9 ms` | **2.39×** ($p = 0.0079$, `[-60.9%, -53.3%]`) | `143.7 → 80.6 MiB` (**-43.9%**) · GC **-63.8%** | `96.1 → 77.3 ms` | **1.24×** ($p = 2.5\times 10^{-5}$, `[-25.4%, -15.3%]`) | `136.1 → 66.1 MiB` (**-51.4%**) · Arena **-70.2%** |

---

## 4. Case Study 1: Multi-Host NixOS Fleet Shared `pkgs` (`fleet_shared_pkgs`)

**Discovery**: `nixperf graph /home/ryantm/p/nixfiles` flagged **4 overlay chains (max depth 3)** (`modules/common.nix`, `modules/graphical.nix`, `systems/nixarchy-desktop.nix`) across 7 `nixosConfigurations` that each construct a fresh Nixpkgs fixpoint via `nixpkgs.overlays` inside modules (and `systems/nixarchy-desktop.nix:15-29` already had to work around repeated `pkgs.extend` calls with a custom `dedupeNixarchyExtend` guard).

### Before (`benchmarks/nixos_dogfood/fleet_before.nix`)

Each host (`web01`, `db01`, `proxy01`, `worker01` — running real `systemd`, `openssh`, `nginx`, `postgresql`, `firewall`, `users`, and 2 composed overlays) sets `nixpkgs.overlays` inside its module list, causing `eval-config.nix` to evaluate **4 separate Nixpkgs fixpoints**:

```nix
mkHost = _name: roleModule:
  (evalConfig {
    inherit system;
    modules = [
      {
        nixpkgs.config = nixpkgsConfig;
        nixpkgs.overlays = overlays;
      }
      baseModule
      roleModule
    ];
  }).config.system.build.toplevel.drvPath;
```

### After (`benchmarks/nixos_dogfood/fleet_after.nix`)

Compose overlays **once** in a top-level `sharedPkgs` and pass `pkgs = sharedPkgs;` to every host on the same platform:

```nix
sharedPkgs = import <nixpkgs> {
  inherit system overlays;
  config = nixpkgsConfig;
};

mkHost = _name: roleModule:
  (evalConfig {
    inherit system;
    pkgs = sharedPkgs;
    modules = [ baseModule roleModule ];
  }).config.system.build.toplevel.drvPath;
```

### Verified Impact & Exact `.drv` Parity

- **4 / 4 Exact `.drv` Store Path Parity** (`before == after` on both Nix 2.35.6 and `iets 0.4.1`):
  - `web`: `/nix/store/xmnzhvvrqq6bfydch9q5fprjrk89z3gn-nixos-system-web01-26.11pre-git.drv`
  - `db`: `/nix/store/d4nf090vmdmj8qd093rzlbdz4q7yq1zc-nixos-system-db01-26.11pre-git.drv`
  - `proxy`: `/nix/store/hc8cv11407j5bjz16x7accbsck1j6gnj-nixos-system-proxy01-26.11pre-git.drv`
  - `worker`: `/nix/store/2kg2h1c3dsmj14d1kmpwqvz8rc4fq3ag-nixos-system-worker01-26.11pre-git.drv`
- **C++ Nix 2.35.6**: **1.42× faster** (`7,738.9 → 5,448.3 ms`, `-2.29 s`, Welch $p = 1.06 \times 10^{-6}$), **-562.7 MiB Peak RSS (-29.7%)** (`~188 MiB` saved per additional host), **-519.0 MiB GC allocations (-33.4%)**, **-3.30M thunks (-21.3%)**, and **-12.45M `//` binding copies (-66.3%)**.
- **Rust `iets 0.4.1`**: **1.38× faster** (`3,536.3 → 2,567.0 ms`, `-969 ms`), **-309.1 MiB Peak RSS (-23.3%)** (`~103 MiB` saved per additional host), and **-309.5 MiB bump-arena allocations (-25.3%)**.

---

## 5. Case Study 2: Strict `types.attrsOf` vs `types.lazyAttrsOf` (`PERF070` / `RT021`)

**Discovery**: `nixperf profile` flagged `RT021` (`derivationStrict` volume) and `RT026` (`evalModules` option merging) and pinpointed `lib/types.nix:1431:17:filterAttrs` (`types.attrsOf.merge`) on a shared 216-entry fleet command registry (`fleet.commands`) where each host only consumes 2 commands (`job-script-0` and `git`).

Because `lib.types.attrsOf` eagerly runs `filterAttrs (_: v: v.optionalValue ? value)` across **every** attribute in the map as soon as any single key is read, `mergeDefinitions` evaluates `value ? _type` on all 216 string values — which forces string interpolation (`"${pkgs.pandoc}/bin/pandoc"`, `"${pkgs.rustc}/bin/rustc"`, `"${pkgs.ffmpeg}/bin/ffmpeg"`, `"${pkgs.grafana}/bin/grafana"`, etc.) and triggers **3,165 unnecessary `derivationStrict` evaluations** for packages the host never installs.

### One-Word Fix (`benchmarks/nixos_dogfood/lazy_attrsof_{before,after}.nix`)

```nix
options.fleet.commands = lib.mkOption {
  # Before: forces value ? _type (and derivationStrict!) across all 216 keys
  # type = lib.types.attrsOf lib.types.str;
  # After: evaluates only the 2 keys actually referenced by this host
  type = lib.types.lazyAttrsOf lib.types.str;
  default = { };
};
```

### Verified Impact & Exact `.drv` Parity

- **Exact `.drv` Parity**: `/nix/store/dm6438rnmaq2w123jzb1bc82rsmssn1h-nixos-system-nixos-26.11pre-git.drv` (identical on Nix 2.35.6 and `iets 0.4.1`).
- **C++ Nix 2.35.6**: **1.32× faster** (`3,894.8 → 2,946.9 ms`, `-947.9 ms`, $p = 0.0159$), **-84.7 MiB Peak RSS (-11.3%)**, **-70.9 MiB GC allocations (-15.0%)**, **-591,395 thunks (-12.9%)**, and **`builtins.derivationStrict` drops from `9,048 → 5,883` (-3,165 / -35.0%)**.
- **Rust `iets 0.4.1`**: Deterministically cuts bump-arena allocations by **-49.3 MiB (-11.2%)** (`439.68 → 390.37 MiB`), thunks by **-592,048 (-12.3%)**, and function calls by **-377,004 (-12.3%)** (median wall time `1,716.0 → 1,612.3 ms`, `1.06×`; high host variance on 5 runs gave $p = 0.548$, so deterministic arena/thunk counters are the clean signal here).

---

## 6. Case Study 3: Upstream `nixpkgs/lib/types.nix` Quadratic Merges (`PERF002`)

**Discovery**: Running `nixperf lint -preset nixos` on `/home/ryantm/p/nixpkgs/lib/{modules,types,options}.nix` (`201.8 KiB` in `10.3 ms`) surfaced only **4 errors** — two of which are genuine $O(N^2)$ `foldl' (acc // ...)` attrset-copying loops inside upstream `lib/types.nix`:

### 3a. `types.attrs.merge` (`lib/types.nix:854`)

```nix
# Before (upstream lib/types.nix:854 — O(M^2) attrset copying)
merge = loc: defs:
  if length defs == 1 then (head defs).value
  else foldl' (res: def: res // def.value) { } defs;

# After (exact nixperf PERF002 autofix — O(M log M) balanced binary merge)
merge = loc: defs:
  if length defs == 1 then (head defs).value
  else mergeAttrsList (map (def: def.value) defs);
```

Evaluated inside real `lib.evalModules` at $N = 8{,}000$ `mkMerge` definitions:
- **C++ Nix 2.35.6**: **3.42× faster** (`305.6 → 89.3 ms`, $p = 0.0079$), **-54.0% Peak RSS** (`111.8 → 51.4 MiB`), **-86.7% GC allocations** (`67.66 → 9.01 MiB`, **7.5×↓**), and **`//` binding copies drop 35.7×** (`4,027,076 → 112,660`, **-97.2%**).
- **Rust `iets 0.4.1`**: **1.74× faster** (`50.2 → 28.9 ms`, Welch $p = 2.58 \times 10^{-5}$), **-61.5% Peak RSS** (`113.9 → 43.9 MiB`), and **-90.1% bump-arena bytes** (`76.08 → 7.51 MiB`, **10.1×↓**).

### 3b. `types.attrListWith` `winningOverridePrio` (`lib/types.nix:1242`)

```nix
# Before (upstream lib/types.nix:1242 — O(N^2) `//` when keys carry mkForce / mkOverride)
winningOverridePrio = foldl' (
  acc: item:
  let prev = acc.${item.key} or defaultOverridePriority; in
  if item.overridePrio < prev then acc // { ${item.key} = item.overridePrio; } else acc
) { } allItems;

# After (O(N log N) via builtins.groupBy + builtins.mapAttrs — 100% upstream parity)
winningOverridePrio = mapAttrs (
  _: keyItems:
  foldl' (p: i: if i.overridePrio < p then i.overridePrio else p) defaultOverridePriority keyItems
) (groupBy (item: item.key) allItems);
```

Evaluated inside real `lib.evalModules` at $N = 8{,}000$ `mkForce`/`mkOverride` ordered entries:
- **C++ Nix 2.35.6**: **2.39× faster** (`478.3 → 199.9 ms`, $p = 0.0079$), **-43.9% Peak RSS** (`143.7 → 80.6 MiB`), **-63.8% GC allocations** (`95.99 → 34.78 MiB`), and **`//` binding copies drop 72.4×** (`4,060,100 → 56,101`, **-98.6%**).
- **Rust `iets 0.4.1`**: **1.24× faster** (`96.1 → 77.3 ms`, Welch $p = 2.51 \times 10^{-5}$), **-51.4% Peak RSS** (`136.1 → 66.1 MiB`, Welch $p = 1.67 \times 10^{-21}$), and **-70.2% bump-arena bytes** (`99.33 → 29.59 MiB`, **3.4×↓**).
- **Edge-Case Parity**: All 19 `types.attrs` + `types.attrListWith` edge cases (empty/single, `mkForce`, chained `mkOverride`, nested `mkOrder`+`mkOverride`, `mkDefault`, mixed list & attrset defs, `asAttrs = true/false`, special keys `""`/`"a.b"`/`"__proto__"`/`"λ"`) match live upstream `nixpkgs/lib/types.nix` **100%** on both evaluators.

> **Bonus Pitfall Caught While Building the Harness — Path Interpolation Store Copies (`import "${nixpkgs}/lib"` vs `import (nixpkgs + "/lib")`)**:
> Using string interpolation `"${nixpkgs}/lib"` when `nixpkgs` is a Nix path (even one already inside `/nix/store`) forces C++ Nix to hash and re-copy the entire `190 MiB` `nixpkgs` tree on every evaluation, adding a **~3.0 s** phantom floor (`3,060 ms → 87 ms`, **35×** overhead on pure `lib.evalModules`!). Always join paths with `nixpkgs + "/lib"` (`import (nixpkgs + "/lib")`), never string interpolation `"${nixpkgs}/lib"`.

---

## 7. Reproducing Every Number

```bash
# 1. Build nixperf
go build -o nixperf ./cmd/nixperf

# 2. Verify 26/26 cross-evaluator parity (Nix 2.35.6 + iets 0.4.1)
NP=$(nix eval --impure --raw --expr '(builtins.getFlake "/home/ryantm/p/nixfiles").inputs.nixpkgs.outPath')
nix-instantiate --eval --strict --json -I nixpkgs="$NP" benchmarks/nixos_dogfood/parity.nix
iets eval --impure --strict --json --no-cache --workers 1 -I nixpkgs="$NP" benchmarks/nixos_dogfood/parity.nix

# 3. Re-run the full 5-run (+1 warmup) statistical dual-evaluator suite & nixfiles dogfooding
python3 benchmarks/nixos_dogfood/run_nixos_dogfood.py --nixperf ./nixperf --runs 5 --warmup 1 --duel-runs 3
```
