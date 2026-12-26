# nixperf {#overview}

> Dual-evaluator Nix performance toolchain: static linter, E-Graph superoptimizer, deterministic complexity profiler, git perf bisector, profiler, MCP server, and LSP server for C++ Nix and Rust `iets`.

`nixperf` is a zero-dependency Go CLI built for Nix engineers and coding agents to measure, diagnose, lint, superoptimize, and verify Nix expressions for **evaluation time, CPU, and memory usage** across both **C++ Nix** (Boehm GC) and **Rust `iets`** (bump-arena parallel evaluator).

## Features

- **Ultra-Fast Static Linter & Auto-Fixer (`nixperf lint`)**: Hand-written Nix lexer/parser + parallel single-pass AST analyzer + whole-program cross-file/`flake.lock` pass scanning **45,995 `nixpkgs` files in ~1.05 s (>108 MiB/s internal throughput, 0 parse errors, 0 same-span overlaps)**. Detects **242 pathological Nix patterns** ([Static Lint Rules](#rules)) tagged with `EvaluatorImpact` (`both`, `iets-amplified`, `nix-boehm-gc`, `legacy-nix-only`), with **183 multi-pass converged deterministic auto-fixes** (`-fix`, `-fix-dry-run`, `-diff`) and CI outputs (`text`, `llm`, `json`, `sarif`, `github`).
- **E-Graph Equality-Saturation Superoptimizer (`nixperf superopt`)**: Explores multi-step algebraic equivalences (deforestation, catamorphism fusion, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `lib.pipe` fusion, `mapAttrs` composition) under empirically calibrated `-target nix|iets|both` cost models, with zero-prelude live semantic equivalence verification and `NIX_SHOW_STATS` benchmarking (`-verify`).
- **Deterministic Empirical Complexity Profiler & Hunter (`nixperf complexity`)**: Sweeps parameterized Nix expressions across input sizes $N$ using exact noiseless evaluator counters (`-evaluator nix|iets`) to classify $O(1)$ / $O(\log N)$ / $O(N)$ / $O(N \log N)$ / $O(N^2)$ / $O(N^3)$ / $O(b^N)$ — or autonomously hunts entire library files (`-hunt`) for real superlinear functions.
- **Deterministic Git Performance Bisect (`nixperf bisect`)**: Runs $O(\log C)$ binary search in an isolated temporary git worktree over deterministic evaluator counters (`calls`, `values`, `thunks`, `list_elements`, `op_updates`, `arena_bytes`, `gc_bytes`) to pinpoint the exact regressing commit without wall-clock noise.
- **Dual-Evaluator Profiler & HTML Flamegraphs (`nixperf profile`)**: Combines OS `getrusage` (wall time, user/sys CPU, peak RSS), C++ Nix stats (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`) or `iets` telemetry (`-evaluator iets`, `-profile-mode eval|alloc`: `IETS_STATS=1` bump-arena breakdown, `IETS_PROFILE=eval|alloc`, `IETS_EVENTS=store`), **Call-Graph Dominator Choke-Points**, **Memoization ROI Candidates**, recursion collapsing, automatic runtime anomaly detection ([`RT001`–`RT031`](#anomalies)), and self-contained interactive HTML flamegraphs (`-format html`).
- **Profile-Guided Optimization & Autonomous Speculative Tuning (`nixperf optimize`, `nixperf autotune`)**: `optimize` correlates static findings with hot flamegraph lines, runs dynamic hotspot diagnostics (`PG001`–`PG014`), and optionally applies profile-guided E-Graph superoptimization (`-superopt`). `autotune` runs a closed-loop candidate tournament with strict semantic parity checks before proposing or applying the fastest patch.
- **Cross-Evaluator Benchmarking & Parallel Scaling (`nixperf duel`, `nixperf scale`, `nixperf compare`)**: `duel` benchmarks Nix vs `iets` head-to-head with output-equivalence verification; `scale` sweeps `iets` worker counts (`-workers 1,2,4`) to measure parallel speedup and scheduler contention; `compare` diffs profile JSON snapshots with CI regression gates.
- **Whole-Repo Dependency & Blame Graph (`nixperf graph`)**: Builds a static whole-program import/module/overlay/`callPackage` graph in milliseconds, identifying diamond parameterized imports, heavy blame chains, duplicate `nixpkgs` lock fixpoints, and exporting Mermaid diagrams (`-format mermaid`).
- **Agent & Editor Protocol Servers (`nixperf mcp`, `nixperf lsp`)**: `mcp` serves 8 performance tools over JSON-RPC 2.0 stdio for AI coding agents; `lsp` provides real-time diagnostics, Nix/`iets` calibrated cost hover, quickfix actions, and E-Graph refactors in any LSP 3.17 editor.

## Quick Start

```sh
# Lint & preview deterministic fixes
nix run github:ryantm/nixperf -- lint -fix-dry-run -diff .

# E-Graph superoptimization targeting both Nix and iets
nix run github:ryantm/nixperf -- superopt -target both ./lib

# Autonomous complexity hunt on a Nix library file
nix run github:ryantm/nixperf -- complexity -hunt -evaluator iets -file ./lib/lists.nix

# Profile a flake output and generate an interactive HTML flamegraph
nix run github:ryantm/nixperf -- profile -runs 3 -format html -out report.html .#packages.x86_64-linux.default

# Head-to-head Nix vs iets duel
nix run github:ryantm/nixperf -- duel -runs 3 .#packages.x86_64-linux.default

# Whole-repo dependency & blame graph
nix run github:ryantm/nixperf -- graph .

# Combined static + dynamic optimization dossier with profile-guided superopt
nix run github:ryantm/nixperf -- optimize -superopt -save-baseline before.json .#packages.x86_64-linux.default

# Compare before and after profiles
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
- [CLI Engines & Integrations](#cli-engines) — Complete guide to `superopt`, `complexity -hunt`, `bisect`, `duel`, `scale`, `graph`, `autotune`, `mcp`, `lsp`, and HTML flamegraphs.
- [Research & Empirical Benchmarks](#research) — Technical architecture and measured Nix 2.35 vs `iets 0.4.1` benchmark findings.
- [Static Lint Rules](#rules) — Complete reference for `PERF001`–`PERF242` with Nix/`iets` `EvaluatorImpact` classifications.
- [Runtime Anomalies](#anomalies) — Complete reference for `RT001`–`RT031` detected during `nixperf profile`.
- Agent-friendly Markdown index: [`llms.txt`](llms.txt) and [`llms-full.txt`](llms-full.txt).
