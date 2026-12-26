# CLI Engines & Integrations {#cli-engines}

Beyond static linting ([`PERF001`–`PERF242`](#rules), precision-calibrated across 45,995 `nixpkgs` files with **-4,068+ false positives eliminated** and **0 semantic failures** across 1,000+ live Nix/`iets` differential fuzz checks) and core profiling ([`RT001`–`RT031`](#anomalies)), `nixperf` ships specialized analysis engines, whole-file structural refactorers, derivation closure simulators, closed-loop optimizers, cross-evaluator benchmark harnesses, and native MCP/LSP protocol servers. See [Real-World NixOS Evaluation Case Study](#nixos-case-study) and [Real-World Nixpkgs Case Studies](#case-studies) for end-to-end production runs.

## Consolidated CLI Structure

`nixperf --help` groups **13 primary commands** into 3 sections while keeping all standalone aliases (`scale`, `duel`, `bisect`, `autotune`, `cost`, `mcp`, `lsp`) 100% backwards-compatible:

- **Core Workflow**: `lint` (`-cache`, `-watch`), `profile` (`-format pprof`, `-dual`, `-live`, `-scale`), `build` (`-plan-only`, `-from-log`, `-live`, `-fix`, `-format html|trace`), `optimize` (`-format html`, `-superopt`, `-autotune`), `compare` (eval & build JSON diffs, `-duel` with `-nix-args`/`-iets-args`), `complexity` (`-static`, `-hunt`, `-bisect`)
- **Inspect & Fix**: `superopt`, `refactor`, `graph`, `closure` (`-audit`, `-blast-radius`)
- **Editor, Agent & Reference**: `serve <mcp|lsp>`, `rules`, `version`

Use `nixperf help <command>` (including `nixperf help serve mcp` / `lsp`) for per-command flags and examples.

---

## Incremental Lint Cache & Watch Mode (`nixperf lint -cache`, `-watch`)

`nixperf lint` includes a content-addressed `.gob` incremental cache (`$XDG_CACHE_HOME/nixperf/lint-v1` by default) and a zero-dependency continuous watch mode:

- **`-cache`** / **`-cache-dir <dir>`**: Caches per-file parse results, diagnostics, and cross-file graph facts (keyed by schema version, lint options fingerprint, and root fingerprint with a 25 ms racy-stat SHA-256 fallback). Warm runs scan all 45,995 `nixpkgs` files in **~320 ms** (3.3× faster than uncached, 100% byte-identical diagnostics including cross-file `PERF079`/`PERF230`/`PERF240`). Cache hit stats are appended to `text`/`rich`/`llm` output and printed to `stderr` for `json`/`sarif`/`github` so machine-readable stdout is never corrupted.
- **`-watch`** / **`-watch-interval <dur>`** (default `500ms`): Runs an initial cached lint pass and re-lints incrementally on every `.nix` file addition, edit, or deletion until `SIGINT`/`SIGTERM`.

```sh
nixperf lint -cache -format rich .
nixperf lint -watch -watch-interval 500ms -format text .
```

---

## Static Symbolic Cost, Inter-Procedural & NixOS Analysis (`nixperf complexity -static` / `nixperf cost`)

`nixperf complexity -static` (also available as the top-level alias `nixperf cost`) runs the `absint` v2 whole-repository abstract interpreter over Nix ASTs with **zero external evaluator required**:

- Infers saturating degree-3 symbolic cost polynomials ($O(1)$, $O(N)$, $O(N^2)$, $O(N^3)$, $O(2^N)$) across multi-hop `let`-bound helpers, custom recursive functions, and **inter-procedural cross-file `import` call chains** (propagating e.g. an $O(N^2)$ helper in `a.nix` called inside `map` in `b.nix` to `cross_file_superlinear` $O(N^3)$ with full `CallChain` attribution).
- Reports `quadratic_fold`, `recursive_quadratic`, `exponential_recursion`, `nested_linear_scan`, `cross_file_superlinear`, `thunk_tower` (unforced WHNF accumulator hazards in `foldl`/`foldl'` or recursive loops without `builtins.seq`), and **NixOS module static hazards** (`nixos_unconditional_eval`, `nixos_mkmerge_loop`, `nixos_submodule_fanout`).
- Supports `-expr`, `-file`, positional paths, `-exclude`, `-format llm|json`, `-out`, and `-fail-superlinear` (exits 1 on any superlinear $O(N^2)+$/$O(2^N)$ finding).

```sh
nixperf complexity -static ./lib
nixperf cost -format json -fail-superlinear ./lib/lists.nix
nixperf cost -expr 'xs: builtins.foldl'\'' (acc: x: acc ++ [ x ]) [] xs'
```

---

## Structural Auto-Refactorer & Advisory Flake Lock Audit (`nixperf refactor`)

`nixperf refactor` performs whole-file capture-avoiding AST transformations with round-trip parse verification, plus a strictly read-only `flake.lock` `.follows` impact simulation:

- **Structural Transforms**:
  - `PERF112`: Capture-avoiding loop-invariant `lib.<fn>` / `lib.<mod>.<fn>` hoisting out of `map`/`filter`/`concatMap`/`mapAttrs`/`genList`/`foldl'` callbacks.
  - `PERF228`: Loop-invariant expensive call hoisting (`splitString`, `split`, `sort`, `unique`, `flatten`, `fromJSON`, `fromTOML`, `filterAttrs`, `mapAttrs`, `listToAttrs`) to the outermost invariant scope.
  - `PERF229`: Repeated `fromJSON`/`fromTOML`/`importJSON`/`importTOML` parse consolidation within `let` / attrsets.
- **Advisory `flake.lock` `.follows` Audit (`PERF078`, `-flake-audit=true`)**: Resolves transitive lock graphs, excludes `nixpkgs.lib`, computes revision age deltas and risk tiers (`LOW < 7d`, `MEDIUM 7–30d`, `HIGH > 30d`), estimates eval RAM savings (`150–350 MiB` C++ Nix, `80–180 MiB` `iets` per duplicate `nixpkgs`), and prints copy-paste `inputs.<path>.follows = "nixpkgs";` snippets. **Hard constraint:** `PERF078` is strictly advisory and NEVER modifies `flake.nix` or `flake.lock`, even when `-apply` is set.

### Key Flags

- `-apply` (default: `false`, dry-run preview) — Apply capture-safe `.nix` refactors in place (never edits `flake.nix` for `PERF078`).
- `-flake-audit` (default: `true`) — Run advisory `flake.lock` `.follows` impact simulation when `flake.lock` is present.
- `-format llm|json|text` (default: `llm`), `-exclude <pattern>` (repeatable), `-out <path>`.

```sh
nixperf refactor .                    # dry-run unified diffs + advisory flake.lock audit
nixperf refactor -apply ./lib         # apply safe .nix structural hoists
nixperf refactor -format json ./flake.lock
```

---

## Derivation Closure Bloat & Rebuild Blast-Radius (`nixperf closure`)

`nixperf closure` parses Nix `.drv` ATerms directly (zero external dependencies; supports classic, fixed-output, and floating content-addressed derivations) from live `nix`, `iets eval --dump-drvs`, pre-existing `-drv` paths, or `-dump-dir` directories:

- Flags oversized `drv.env` variables (`-bloat-kb`, default `32` KiB), duplicate `passAsFile`/`env`/`inputSrc` content waste, longest serial critical-path depth, high fan-in choke points, and local `inputSrc` disk footprints (`DRV001`–`DRV005`).
- Runs static build-plan auditing (`-audit`) across `BLD001`–`BLD014` directly on the `.drv` DAG (rendered inline in `llm` and under `"plan_audit"` in `json`).
- Runs exact reverse-reachable rebuild blast-radius simulation (`-blast-radius pat1,pat2`) reporting how many derivations and what share of the closure are invalidated if matching sources change.
- Exports `-format llm`, `json`, `mermaid` (`-max-nodes`, default `40`), and standalone XSS-safe `html`.

```sh
nixperf closure -audit -evaluator iets -blast-radius src,patches .#packages.x86_64-linux.default
nixperf closure -format html -out closure.html .#packages.x86_64-linux.default
nixperf closure -drv /nix/store/...-app.drv -audit -format json
```

---

## Build Execution Profiling & Source-Traced Build Auto-Fixing (`nixperf build`)

`nixperf build` profiles live Nix builds (`nix build --log-format internal-json --no-link`) or captured CI build logs (`-from-log`), and also supports zero-build `.drv` plan auditing (`-plan-only`) with 3-channel `.drv` → Nix source trace-back and capture-safe auto-fixing (see [Nix Build Performance & Source-Traced Auto-Fixing](#build-performance)):

- **Live / `-from-log` profiling**: Computes DAG-weighted critical paths with What-If savings, `stdenv` phase timelines, parallelism & cache-hit KPIs, and `BRT001`–`BRT008` runtime anomalies; exports `-format llm`, `json`, standalone interactive Gantt `html`, and Perfetto/Speedscope Chrome `trace` JSON. Pass `-live` for real-time ANSI progress on `stderr`.
- **Zero-build `-plan-only` auditing & auto-fixing**: Instantiates `.drv` closures via `nix` or `iets`, detects `BLD001`–`BLD014`, traces findings to `user`/`overlay`/`upstream` scopes (using optional Channel 1 `-probe` + Channel 2 AST workspace index under `-workspace`), and previews (`-fix-dry-run`) or applies (`-fix`, optionally gated with `-verify`) capture-safe rewrites strictly to local `user`/`overlay` files.

```sh
nixperf build -live -format html -out build.html .#packages.x86_64-linux.default
nixperf build -from-log ci-build-internal.log -format trace -out build.trace.json
nixperf build -plan-only -fix-dry-run .#packages.x86_64-linux.default
nixperf build -plan-only -fix -verify .#packages.x86_64-linux.default
```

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

## Deterministic Git Performance Bisect (`nixperf complexity -bisect` / `nixperf bisect`)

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

## Head-to-Head Evaluator Duel (`nixperf compare -duel` / `nixperf duel`)

`nixperf duel` runs the same Nix expression, file, or flake installable on both C++ Nix and Rust `iets`, verifies strict output equivalence, canonicalizes virtual flake / store-hash / internal frames across evaluators (joining `nix` vs `iets` hotspots cleanly and gating Nix-only primop-counter anomalies), and produces a side-by-side comparison of wall time, peak RSS, GC vs bump-arena allocations, and normalized hotspots. If either evaluator fails, `duel` still prints the formatted report (including stderr) and exits non-zero (`1`) while suppressing invalid speedup claims.

### Key Flags

- `-runs <int>` (default: `3`), `-warmup <int>` (default: `0`).
- `-nix-args <args>` — Extra flags passed only to `nix` (repeatable; space-separated tokens allowed, e.g. `-nix-args "--option warn-dirty false"`).
- `-iets-args <args>` — Extra flags passed only to `iets` (repeatable; space-separated tokens allowed, e.g. `-iets-args "--lint absolute-path-in-drv=off"`).
- `-profile-mode eval|alloc` (default: `eval`) — `iets` flamegraph mode.
- `-strict=true`, `-impure`, `-use-eval-cache=false`, `-format llm|json`, `-out <path>`.

### Example

```sh
nixperf compare -duel -runs 3 -impure \
  -nix-args "--option warn-dirty false" \
  -iets-args "--lint absolute-path-in-drv=off" \
  -expr 'let lib = import <nixpkgs/lib>; in lib.unique (builtins.genList (i: i) 2500)'
```

---

## Multi-Worker `iets` Scaling Sweep (`nixperf profile -scale` / `nixperf scale`)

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

## Executive Performance Studio & Speculative Autotuning (`nixperf optimize`)

`nixperf optimize` unites dynamic profiling (`nix` or `iets`), static lint correlation (`PG001`–`PG014`), safe auto-fix diffs, and optional profile-guided E-Graph superoptimization (`-superopt`) in a single command:

- **`-format html`** (All-in-One **Executive Performance Studio**): Emits a zero-dependency, dark/light-themed single-file HTML report combining an executive KPI strip, sticky anchored section navigation (`Overview`, `Flamegraph`, `Hotspots`, `Lint & Fixes`, `Superopt`), an interactive SVG icicle flamegraph with NixOS module/option attribution, runtime anomalies & dominators, confirmed-hot lint diagnostics, safe auto-fix unified diffs, and E-Graph superopt before/after diffs. Use `-out studio.html` to write directly to disk.
- **`-autotune`** (alias `nixperf autotune`): Automates the hypothesize-patch-verify-benchmark loop on a target `.nix` file:

1. Measures a baseline evaluation and captures its canonical output.
2. Synthesizes candidate patch sets from deterministic safe lint fixes, E-Graph superoptimizer rewrites (`-target nix|iets|both`), and optional advisory fixes (`-include-unsafe`).
3. Runs a tournament over candidates, rejecting any patch that fails strict semantic parity (`--strict` output equality) and ranking parity-verified candidates by measured performance.
4. Previews the winning unified diff (`-dry-run`) or applies it directly (`-apply`).

### Examples

```sh
# All-in-One Executive Performance Studio HTML report
nixperf optimize -superopt -format html -out studio.html -file ./lib/transform.nix

# Closed-loop parity-verified speculative autotuning
nixperf optimize -autotune -file ./lib/transform.nix -eval-file ./bench.nix -evaluator iets -runs 3 -dry-run
```

---

## Flamegraph Reports, `pprof`, Dual Time × Alloc, Live Monitor & NixOS Options (`nixperf profile`)

`nixperf profile` automatically samples `/proc/<pid>/status` RSS at high frequency (surviving OOM-kills with partial flamegraphs and peak-RSS diagnostics), auto-detects NixOS `evalModules` evaluations to attribute cost per NixOS module **and concrete option path** (`services.*`, `environment.systemPackages`, `systemd.services.*`, etc.), and supports advanced telemetry and export formats:

- **`-live`**: Streams a non-blocking ~10 Hz ANSI elapsed/RSS progress bar to `stderr` during evaluation and clears cleanly on completion.
- **`-dual`**: Runs `iets` in both `eval` (CPU time) and `alloc` (bump-arena bytes) modes and joins every frame into a **Time × Alloc Correlation Matrix**, classifying `alloc-heavy-bloat`, `cpu-tight-loop`, and `balanced-hot` frames (`-format llm|json`).
- **`-format pprof`**: Zero-dependency gzipped Google `perftools.profiles.Profile` (`.pb.gz`) directly consumable by `go tool pprof` (with `samples`, `arena` bytes on `iets`, and `time` ns when `-trace-calls` is set).
- **`-format html`**: Self-contained single-file HTML report (zero CDN dependencies) with interactive zoomable/searchable icicle SVG flamegraph, sandwich caller/callee view, `/proc` RSS timeline sparkline, NixOS modules & top option-paths panel, IFD/store-copy summary, Call-Graph Dominators, OOM banner, and `RT001`–`RT031` badges.
- **`-format speedscope`**: [Speedscope](https://www.speedscope.app/) JSON profile (`fileFormatVersion: 0.0.1`).
- **`-format firefox`**: [Firefox Profiler](https://profiler.firefox.com/) JSON profile.

```sh
nixperf profile -live -format pprof -out eval.pb.gz .#packages.x86_64-linux.default && go tool pprof -top eval.pb.gz
nixperf profile -dual .#packages.x86_64-linux.default
nixperf profile -evaluator iets -profile-mode alloc -format html -out alloc-flamegraph.html .#packages.x86_64-linux.default
nixperf profile -format speedscope -out profile.speedscope.json .#nixosConfigurations.myhost.config.system.build.toplevel
nixperf profile -format firefox -out profile.firefox.json .#packages.x86_64-linux.default
```

---

## Statistical Profile Diffing & Red/Blue Diff HTML (`nixperf compare`)

`nixperf compare` diffs two eval profile JSON snapshots (`baseline.json` and `candidate.json`) using `benchstat`-grade statistics across multi-run samples (Welch's t-test, Mann-Whitney U, bootstrap 95% confidence intervals, geometric mean) and supports CI regression gates (`-max-time-regression`, `-max-rss-regression`, `-max-alloc-regression`). When given two `nixperf build -format json` snapshots, `compare` automatically detects `BuildProfile` JSON and renders critical-path, wall-time, cache-hit, derivation, phase, and `BRT001`–`BRT008` anomaly deltas (`-format llm|json`):

- **`-format llm`** (default): Markdown summary with statistical significance markers (`p < 0.05`) and function/primop/dominator deltas.
- **`-format json`**: Machine-readable diff payload.
- **`-format html`**: Self-contained interactive **Red/Blue Differential Flamegraph** HTML report highlighting regressions in red and speedups in blue.

```sh
nixperf compare -max-time-regression 10 -max-rss-regression 10 before.json after.json
nixperf compare -format html before.json after.json > diff.html
```

---

## Model Context Protocol Server (`nixperf serve mcp` / `nixperf mcp`)

`nixperf serve mcp` (or standalone alias `nixperf mcp`) starts a JSON-RPC 2.0 MCP server over `stdin`/`stdout` so AI coding agents (Claude Code, Codex, Cursor, Windsurf, etc.) can invoke `nixperf` natively without shell-escaping friction.

### Exposed MCP Tools (13)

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
| `static_cost` | Static symbolic cost polynomial ($O(1)$–$O(2^N)$) & WHNF thunk-tower abstract interpretation (zero evaluator required). |
| `drv_closure` | Derivation (`.drv`) closure bloat, critical-path depth, and rebuild blast-radius simulation (`llm`/`json`/`mermaid`/`html`). |
| `structural_refactor` | Strictly dry-run preview of whole-file hoisting refactors (`PERF112`/`228`/`229`) and advisory `flake.lock` `.follows` audit (`PERF078`; never writes files or `flake.nix`). |
| `build_plan_audit` | Zero-build `.drv` build-plan audit (`BLD001`–`BLD014`), 3-channel source trace-back, and strictly dry-run capture-safe auto-fix diff preview (never writes files). |
| `build_profile` | Live `nix build` or offline `from_log` build execution profiler returning weighted critical path, `stdenv` phase breakdowns, parallelism KPIs, and `BRT001`–`BRT008` anomalies (`llm`/`json`/`trace`). |

### Client Configuration Example

```json
{
  "mcpServers": {
    "nixperf": {
      "command": "nixperf",
      "args": ["serve", "mcp"]
    }
  }
}
```

---

## Language Server Protocol (`nixperf serve lsp` / `nixperf lsp`)

`nixperf serve lsp` (or standalone alias `nixperf lsp`) starts an LSP 3.17 server over `stdin`/`stdout` with real-time Nix performance intelligence:

- **Live Diagnostics (`textDocument/publishDiagnostics`)**: Runs all 242 lint rules on open/change/save with clickable documentation URLs.
- **Calibrated Cost Hover (`textDocument/hover`)**: Displays rule explanations, `EvaluatorImpact` classification, and E-Graph calibrated cost estimates for `-target nix|iets|both`.
- **Code Actions (`textDocument/codeAction`)**: Offers one-click `quickfix` actions for deterministic auto-fixes and `refactor.rewrite` actions for E-Graph superoptimizer rewrites.

```sh
nixperf serve lsp -target both
```
