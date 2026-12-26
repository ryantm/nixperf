# Nix Build Performance & Source-Traced Auto-Fixing {#build-performance}

> End-to-end Nix **build-time** profiling, zero-build `.drv` build-plan auditing (`BLD001`–`BLD014`), 3-channel `.drv` → Nix source trace-back, capture-safe auto-fixing with `.drv` parity verification, and build profile comparison.

While `nixperf lint` and `nixperf profile` optimize Nix **evaluation** time and memory, `nixperf build` and `nixperf closure -audit` target the **realization phase** — diagnosing slow critical paths, cache-busting inputs, single-threaded build phases, unnecessary toolchains, and substituter stalls, then tracing findings back to your local `.nix` files for safe automated fixes.

## 1. Live Build Monitoring & Offline Log Profiling (`nixperf build`)

`nixperf build` wraps `nix build --log-format internal-json --no-link` with a streaming zero-dependency parser for Nix's `@nix { ... }` activity protocol, combining live execution events with the `.drv` dependency DAG (`internal/closure`) to compute weighted critical paths, parallelism utilization, `stdenv` phase breakdowns, and runtime build anomalies ([`BRT001`–`BRT008`](#anomalies)):

```sh
# Profile a live build with real-time ANSI progress updates
nixperf build -live .#packages.x86_64-linux.default

# Export a Perfetto / Speedscope Chrome Trace timeline (worker lanes + stdenv phases)
nixperf build -format trace -out build.trace.json .#packages.x86_64-linux.default

# Export a standalone interactive HTML Gantt + Critical Path + Phase Breakdown report
nixperf build -format html -out build-report.html .#packages.x86_64-linux.default

# Save structured JSON for CI regressions or before/after comparison
nixperf build -format json -out before-build.json .#packages.x86_64-linux.default

# Analyze a previously captured CI build log offline (no Nix daemon required)
nixperf build -from-log ci-build-internal.log -format llm
```

### Key Build Metrics & Formats

