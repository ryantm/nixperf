# nixperf {#overview}

> Dual-evaluator Nix performance toolchain: static linter, E-Graph superoptimizer, deterministic complexity profiler, git perf bisector, profiler, MCP server, and LSP server for C++ Nix and Rust `iets`.

`nixperf` is a zero-dependency Go CLI built for Nix engineers and coding agents to measure, diagnose, lint, superoptimize, and verify Nix expressions for **evaluation time, CPU, and memory usage** across both **C++ Nix** (Boehm GC) and **Rust `iets`** (bump-arena parallel evaluator).

## Features

- **Ultra-Fast Static Linter, Incremental Cache & Watch Mode (`nixperf lint`)**: Hand-written Nix lexer/parser + parallel single-pass AST analyzer + whole-program cross-file/`flake.lock` pass scanning **45,995 `nixpkgs` files in ~1.05 s (>108 MiB/s internal throughput, 0 parse errors, 0 same-span overlaps)** — and **320 ms warm (3.3×–4.6× faster)** with the content-addressed `.gob` cache (`-cache`, `-cache-dir`) or continuous `-watch` mode. Detects **242 pathological Nix patterns** ([Static Lint Rules](#rules)) tagged with `EvaluatorImpact` (`both`, `iets-amplified`, `nix-boehm-gc`, `legacy-nix-only`), precision-calibrated across 45,995 `nixpkgs` files (**-4,068+ false positives & shadowed corruptions eliminated**), with **185 auto-fixable rules** (`-fix`, `-fix-dry-run`, `-diff`, **0 semantic failures** across 1,000+ live Nix/`iets` differential fuzz checks), `nixperf.toml` config & per-path overrides, curated presets (`strict|recommended|minimal|iets|nixos`), git `-diff-only`/`-new-from-rev` ratcheting, `-profile` PGO heat prioritization, and rich/CI outputs (`rich`, `text`, `llm`, `json`, `sarif`, `github`).
- **Whole-Repo Inter-Procedural Symbolic Cost & NixOS Static Analyzer (`nixperf complexity -static` / `nixperf cost`)**: `absint` v2 abstract interpreter over Nix ASTs inferring degree-3 symbolic cost polynomials ($O(1)$–$O(N^3)$, $O(2^N)$) across multi-hop `let` helpers, custom recursion, and **cross-file `import` call chains** (`cross_file_superlinear` $O(N^3)$ propagation), plus WHNF thunk-tower strictness hazards and **NixOS module static hazards** (`nixos_unconditional_eval`, `nixos_mkmerge_loop`, `nixos_submodule_fanout`) — zero evaluator required (scans `nixpkgs/lib/lists.nix` in <7 ms).
- **Whole-File Structural Auto-Refactorer & Flake Lock Simulator (`nixperf refactor`)**: Capture-avoiding loop-invariant hoisting (`PERF112`, `PERF228`) and repeated `fromJSON`/`fromTOML` consolidation (`PERF229`) with round-trip parse verification, paired with strictly advisory `flake.lock` `.follows` RAM-savings & age-risk simulation (`PERF078`, never auto-edits `flake.nix`).
- **Derivation Closure Bloat, Rebuild Blast-Radius & Build-Plan Audit (`nixperf closure`, `nixperf closure -audit`)**: Zero-dependency `.drv` ATerm parser & DAG analyzer (`nix`, `iets --dump-drvs`, `-drv`, or `-dump-dir`) flagging oversized `drv.env` values, duplicate `passAsFile`/`env`/`inputSrc` content, critical-path depth, high fan-in choke points, exact reverse-reachable rebuild `-blast-radius` simulations, and `-audit` static build-plan rules (`BLD001`–`BLD014`; `llm`, `json`, `mermaid`, `html`).
- **Nix Build Execution Profiler & Source-Traced Build Auto-Fixer (`nixperf build`)**: Streams `nix build --log-format internal-json` (or offline `-from-log`) to compute DAG-weighted critical paths with What-If savings, `stdenv` phase breakdowns, parallelism & cache-hit KPIs, `BRT001`–`BRT008` runtime anomalies, interactive Gantt `-format html`, and Perfetto/Speedscope `-format trace` timelines — plus zero-build `-plan-only` `.drv` auditing (`BLD001`–`BLD014`) with 3-channel `.drv` → Nix source trace-back and capture-safe `-fix`/`-fix-dry-run`/`-verify` rewrites for local `user`/`overlay` files.
- **E-Graph Equality-Saturation Superoptimizer (`nixperf superopt`)**: Explores multi-step algebraic equivalences (deforestation, catamorphism fusion, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `lib.pipe` fusion, `mapAttrs` composition) under empirically calibrated `-target nix|iets|both` cost models, with zero-prelude live semantic equivalence verification and `NIX_SHOW_STATS` benchmarking (`-verify`).
- **Deterministic Empirical Complexity Profiler, Hunter & Git Bisect (`nixperf complexity`)**: Sweeps parameterized Nix expressions across input sizes $N$ using exact noiseless evaluator counters (`-evaluator nix|iets`) to classify $O(1)$–$O(b^N)$, autonomously hunts library files (`-hunt`), or runs deterministic $O(\log C)$ git performance bisect (`-bisect`, alias `nixperf bisect`).
- **Dual-Evaluator Profiler, `pprof`, Dual Time × Alloc, Live Monitor & NixOS Option Attribution (`nixperf profile`)**: Combines OS `getrusage`, OOM-surviving `/proc` RSS timelines, ~10 Hz `-live` ANSI progress monitor, NixOS `evalModules` module **and concrete option-path** attribution, `iets` Time × Alloc correlation matrix (`-dual`), multi-worker `-scale [workers]` sweep, Call-Graph Dominators, `RT001`–`RT031` anomalies, and native `-format pprof` (`.pb.gz` for `go tool pprof`), `-format html`, `-format speedscope`, and `-format firefox` exports.
- **Profile-Guided Optimization, Executive Performance Studio, Autotuning & Statistical Diffing (`nixperf optimize`, `nixperf compare`)**: `optimize` correlates static findings with hot flamegraph lines (`PG001`–`PG014`), runs `-superopt`, exports an all-in-one single-file **Executive Performance Studio** (`-format html`, uniting interactive flamegraph, NixOS module/option attribution, anomalies, lint/auto-fix diffs, and E-Graph rewrites), or launches parity-verified `-autotune`. `compare` diffs both eval profile JSONs (`benchstat`-grade statistics, Red/Blue Diff HTML, CI regression gates) and build profile JSONs (auto-detected `BuildProfile` critical-path, cache-hit, and phase deltas), or runs a live head-to-head Nix vs `iets` `-duel` with `-nix-args`/`-iets-args`.
- **Whole-Repo Dependency & Blame Graph (`nixperf graph`)**: Builds a static whole-program import/module/overlay/`callPackage` graph in milliseconds, identifying diamond parameterized imports, heavy blame chains, duplicate `nixpkgs` lock fixpoints, and exporting Mermaid diagrams (`-format mermaid`).
- **Agent & Editor Protocol Servers (`nixperf serve mcp|lsp`)**: `serve mcp` (alias `mcp`) serves **13 performance tools** over JSON-RPC 2.0 stdio for AI coding agents (including `static_cost`, `drv_closure`, `structural_refactor`, `build_plan_audit`, and `build_profile`); `serve lsp` (alias `lsp`) provides real-time diagnostics, Nix/`iets` calibrated cost hover, quickfix actions, and E-Graph refactors in any LSP 3.17 editor.

## Quick Start

```sh
# Incremental cached lint & preview deterministic fixes
nix run github:ryantm/nixperf -- lint -cache -fix-dry-run -diff .

# Static symbolic Big-O & thunk-tower analysis (zero evaluator required)
nix run github:ryantm/nixperf -- cost ./lib

# Structural hoisting preview + advisory flake.lock .follows impact audit
nix run github:ryantm/nixperf -- refactor .

# Derivation closure bloat, static build-plan audit & rebuild blast-radius simulation
nix run github:ryantm/nixperf -- closure -audit -blast-radius src .#packages.x86_64-linux.default

# Zero-build .drv plan audit with source-traced dry-run auto-fixes, or live build profiling
nix run github:ryantm/nixperf -- build -plan-only -fix-dry-run .#packages.x86_64-linux.default
nix run github:ryantm/nixperf -- build -live -format html -out build.html .#packages.x86_64-linux.default

# Profile with live RSS monitor, native pprof export, or iets Time x Alloc correlation
nix run github:ryantm/nixperf -- profile -live -format pprof -out eval.pb.gz .#packages.x86_64-linux.default
nix run github:ryantm/nixperf -- profile -dual .#packages.x86_64-linux.default

# All-in-one Executive Performance Studio HTML report (profile + lint + auto-fixes + superopt)
nix run github:ryantm/nixperf -- optimize -superopt -format html -out studio.html -file ./lib/transform.nix

# Head-to-head Nix vs iets duel (with per-evaluator flags) or compare before/after profiles
nix run github:ryantm/nixperf -- compare -duel -runs 3 -iets-args "--lint absolute-path-in-drv=off" .#packages.x86_64-linux.default
nix run github:ryantm/nixperf -- compare before.json after.json
```

## Inline Suppressions

Suppress intentional or false-positive findings inline or per-file:

```nix
# nixperf: ignore[PERF018]
with pkgs; [ hello git ]

let x = rec { a = 1; }; # nixperf: ignore[unnecessary-rec]
in x

# At the top of a file:
# nixperf: ignore-file[PERF019,PERF022]
```

## Documentation Index

- [LLM Nix Optimization Workflow](#llm-workflow) — 4-step evidence-driven optimization loop for LLMs and humans.
- [CLI Engines & Integrations](#cli-engines) — Complete guide to consolidated CLI modes, `lint -cache/-watch`, `build`, `complexity -static`/`cost`, `refactor`, `closure -audit`, `profile -dual/-live/-format pprof`, `superopt`, `bisect`, `duel`, `scale`, `graph`, `autotune`, and `serve mcp|lsp`.
- [Nix Build Performance & Source-Traced Auto-Fixing](#build-performance) — Live/offline build profiling (`BRT001`–`BRT008`), zero-build `.drv` plan auditing (`BLD001`–`BLD014`), 3-channel source trace-back, and capture-safe build auto-fixes.
- [Configuration, CI & Editor Integrations](#integrations) — `nixperf.toml`, curated presets, `-diff-only` ratcheting, GitHub Action (`ryantm/nixperf@main`), editor/MCP setups, `pre-commit`, and `treefmt-nix`.
- [Research & Empirical Benchmarks](#research) — Technical architecture and measured Nix 2.35 vs `iets 0.4.1` benchmark findings.
- [Real-World Nixpkgs Case Studies](#case-studies) — Verified `nixpkgs/lib` asymptotic optimizations with strict semantic parity and cross-evaluator benchmarks.
- [Real-World NixOS Evaluation Case Study](#nixos-case-study) — End-to-end multi-host NixOS audit across Determinate Nix 2.35.6 and Rust `iets 0.4.1`, `pprof`, `.drv` closure blast radius, and `evalModules` attribution.
- [Real-World Nix Build Performance Case Study](#build-case-study) — `nixperf build` dogfooding on real flakes (`nixperf#default`, `nixfiles#home1`) with verified `BLD001`/`BLD005`/`BLD006` fixes: 100% cache hits after doc edits, 4.51× faster `buildPhase`, and an 80.9% smaller build closure, all with byte-for-byte output parity.
- **Verified Soundness & Precision**: **0 failures** across **1,000+ live Nix/`iets` differential fuzz checks** (parser 360/360, refactor 180/180, lint auto-fix 260/260, E-Graph/superopt 180×3 targets / 756 live checks each, cross-evaluator parity 730/730) and **-4,068+ false positives eliminated** across 45,995 `nixpkgs` files (`benchmarks/soundness_report.md`).
- [Static Lint Rules](#rules) — Complete reference for `PERF001`–`PERF242` with Nix/`iets` `EvaluatorImpact` classifications, plus static `.drv` build-plan rules `BLD001`–`BLD014`.
- [Runtime Anomalies](#anomalies) — Complete reference for `RT001`–`RT031` (eval) and `BRT001`–`BRT008` (build) runtime anomalies.
- Agent-friendly Markdown index: [`llms.txt`](llms.txt) and [`llms-full.txt`](llms-full.txt).
