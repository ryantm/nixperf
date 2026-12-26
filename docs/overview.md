# nixperf {#overview}

> Nix evaluation profiler, LLM-digestible trace generator, and ultra-fast pathological-pattern linter.

`nixperf` is a zero-dependency Go CLI built for Nix engineers and coding agents to measure, diagnose, lint, and optimize Nix expressions for **evaluation time, CPU, and memory usage**.

## Features

- **Ultra-Fast Static Linter & Auto-Fixer (`nixperf lint`)**: Hand-written Nix lexer/parser + parallel single-pass AST analyzer + whole-program cross-file/`flake.lock` pass scanning **>140 MiB/s**. Detects **242 pathological Nix patterns** ([Static Lint Rules](#rules)) across PLT program analysis (E-Graph equality saturation, demand/deforestation, space-leak escape analysis, abstract taint, intra- & cross-file inter-procedural summaries, catamorphism fusion, NixOS module lazy-spine analysis), evaluation, NixOS module system, flake/import/data graphs, store I/O, and derivation builds, with **183 multi-pass converged deterministic auto-fixes** (`-fix`, `-fix-dry-run`, `-diff`) and CI outputs (`text`, `llm`, `json`, `sarif`, `github`).
- **E-Graph Equality-Saturation Superoptimizer (`nixperf superopt`)**: Explores multi-step algebraic equivalences (deforestation, catamorphism fusion, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `lib.pipe` fusion, `mapAttrs` composition) under an empirically calibrated Nix C++ evaluator cost model, with optional live `nix-instantiate` semantic equivalence verification and `NIX_SHOW_STATS` benchmarking (`-verify`).
- **Deterministic Empirical Complexity Profiler (`nixperf complexity`)**: Sweeps parameterized Nix expressions across input sizes $N$ using exact noiseless Nix evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`) to classify $O(1)$ / $O(\log N)$ / $O(N)$ / $O(N \log N)$ / $O(N^2)$ / $O(N^3)$ / $O(b^N)$ per function, primop, and global allocation bucket — pinpointing superlinear bottlenecks even on sub-50ms evaluations.
- **LLM-Digestible Evaluation Traces (`nixperf profile`)**: Combines OS `getrusage` (wall time, user/sys CPU, peak RSS), Nix evaluator stats (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`) or **`iets` evaluator telemetry** (`-evaluator iets`: `IETS_STATS=1` bump-arena breakdown, `IETS_PROFILE=eval|alloc`, `IETS_EVENTS=store`), folded flamegraphs with user-code boundary attribution, **Call-Graph Dominator Choke-Points** (Cooper-Harvey-Kennedy iterative dominators), **Memoization ROI Candidates**, recursion collapsing, optional nanosecond `--trace-function-calls`, and automatic runtime anomaly detection ([Runtime Anomalies](#anomalies)).
- **Combined Optimization Dossier (`nixperf optimize`)**: Profiles an evaluation, discovers touched user-code `.nix` files, lints them, correlates static anti-patterns directly with measured runtime hotspots, and runs profile-guided dynamic hotspot diagnostics (`PG001`–`PG014`) for patterns only costly at scale.
- **Before/After Comparison & CI Gating (`nixperf compare`)**: Diffs two profile JSON snapshots across global metrics, **exact per-function and per-primop call-count deltas**, **call-graph dominator shifts**, anomalies, and flamegraph hotspots with optional regression thresholds (`-max-time-regression`, `-max-rss-regression`, `-max-alloc-regression`).

## Quick Start

```sh
# Run directly with Nix flakes
nix run github:ryantm/nixperf -- lint .

# Preview deterministic fixes as a unified diff
nix run github:ryantm/nixperf -- lint -fix-dry-run -diff .

# Apply safe deterministic fixes in place
nix run github:ryantm/nixperf -- lint -fix .

# Profile a flake output (eval cache disabled by default for honest numbers)
nix run github:ryantm/nixperf -- profile -runs 3 -json-out before.json .#packages.x86_64-linux.default

# Run combined static + dynamic optimization dossier
nix run github:ryantm/nixperf -- optimize -save-baseline before.json .#packages.x86_64-linux.default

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
- [Static Lint Rules](#rules) — Complete reference for `PERF001`–`PERF242`, why each pattern is slow in Nix evaluation or builds, and how to fix it.
- [Runtime Anomalies](#anomalies) — Complete reference for `RT001`–`RT028` detected during `nixperf profile`.
- Agent-friendly Markdown index: [`llms.txt`](llms.txt) and [`llms-full.txt`](llms-full.txt).
