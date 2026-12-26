# CLI Engines & Integrations {#cli-engines}

Beyond static linting ([`PERF001`–`PERF242`](#rules)) and core profiling ([`RT001`–`RT031`](#anomalies)), `nixperf` ships specialized analysis engines, closed-loop optimizers, cross-evaluator benchmark harnesses, and native MCP/LSP protocol servers.

---

## E-Graph Superoptimizer (`nixperf superopt`)

`nixperf superopt` runs a pure-Go Equality Saturation (E-Graph) engine over Nix expressions or entire repositories to solve the phase-ordering problem — discovering multi-step deforestation, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `mapAttrs` fusion, and `lib.pipe` collapses that single-pass AST rules miss.

### Key Flags

- `-target nix|iets|both` (default: `nix`) — Selects the empirically calibrated evaluator cost model (`iets` weights intermediate list/string allocations higher due to its non-GC bump arena).
- `-expr <nix>` — Superoptimize a single inline Nix expression.
- `-verify` — Runs live semantic equivalence (`orig == opt`) and allocation/call benchmarks on `-expr` (works with zero prelude via automatic synthetic test-harness synthesis, or with an explicit `-prelude`).
- `-fix`, `-fix-dry-run`, `-diff` — Preview or apply rewrites in place with round-trip parse verification.
- `-min-drop <float>` (default: `50.0`), `-max-iters <int>` (default: `12`), `-max-nodes <int>` (default: `2500`).
- `-format text|llm|json`, `-explain=true`.

### Examples

```sh
# Scan a library directory with the dual-evaluator cost model
nixperf superopt -target both ./lib

# Verify a single rewrite with zero prelude
nixperf superopt -target iets -verify -expr 'xs: builtins.concatLists (builtins.map (x: [ (x + 1) ]) xs)'

# Preview unified diffs across a repository
nixperf superopt -target nix -fix-dry-run -diff ./modules
```

---

## Deterministic Complexity Profiler & Hunter (`nixperf complexity`)

`nixperf complexity` sweeps parameterized Nix expressions across growing input sizes $N$ using exact, zero-noise evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`, or `IETS_STATS=1`) and fits power-law/log/exponential models to classify $O(1)$, $O(\log N)$, $O(N)$, $O(N \log N)$, $O(N^2)$, $O(N^3)$, and $O(b^N)$ per function, primop, and allocation bucket.

### Autonomous Library Hunt (`-hunt`)

Pass `-hunt -file <lib.nix>` to automatically discover exported functions in a Nix library file, synthesize scaled inputs of size $N$, and report every superlinear function with exact `file:line:col` attribution and $N=1,000$ / $N=10,000$ extrapolations.

### Key Flags

- `-hunt` — Autonomous library complexity hunt over exported functions in `-file`.
- `-evaluator nix|iets` (default: `nix`) — Evaluator backend (`iets` runs ~4.9× faster with 100% classification agreement).
- `-sizes 20,40,80,160` — Comma-separated input sizes $N$ (at least 3).
- `-fail-superlinear` — Exit 1 if any $O(N^2)+$ or exponential scaling is detected (CI gate).
- `-format llm|json`, `-top 15`, `-strict=true`, `-impure`.

### Examples

```sh
# Autonomous hunt on nixpkgs/lib/lists.nix using iets
nixperf complexity -hunt -evaluator iets -sizes 20,40,80,160 -file /path/to/nixpkgs/lib/lists.nix

# Direct sweep of a parameterized function
nixperf complexity -evaluator nix -sizes 20,40,80,160 -expr 'n: builtins.foldl'\'' (a: b: a ++ [ b ]) [] (builtins.genList (i: i) n)'
```

---

## Deterministic Git Performance Bisect (`nixperf bisect`)

`nixperf bisect` performs an $O(\log C)$ binary search between `-good` and `-bad` git refs inside an isolated temporary detached git worktree (never mutating your working tree). Because it bisects on exact evaluator counters rather than noisy wall-clock timers, it reliably detects regressions as small as 1–5% even on busy CI runners.

### Supported Deterministic Metrics (`-metric`)

`calls` (default), `values`, `thunks`, `list_elements`, `op_updates`, `arena_bytes`, `gc_bytes`.

### Key Flags

- `-good <ref>` (required), `-bad <ref>` (default: `HEAD`), `-repo <dir>` (default: `.`).
- `-evaluator nix|iets` (default: `nix`), `-metric <name>`, `-threshold <pct>` (default: `10.0`).
- `-expr`, `-file`, `-attr`, or positional flake installable.
- `-first-parent=true`, `-strict=true`, `-impure`, `-format llm|json`.

### Example

```sh
nixperf bisect -good HEAD~30 -bad HEAD -evaluator iets -metric arena_bytes -threshold 10 .#packages.x86_64-linux.default
```

---

## Head-to-Head Evaluator Duel (`nixperf duel`)

`nixperf duel` runs the same Nix expression, file, or flake installable on both C++ Nix and Rust `iets`, verifies strict output equivalence, and produces a side-by-side comparison of wall time, peak RSS, GC vs bump-arena allocations, and normalized hotspots.

### Key Flags

- `-runs <int>` (default: `3`), `-warmup <int>` (default: `0`).
- `-profile-mode eval|alloc` (default: `eval`) — `iets` flamegraph mode.
- `-strict=true`, `-impure`, `-use-eval-cache=false`, `-format llm|json`.

### Example

```sh
nixperf duel -runs 3 -impure -expr 'let lib = import <nixpkgs/lib>; in lib.unique (builtins.genList (i: i) 2500)'
```

---

## Multi-Worker `iets` Scaling Sweep (`nixperf scale`)

`nixperf scale` sweeps `iets` worker counts (e.g., `-workers 1,2,4`) over the same evaluation to measure parallel speedup, efficiency, peak RSS scaling, and worker-pool overhead or scheduler contention.

### Key Flags

- `-workers 1,2,4` — Comma-separated worker counts to sweep.
- `-runs <int>` (default: `3`), `-warmup <int>` (default: `0`).
- `-strict=true`, `-impure`, `-use-eval-cache=false`, `-format llm|json`.

### Example

```sh
nixperf scale -workers 1,2,4 -runs 3 -file parallel-eval.nix
```

---

## Whole-Repo Dependency & Blame Graph (`nixperf graph`)

`nixperf graph` parses every `.nix` file in a repository in parallel and constructs a whole-program dependency graph across `import`, NixOS `imports`, `callPackage`, overlays, path references, and `flake.lock`.

It automatically reports:
- **Diamond parameterized imports** (the same `.nix` file independently evaluated with parameters along multiple paths).
- **Heavy blame chains** (shortest paths from `flake.nix` to expensive `import nixpkgs`, `readFile`, `fromJSON`/`fromTOML`, or overlay extensions).
- **Duplicate `nixpkgs` lock fixpoints** and orphan unreachable files.
- **Mermaid diagrams** (`-format mermaid -max-nodes 60`) for architecture reviews.

### Example

```sh
nixperf graph .
nixperf graph -format mermaid -max-nodes 60 . > repo-graph.mmd
```

---

## Closed-Loop Speculative Optimizer (`nixperf autotune`)

`nixperf autotune` automates the hypothesize-patch-verify-benchmark loop on a target `.nix` file:

1. Measures a baseline evaluation and captures its canonical output.
2. Synthesizes candidate patch sets from deterministic safe lint fixes, E-Graph superoptimizer rewrites (`-target nix|iets|both`), and optional advisory fixes (`-include-unsafe`).
3. Runs a tournament over candidates, rejecting any patch that fails strict semantic parity (`--strict` output equality) and ranking parity-verified candidates by measured performance.
4. Previews the winning unified diff (`-dry-run`) or applies it directly (`-apply`).

### Example

```sh
nixperf autotune -file ./lib/transform.nix -eval-file ./bench.nix -evaluator iets -runs 3 -dry-run
```

---

## Flamegraph Reports, NixOS Modules & OOM-Surviving RSS Timelines (`nixperf profile`)

`nixperf profile` automatically samples `/proc/<pid>/status` RSS at high frequency (surviving OOM-kills with partial flamegraphs and peak-RSS diagnostics), auto-detects NixOS `evalModules` evaluations to attribute cost per NixOS module, and exports to multiple interactive viewers:

- **`-format html`**: Self-contained single-file HTML report (zero CDN dependencies) with interactive zoomable/searchable icicle SVG flamegraph, sandwich caller/callee view, `/proc` RSS timeline sparkline, NixOS modules panel, IFD/store-copy summary, Call-Graph Dominators, OOM banner, and `RT001`–`RT031` badges.
- **`-format speedscope`**: [Speedscope](https://www.speedscope.app/) JSON profile (`fileFormatVersion: 0.0.1`).
- **`-format firefox`**: [Firefox Profiler](https://profiler.firefox.com/) JSON profile.

```sh
nixperf profile -evaluator iets -profile-mode alloc -format html -out alloc-flamegraph.html .#packages.x86_64-linux.default
nixperf profile -format speedscope -out profile.speedscope.json .#nixosConfigurations.myhost.config.system.build.toplevel
nixperf profile -format firefox -out profile.firefox.json .#packages.x86_64-linux.default
```

---

## Statistical Profile Diffing & Red/Blue Diff HTML (`nixperf compare`)

`nixperf compare` diffs two profile JSON snapshots (`baseline.json` and `candidate.json`) using `benchstat`-grade statistics across multi-run samples (Welch's t-test, Mann-Whitney U, bootstrap 95% confidence intervals, geometric mean) and supports CI regression gates (`-max-time-regression`, `-max-rss-regression`, `-max-alloc-regression`):

- **`-format llm`** (default): Markdown summary with statistical significance markers (`p < 0.05`) and function/primop/dominator deltas.
- **`-format json`**: Machine-readable diff payload.
- **`-format html`**: Self-contained interactive **Red/Blue Differential Flamegraph** HTML report highlighting regressions in red and speedups in blue.

```sh
nixperf compare -max-time-regression 10 -max-rss-regression 10 before.json after.json
nixperf compare -format html before.json after.json > diff.html
```

---

## Model Context Protocol Server (`nixperf mcp`)

`nixperf mcp` starts a JSON-RPC 2.0 MCP server over `stdin`/`stdout` so AI coding agents (Claude Code, Codex, Cursor, Windsurf, etc.) can invoke `nixperf` natively without shell-escaping friction.

### Exposed MCP Tools (8)

| Tool | Description |
| --- | --- |
| `lint_code` | Static lint an inline expression or paths, with optional `-fix-dry-run` diffs and rule filtering. |
| `superopt_expr` | Run E-Graph superoptimization (`nix`/`iets`/`both`) with optional live verification and derivation chain. |
| `profile_eval` | Profile an expression, file, or flake installable on `nix` or `iets` (`eval` or `alloc` mode). |
| `complexity_sweep` | Deterministic Big-O sweep over a parameterized expression. |
| `complexity_hunt` | Autonomous superlinear function hunt over a Nix library file. |
| `duel_evaluators` | Head-to-head Nix vs `iets` benchmark with output-equivalence check. |
| `repo_graph` | Whole-program static dependency graph, diamond imports, and blame chains. |
| `lookup_rule` | Retrieve full rule documentation, `evaluator_impact`, and bad/good examples by ID or slug. |

### Client Configuration Example

```json
{
  "mcpServers": {
    "nixperf": {
      "command": "nixperf",
      "args": ["mcp"]
    }
  }
}
```

---

## Language Server Protocol (`nixperf lsp`)

`nixperf lsp` starts an LSP 3.17 server over `stdin`/`stdout` with real-time Nix performance intelligence:

- **Live Diagnostics (`textDocument/publishDiagnostics`)**: Runs all 242 lint rules on open/change/save with clickable documentation URLs.
- **Calibrated Cost Hover (`textDocument/hover`)**: Displays rule explanations, `EvaluatorImpact` classification, and E-Graph calibrated cost estimates for `-target nix|iets|both`.
- **Code Actions (`textDocument/codeAction`)**: Offers one-click `quickfix` actions for deterministic auto-fixes and `refactor.rewrite` actions for E-Graph superoptimizer rewrites.

```sh
nixperf lsp -target both
```
