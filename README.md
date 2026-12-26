# nixperf

**`nixperf`** is a fast, zero-dependency Go CLI, MCP server, and LSP server designed for **LLMs and Nix engineers** to measure, diagnose, lint, superoptimize, and verify Nix expressions for **evaluation time, CPU, and memory usage** across both **C++ Nix** and **Rust [`iets`](https://github.com/DeterminateSystems/iets)**.

- **Documentation & Rule Reference**: https://ryantm.github.io/nixperf/ (built with [mmdoc](https://github.com/ryantm/mmdoc) — also available as agent-friendly [`llms.txt`](https://ryantm.github.io/nixperf/llms.txt) and [`llms-full.txt`](https://ryantm.github.io/nixperf/llms-full.txt))
- **CLI Engines & Integrations**: https://ryantm.github.io/nixperf/cli-engines/ (`lint -cache/-watch`, `build -plan-only/-from-log/-fix`, `complexity -static`/`cost`, `refactor`, `closure -audit`, `profile -dual/-live/-format pprof`, `superopt`, `bisect`, `duel`, `scale`, `graph`, `autotune`, `serve mcp|lsp`), https://ryantm.github.io/nixperf/build-performance/ (Nix build profiling, `BLD001`–`BLD014`, `BRT001`–`BRT008`, source-traced auto-fixes), and https://ryantm.github.io/nixperf/integrations/ (`nixperf.toml`, presets, `-diff-only`, GitHub Action, editors, `treefmt-nix`, `pre-commit`)
- **Research, Case Studies & Verified Soundness**: https://ryantm.github.io/nixperf/research/ (37-case Nix 2.35 vs `iets 0.4.1` matrix & whole-`nixpkgs` results), https://ryantm.github.io/nixperf/case-studies/ (verified `nixpkgs/lib` optimizations), https://ryantm.github.io/nixperf/nixos-case-study/ (real multi-host NixOS evaluation audit), https://ryantm.github.io/nixperf/build-case-study/ (real-world Nix **build** case study: `BLD001` `lib.fileset.toSource` 100% cache hits, `BLD005` 4.51× faster `buildPhase`, `BLD006` 80.9% smaller build closure, all byte-for-byte output parity), and [`benchmarks/soundness_report.md`](benchmarks/soundness_report.md) (**0 failures** across 1,000+ live Nix/`iets` differential fuzz checks)
- **Rule Explanations**: https://ryantm.github.io/nixperf/rules/ (`PERF001`–`PERF242` with Nix/`iets` `EvaluatorImpact` tags, plus `BLD001`–`BLD014` static `.drv` build-plan rules)
- **Runtime Anomalies**: https://ryantm.github.io/nixperf/anomalies/ (`RT001`–`RT031` eval anomalies and `BRT001`–`BRT008` build runtime anomalies)

---

## Command Suite

`nixperf --help` organizes **13 primary commands** into 3 groups (plus 100% backwards-compatible standalone aliases `scale`, `duel`, `bisect`, `autotune`, `cost`, `mcp`, `lsp` and `nixperf help <command>`):

### Core Workflow

| Command | Purpose |
| --- | --- |
| `nixperf lint` | Parallel static linter (**242 rules**, **185 auto-fixable**, **0 parse errors**, **0 same-span overlaps**, and **-4,068+ FPs eliminated** via precision calibration across 45,995 `nixpkgs` files in ~1.05 s; **320 ms** warm with `-cache`) with incremental `.gob` `-cache`, continuous `-watch` mode, `nixperf.toml`, presets (`strict\|recommended\|minimal\|iets\|nixos`), git `-diff-only`/`-new-from-rev`, `-profile` PGO heat promotion, and `-format rich\|text\|llm\|json\|sarif\|github`. |
| `nixperf profile` | Dual-evaluator (`-evaluator nix\|iets`, `-profile-mode eval\|alloc`, `-dual` Time × Alloc correlation, `-live` ~10 Hz ANSI progress, `-scale [workers]`) profiler with `getrusage`, OOM-surviving `/proc` RSS timeline, NixOS module & option-path attribution, GC/bump-arena stats, Call-Graph Dominators, `RT001`–`RT031` anomalies, and `-format llm\|json\|html\|speedscope\|firefox\|pprof` exports. |
| `nixperf build` | Live Nix build profiler (`nix build --log-format internal-json`, `-live`, `-from-log`, weighted critical path, `stdenv` phases, `BRT001`–`BRT008`, `-format llm\|json\|html\|trace`) and zero-build `-plan-only` `.drv` auditor (`BLD001`–`BLD014`) with 3-channel `.drv` → Nix source trace-back and capture-safe `-fix`/`-fix-dry-run`/`-verify` auto-fixing. |
| `nixperf optimize` | Combined profile + static lint + `PG001`–`PG014` dynamic hotspot diagnostics + optional profile-guided E-Graph superoptimization (`-superopt`), All-in-One **Executive Performance Studio** (`-format html`), and closed-loop parity-verified `-autotune`. |
| `nixperf compare` | Diff two eval or build profile JSON snapshots (auto-detects `BuildProfile` JSONs for critical-path, cache-hit, and phase deltas; `benchstat`-grade statistics & Red/Blue Diff HTML for eval profiles) with CI regression gates — or run a live head-to-head Nix vs `iets` `-duel` with `-nix-args`/`-iets-args`. |
| `nixperf complexity` | Deterministic empirical Big-O profiler, whole-repo inter-procedural static symbolic cost & NixOS module abstract interpreter (`-static`, alias `nixperf cost`, propagating cross-file $O(N^3)$ call chains), autonomous library hunter (`-hunt`), and deterministic $O(\log C)$ git performance `-bisect`. |

### Inspect & Fix

| Command | Purpose |
| --- | --- |
| `nixperf superopt` | E-Graph equality-saturation superoptimizer with empirically calibrated `-target nix\|iets\|both` cost models and zero-prelude live `-verify`. |
| `nixperf refactor` | Whole-file capture-avoiding structural hoisting (`PERF112`/`PERF228`) & parse consolidation (`PERF229`), plus strictly advisory `flake.lock` `.follows` RAM-savings & risk simulation (`PERF078`, never auto-edits `flake.nix`). |
| `nixperf graph` | Whole-program static Nix dependency graph, diamond parameterized import detection, heavy blame chains, duplicate `nixpkgs` fixpoints, and Mermaid export. |
| `nixperf closure` | Zero-dep `.drv` ATerm closure inspector (`nix`, `iets --dump-drvs`, `-drv`, or `-dump-dir`) for oversized `drv.env` bloat, duplicate content, critical-path depth, high fan-in choke points, rebuild `-blast-radius` simulation, and `-audit` static build-plan rules (`BLD001`–`BLD014`; `llm\|json\|mermaid\|html`). |

### Editor, Agent & Reference

| Command | Purpose |
| --- | --- |
| `nixperf serve <mcp\|lsp>` | Start the **MCP** JSON-RPC 2.0 stdio server (**13 tools** for AI coding agents, including `build_plan_audit` and `build_profile`) or **LSP 3.17** stdio server (diagnostics, Nix/`iets` calibrated cost hover, quickfixes, E-Graph refactors). |
| `nixperf rules` | Inspect rule metadata (`text`, `llm`, `json`), including `evaluator_impact`, severity, category, and auto-fix status. |
| `nixperf version` | Print the `nixperf` version. |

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

# Incremental content-addressed lint cache (320 ms warm on 45,995 nixpkgs files) & watch mode
nixperf lint -cache .
nixperf lint -watch -watch-interval 500ms .

# CI & agent formats: SARIF 2.1.0, GitHub Actions annotations, LLM Markdown
nixperf lint -format sarif . > nixperf.sarif
nixperf lint -format github .
nixperf lint -format llm .
```

### 2. Static Symbolic Cost & Deterministic Complexity (`complexity`, `cost`)

```bash
# Instant whole-repo inter-procedural Big-O (cross-file O(N^3)), WHNF thunk-tower & NixOS static analysis (zero evaluator required)
nixperf complexity -static ./lib
nixperf cost -format json -fail-superlinear ./modules

# Sweep a parameterized Nix function across N=20,40,80,160 using exact counters
nixperf complexity -evaluator iets -sizes 20,40,80,160 -expr 'n: builtins.foldl'\'' (a: b: a ++ [ b ]) [] (builtins.genList (i: i) n)'

# Autonomously hunt for superlinear O(N^2)+ functions across an entire Nix library file
nixperf complexity -hunt -evaluator iets -file /path/to/nixpkgs/lib/lists.nix

# Pinpoint the exact commit that regressed evaluator call count or arena bytes (alias: nixperf bisect)
nixperf complexity -bisect -good HEAD~20 -bad HEAD -metric calls -threshold 10 -file default.nix
```

### 3. Structural Refactoring, Flake Lock Audit & E-Graph Superopt (`refactor`, `superopt`)

```bash
# Preview whole-file loop-invariant hoisting (PERF112/228/229) + advisory flake.lock .follows impact audit
nixperf refactor .
nixperf refactor -apply .   # applies safe .nix hoists; NEVER auto-edits flake.nix

# Discover multi-step deforestation & algebraic rewrites targeting Nix, iets, or both
nixperf superopt -target both ./lib
nixperf superopt -target iets -verify -expr 'xs: builtins.concatLists (builtins.map (x: [ (x + 1) ]) xs)'
```

### 4. Dual-Evaluator Profiling, `pprof`, Dual Time × Alloc & Live Monitor (`profile`)

```bash
# Profile on C++ Nix or Rust iets with live ~10 Hz RSS monitor & NixOS option-path attribution
nixperf profile -live -runs 5 -json-out before.json .#nixosConfigurations.myhost.config.system.build.toplevel
nixperf profile -dual .#packages.x86_64-linux.default   # iets Time x Alloc correlation matrix
nixperf profile -scale 1,2,4 -runs 3 -file parallel-workload.nix

# Export native Google pprof (.pb.gz), interactive HTML flamegraph, Speedscope, or Firefox Profiler
nixperf profile -format pprof -out eval.pb.gz .#packages.x86_64-linux.default && go tool pprof -top eval.pb.gz
nixperf profile -format html -out report.html .#packages.x86_64-linux.default
nixperf profile -format speedscope -out profile.speedscope.json .#packages.x86_64-linux.default
nixperf profile -format firefox -out profile.firefox.json .#packages.x86_64-linux.default
```

### 5. Build Profiling, Zero-Build Plan Auditing & Closure Inspection (`build`, `closure`, `graph`)

```bash
# Live build profiling (critical path, stdenv phases, BRT001-BRT008) & Perfetto/HTML exports
nixperf build -live .#packages.x86_64-linux.default
nixperf build -format html -out build.html .#packages.x86_64-linux.default
nixperf build -format trace -out build.trace.json .#packages.x86_64-linux.default
nixperf build -from-log ci-build-internal.log -format llm

# Zero-build .drv plan audit (BLD001-BLD014) + 3-channel source-traced auto-fix preview/apply
nixperf build -plan-only -fix-dry-run .#packages.x86_64-linux.default
nixperf build -plan-only -fix -verify .#packages.x86_64-linux.default

# Inspect .drv closure + static build-plan audit (-audit) & rebuild blast radius
nixperf closure -audit -evaluator iets -blast-radius src,patches .#packages.x86_64-linux.default
nixperf closure -format html -out closure.html .#packages.x86_64-linux.default
nixperf closure -format mermaid -max-nodes 40 .#packages.x86_64-linux.default > closure.mmd

# Whole-repo static dependency graph, diamond parameterized imports, and heavy blame chains
nixperf graph .
nixperf graph -format mermaid -max-nodes 60 . > deps.mmd
```

### 6. Profile-Guided Optimization, Autotuning & Statistical Compare (`optimize`, `compare`)

```bash
# Combined static + dynamic dossier with profile-guided E-Graph superoptimization & All-in-One Executive Performance Studio HTML
nixperf optimize -superopt -save-baseline before.json -file testdata/pathological.nix
nixperf optimize -superopt -format html -out studio.html -file testdata/pathological.nix

# Autonomous speculative candidate tournament with strict semantic parity verification (alias: nixperf autotune)
nixperf optimize -autotune -file ./lib/transform.nix -eval-file ./bench.nix -dry-run

# Compare before/after profiles with benchstat-grade stats, Red/Blue Diff HTML, or live Nix vs iets -duel (with per-evaluator args)
nixperf compare -max-time-regression 10 -max-rss-regression 10 before.json after.json
nixperf compare -format html before.json after.json > diff.html
nixperf compare -duel -runs 3 -impure -nix-args "--option warn-dirty false" -iets-args "--lint absolute-path-in-drv=off" -expr 'let lib = import <nixpkgs/lib>; in lib.unique (builtins.genList (i: i) 2500)'
```

### 7. AI Agent (MCP) & Editor (LSP) Servers (`serve`)

```bash
# Start MCP JSON-RPC 2.0 server over stdio (13 tools for Claude Code / Codex / Cursor / etc.)
nixperf serve mcp

# Start LSP 3.17 server over stdio with Nix/iets cost hover, diagnostics, quickfix & E-Graph actions
nixperf serve lsp -target both
```

### 8. Inspect Rules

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

See [docs/integrations.md](docs/integrations.md) for `nixperf.toml`, presets, CI, and editor setup; [docs/llm-workflow.md](docs/llm-workflow.md) for the autonomous LLM optimization loop; [docs/cli-engines.md](docs/cli-engines.md) for the complete engine guide; [docs/research.md](docs/research.md) for empirical Nix 2.35 vs `iets 0.4.1` benchmark findings; [docs/case-studies.md](docs/case-studies.md) for verified `nixpkgs/lib` optimizations; [docs/nixos-case-study.md](docs/nixos-case-study.md) for the real-world multi-host NixOS evaluation case study; [docs/build-case-study.md](docs/build-case-study.md) for the real-world Nix build performance case study (`nixperf build` dogfooding with verified build speedups and output parity); and [benchmarks/soundness_report.md](benchmarks/soundness_report.md) for differential soundness verification (0 failures across 1,000+ live Nix/`iets` fuzz checks).

## License

[CC0 1.0 Universal](LICENSE)