- **Weighted Critical Path (`ComputeCriticalPath`)**: Walks the `.drv` DAG weighted by measured per-derivation wall times and calculates **What-If savings** (`WhatIfHalfSavedMs` if halved, `WhatIfCachedSavedMs` if cached) so you optimize only derivations that actually shorten end-to-end wall time.
- **`stdenv` Phase Timelines**: Extracts `resSetPhase` transitions (`unpackPhase`, `patchPhase`, `configurePhase`, `buildPhase`, `checkPhase`, `installPhase`, `fixupPhase`) per derivation to expose phase-level stalls ([BRT003](#brt003)).
- **Parallelism & Cache KPIs**: Tracks `AvgParallelism`, `MaxParallelism`, `CoreEfficiencyPct`, `CacheHitCount`, `LocalBuildCount`, and `CacheHitRatePct` alongside active concurrency samples.
- **Output Formats (`-format`)**:
  - `llm`: Compact Markdown report (KPIs, critical path, slowest derivations, phase breakdown, parallelism, `BRT001`–`BRT008`).
  - `json`: Full machine-readable `BuildProfile` JSON for CI and `nixperf compare`.
  - `html`: Standalone XSS-safe interactive Gantt timeline, critical-path breakdown, and anomaly cards.
  - `trace`: Chrome Trace Event Format (`{"traceEvents":[...]}`) with parallel worker lanes and nested `stdenv` phase slices ready for [Perfetto UI](https://ui.perfetto.dev) and Speedscope.

## 2. Zero-Build Static `.drv` Plan Auditing (`BLD001`–`BLD014`)

Evaluating a derivation graph takes milliseconds; building it can take hours. `nixperf build -plan-only` and `nixperf closure -audit` inspect instantiated `.drv` ATerms and local `inputSrcs` directly—**without building a single derivation**—to catch 14 high-impact build-plan inefficiencies:

| Category | Rules | What They Catch |
| --- | --- | --- |
| **Caching** | [BLD001](#bld001), [BLD002](#bld002), [BLD003](#bld003), [BLD004](#bld004) | Unfiltered repo-root `src`, high-fan-in single-output drvs, `preferLocalBuild`/`allowSubstitutes` mismatches, oversized `drv.Env` and runtime closure bloat |
| **Parallelism** | [BLD005](#bld005), [BLD008](#bld008) | Missing `enableParallelBuilding`, serial `checkPhase` on critical-path builds |
| **Toolchain** | [BLD006](#bld006), [BLD009](#bld009) | Full C/C++ `stdenv` instead of `stdenvNoCC`, bloated `nativeBuildInputs` or build tools misplaced in `buildInputs` |
| **Phases** | [BLD007](#bld007), [BLD010](#bld010) | Unnecessary `configurePhase`/`buildPhase` on asset/script packages, single-threaded `gzip`/`xz`/`bzip2` |
| **Ecosystem** | [BLD011](#bld011), [BLD012](#bld012), [BLD013](#bld013), [BLD014](#bld014) | `cmake` without `ninja`, Go `buildGoModule` waste, Rust `buildRustPackage` waste, monolithic multi-toolchain derivations |

```sh
# Audit the entire .drv build plan in milliseconds (zero building)
nixperf build -plan-only .#packages.x86_64-linux.default

# Equivalent audit via nixperf closure (works with -drv or iets --dump-drvs)
nixperf closure -audit .#packages.x86_64-linux.default
nixperf closure -audit -drv /nix/store/...-app.drv -format json
```

## 3. 3-Channel `.drv` → Nix Source Trace-Back & Scope Safety

A `.drv` file in `/nix/store` does not directly contain editable source coordinates. `nixperf` resolves every `BLD*` finding back to its originating `.nix` expression using a **3-channel attribution pipeline**:

1. **Channel 1 — Eval Position Probe (`ProbePositions`)**: Queries Nix for `meta.position` and `builtins.unsafeGetAttrPos` (`"name"`, `"pname"`, `"src"`, `"buildInputs"`, `"buildPhase"`) to map `drvPath` to exact `{File, Line, Col, AttrPath}` coordinates.
2. **Channel 2 — Workspace AST Derivation Index (`IndexWorkspace`)**: Parses local `.nix` files with `nixparse` and indexes derivation builder calls (`stdenv.mkDerivation`, `stdenvNoCC.mkDerivation`, `buildGoModule`, `buildRustPackage`, `buildPythonPackage`, `runCommand`, `writeShellApplication`, `writeText`, `overrideAttrs`, `override`, `derivation`), handling both `{ ... }` and `finalAttrs: { ... }` forms plus enclosing formal parameters and overlay contexts (`final: prev:`).
3. **Channel 3 — Scope Classifier (`TraceFindings`)**: Combines Channel 1 → Channel 2 → Upstream fallback and tags every traced finding with a strict safety scope:
   - **`user`**: File inside your repository workspace — eligible for automated fixing.
   - **`overlay`**: Local overlay or `overrideAttrs` site inside your workspace — eligible for automated fixing.
   - **`upstream`**: Path under `/nix/store` or outside your workspace — reported for diagnosis, **never auto-edited**.

## 4. Source-Traced Safe Auto-Fixing & `.drv` Parity Verification

Seven build-plan rules ([BLD001](#bld001), [BLD003](#bld003), [BLD005](#bld005), [BLD006](#bld006), [BLD007](#bld007), [BLD008](#bld008), [BLD011](#bld011)) support deterministic, capture-safe, comment- and indentation-preserving AST auto-fixes:

```sh
# Preview unified diffs for all user/overlay auto-fixes (no files modified)
nixperf build -plan-only -fix-dry-run .#packages.x86_64-linux.default

# Apply safe source-traced fixes and run the two-level verification oracle
nixperf build -plan-only -fix -verify .#packages.x86_64-linux.default
```

### Safety Invariants

- **Scope isolation**: Only `user` and `overlay` workspace files are ever edited; `upstream` derivations are strictly read-only.
- **Capture & intent preservation**: Never overwrites explicit opt-outs (such as `enableParallelBuilding = false;`), never introduces unbound identifiers (e.g., only adds `ninja` or wraps with `lib.cleanSource` when in scope and unshadowed, and only switches to `stdenvNoCC` when available or safely addable to `{ stdenv, ... }:`), and enforces strict pass-2 idempotence.
- **Two-level `-verify` oracle**: Validates every rewritten file with both `nixparse` and `nix-instantiate --parse`, and compares before/after `.drv` outputs (`VerifyDrvParity`) to confirm `name`, `outputs`, and `system` parity while reporting exact `inputDrvs` and `env` deltas.

## 5. Comparing Build Profiles & MCP Agent Tools

Compare two saved `nixperf build -format json` profiles to quantify wall-time, critical-path, cache-hit, and per-phase deltas after applying optimizations:

```sh
nixperf compare before-build.json after-build.json
nixperf compare -format json before-build.json after-build.json
```

AI coding agents connected over `nixperf serve mcp` have direct access to two build-performance MCP tools:

- **`build_plan_audit`**: Runs zero-build `.drv` auditing (`BLD001`–`BLD014`) with 3-channel source trace-back and optional dry-run fix previews.
- **`build_profile`**: Profiles a live build or offline `--log-format internal-json` log, returning critical-path nodes, phase breakdowns, parallelism metrics, and `BRT001`–`BRT008` anomalies.

## See also

[CLI Engines & Integrations](#cli-engines), [Static Lint Rules](#rules), [Runtime Anomalies](#anomalies), [BLD001](#bld001), [BLD005](#bld005), [BRT001](#brt001), [BRT002](#brt002)
