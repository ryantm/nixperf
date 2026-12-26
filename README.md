# nixperf

**`nixperf`** is a fast, zero-dependency Go CLI, MCP server, and LSP server designed for **LLMs and Nix engineers** to measure, diagnose, lint, superoptimize, and verify Nix expressions for **evaluation time, CPU, and memory usage** across both **C++ Nix** and **Rust [`iets`](https://github.com/DeterminateSystems/iets)**.

- **Documentation & Rule Reference**: https://ryantm.github.io/nixperf/ (built with [mmdoc](https://github.com/ryantm/mmdoc) — also available as agent-friendly [`llms.txt`](https://ryantm.github.io/nixperf/llms.txt) and [`llms-full.txt`](https://ryantm.github.io/nixperf/llms-full.txt))
- **CLI Engines & Integrations**: https://ryantm.github.io/nixperf/cli-engines/ (`superopt`, `complexity -hunt`, `bisect`, `duel`, `scale`, `graph`, `autotune`, `mcp`, `lsp`, flamegraphs) and https://ryantm.github.io/nixperf/integrations/ (`nixperf.toml`, presets, `-diff-only`, GitHub Action, editors, `treefmt-nix`, `pre-commit`)
- **Research & Empirical Benchmarks**: https://ryantm.github.io/nixperf/research/ (37-case Nix 2.35 vs `iets 0.4.1` matrix & whole-`nixpkgs` results)
- **Rule Explanations**: https://ryantm.github.io/nixperf/rules/ (`PERF001`–`PERF242`, with Nix/`iets` `EvaluatorImpact` tags)
- **Runtime Anomalies**: https://ryantm.github.io/nixperf/anomalies/ (`RT001`–`RT031`)

---

## Command Suite

| Command | Purpose |
| --- | --- |
| `nixperf lint` | Parallel static linter (**242 rules**, **183 deterministic auto-fixers**, **0 parse errors** & **0 same-span overlaps** across 45,995 `nixpkgs` files in ~1.05 s) with `nixperf.toml`, curated presets (`strict\|recommended\|minimal\|iets\|nixos`), git `-diff-only`/`-new-from-rev` ratcheting, `-profile` PGO heat promotion, and `-format rich\|text\|llm\|json\|sarif\|github`. |
| `nixperf superopt` | E-Graph equality-saturation superoptimizer with empirically calibrated `-target nix\|iets\|both` cost models and zero-prelude live `-verify`. |
| `nixperf complexity` | Deterministic empirical Big-O complexity profiler & autonomous library hunter (`-hunt`, `-evaluator nix\|iets`) over exact noiseless evaluator counters. |
| `nixperf bisect` | Deterministic $O(\log C)$ `git` performance bisect in an isolated temporary worktree over exact Nix/`iets` counters (`calls`, `values`, `thunks`, `list_elements`, `op_updates`, `arena_bytes`, `gc_bytes`). |
| `nixperf profile` | Dual-evaluator (`-evaluator nix\|iets`, `-profile-mode eval\|alloc`) profiler with `getrusage`, OOM-surviving `/proc` RSS timeline, auto-detected NixOS/`evalModules` attribution, GC/bump-arena stats, Call-Graph Dominators, `RT001`–`RT031` anomalies, and `-format llm\|json\|html\|speedscope\|firefox` exports. |
| `nixperf optimize` | Combined profile + static lint + `PG001`–`PG014` dynamic hotspot diagnostics + optional profile-guided E-Graph superoptimization (`-superopt`). |
| `nixperf autotune` | Closed-loop autonomous speculative optimizer with strict differential parity verification and tournament benchmarking. |
| `nixperf duel` | Head-to-head differential benchmark comparing C++ Nix vs `iets` on the same evaluation with exact output-equivalence checking. |
| `nixperf scale` | Multi-worker `iets` parallel scaling & scheduler contention sweep (`-workers 1,2,4`). |
| `nixperf graph` | Whole-program static Nix dependency graph, diamond parameterized import detection, heavy blame chains, duplicate `nixpkgs` fixpoints, and Mermaid export. |
| `nixperf compare` | Diff two profile JSON snapshots with `benchstat`-grade statistics (Welch's t-test, Mann-Whitney U, bootstrap 95% CI), per-function/primop call deltas, dominator shifts, interactive Red/Blue Diff HTML (`-format html`), and CI regression gates. |
| `nixperf mcp` | Model Context Protocol (MCP) JSON-RPC 2.0 stdio server exposing 8 performance tools to AI coding agents. |
| `nixperf lsp` | Language Server Protocol (LSP 3.17) stdio server with real-time diagnostics, calibrated Nix/`iets` cost hover, quickfix, and E-Graph refactor actions. |
| `nixperf rules` | Inspect rule metadata (`text`, `llm`, `json`), including `evaluator_impact`, severity, category, and auto-fix status. |

---

## Quick Start

### Build & Run

```bash
# With Go (zero external dependencies)
go build -o nixperf ./cmd/nixperf

# Or with Nix flakes
nix run . -- --help
```

### 1. Fast CI Lint & Deterministic Auto-Fix

```bash
# Lint a repository with rustc/clippy-style rich snippets, presets, or git diff ratcheting
nixperf lint -format rich -preset recommended .
nixperf lint -diff-only .
nixperf lint -new-from-rev origin/main -format github .

# Profile-guided lint (promotes findings on hot lines >=2% to error, suppresses cold info)
nixperf lint -profile before.json -format rich .

# Preview deterministic fixes as a unified diff, then apply in place
nixperf lint -fix-dry-run -diff .
nixperf lint -fix .

# CI & agent formats: SARIF 2.1.0, GitHub Actions annotations, LLM Markdown
nixperf lint -format sarif . > nixperf.sarif
nixperf lint -format github .
nixperf lint -format llm .
```

### 2. E-Graph Superoptimization (`superopt`)

```bash
# Discover multi-step deforestation & algebraic rewrites targeting Nix, iets, or both
nixperf superopt -target both ./lib

# Superoptimize a single expression with zero-prelude live equivalence & allocation verification
nixperf superopt -target iets -verify -expr 'xs: builtins.concatLists (builtins.map (x: [ (x + 1) ]) xs)'
```

### 3. Deterministic Complexity Profiling & Library Hunt (`complexity`)

```bash
# Sweep a parameterized Nix function across N=20,40,80,160 using exact counters
nixperf complexity -evaluator iets -sizes 20,40,80,160 -expr 'n: builtins.foldl'\'' (a: b: a ++ [ b ]) [] (builtins.genList (i: i) n)'

# Autonomously hunt for superlinear O(N^2)+ functions across an entire Nix library file
nixperf complexity -hunt -evaluator iets -file /path/to/nixpkgs/lib/lists.nix
```

### 4. Deterministic Git Performance Bisect (`bisect`)

```bash
# Pinpoint the exact commit that regressed evaluator call count or arena bytes (never mutates working tree)
nixperf bisect -good HEAD~20 -bad HEAD -metric calls -threshold 10 -file default.nix
nixperf bisect -good v1.0 -bad HEAD -evaluator iets -metric arena_bytes .#packages.x86_64-linux.default
```

### 5. Dual-Evaluator Profiling, NixOS Modules & Flamegraph Exports (`profile`)

```bash
# Profile on C++ Nix or Rust iets (auto-detects NixOS evalModules + OOM-surviving /proc RSS timeline)
nixperf profile -runs 5 -json-out before.json .#nixosConfigurations.myhost.config.system.build.toplevel
nixperf profile -evaluator iets -profile-mode alloc -file testdata/pathological.nix

# Export interactive HTML flamegraph (icicle SVG + sandwich view + RSS sparkline), Speedscope, or Firefox Profiler
nixperf profile -format html -out report.html .#packages.x86_64-linux.default
nixperf profile -format speedscope -out profile.speedscope.json .#packages.x86_64-linux.default
nixperf profile -format firefox -out profile.firefox.json .#packages.x86_64-linux.default
```

### 6. Head-to-Head Evaluator Duels & Multi-Worker Scaling (`duel`, `scale`)

```bash
# Benchmark C++ Nix vs iets head-to-head with strict output-equivalence verification
nixperf duel -runs 3 -impure -expr 'let lib = import <nixpkgs/lib>; in lib.unique (builtins.genList (i: i) 2500)'

# Measure multi-worker iets parallel speedup & contention across worker counts
nixperf scale -workers 1,2,4 -runs 3 -file parallel-workload.nix
```

### 7. Whole-Repo Dependency & Blame Graph (`graph`)

```bash
# Detect diamond parameterized imports, heavy blame chains, and duplicate nixpkgs lock fixpoints
nixperf graph .
nixperf graph -format mermaid -max-nodes 60 . > deps.mmd
```

### 8. Profile-Guided Optimization & Closed-Loop Autotuning (`optimize`, `autotune`, `compare`)

```bash
# Combined static + dynamic dossier with profile-guided E-Graph superoptimization
nixperf optimize -superopt -save-baseline before.json -file testdata/pathological.nix

# Autonomous speculative candidate tournament with strict semantic parity verification
nixperf autotune -file ./lib/transform.nix -eval-file ./bench.nix -dry-run

# Compare before/after profiles with benchstat-grade stats, Red/Blue Diff HTML, and CI regression gates
nixperf compare -max-time-regression 10 -max-rss-regression 10 before.json after.json
nixperf compare -format html before.json after.json > diff.html
```

### 9. AI Agent (MCP) & Editor (LSP) Integrations (`mcp`, `lsp`)

```bash
# Start MCP JSON-RPC 2.0 server over stdio (8 tools for Claude Code / Codex / Cursor / etc.)
nixperf mcp

# Start LSP 3.17 server over stdio with Nix/iets cost hover, diagnostics, quickfix & E-Graph actions
nixperf lsp -target both
```

### 10. Inspect Rules

```bash
nixperf rules
nixperf rules PERF001
nixperf rules -format json
```

---

## Inline Suppressions

Suppress false positives or intentional cases with comments:

```nix
# nixperf: ignore[PERF018]
with pkgs; ...

let x = rec { a = 1; }; # nixperf: ignore[unnecessary-rec]
in x

# At top of file:
# nixperf: ignore-file[PERF019,PERF022]
```

---

## GitHub Actions CI & Editor Integrations

Use the built-in composite GitHub Action (`action.yml`) with PR diff ratcheting, SARIF upload, and sticky PR comments:

```yaml
name: Nix Performance Lint
on: [pull_request]
jobs:
  nixperf-lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: ryantm/nixperf@main
        with:
          mode: lint
          preset: recommended
          diff-only: "true"
          fail-on: warning
          comment-pr: "true"
```

Ready-to-paste editor/agent configs live in [`editors/`](editors/) (Neovim, Helix, Zed, VS Code, Claude Code, MCP) and packaging/hook configs live in [`packaging/`](packaging/) (`pre-commit`, `treefmt-nix`, `nixpkgs`).

See [docs/integrations.md](docs/integrations.md) for `nixperf.toml`, presets, CI, and editor setup; [docs/llm-workflow.md](docs/llm-workflow.md) for the autonomous LLM optimization loop; [docs/cli-engines.md](docs/cli-engines.md) for the complete engine guide; and [docs/research.md](docs/research.md) for empirical Nix 2.35 vs `iets 0.4.1` benchmark findings.

## License

[CC0 1.0 Universal](LICENSE)
