# nixperf Architecture & UX Simplification Blueprint

This document summarizes the Wave 7 CLI/UX consolidation completed in `cmd/nixperf/` and provides a concrete, evidence-backed maintainability refactoring blueprint for Wave 8 across `internal/*`.

---

## 1. Completed in Wave 7: `cmd/nixperf/` Decomposition & CLI Consolidation

### Modular File Decomposition

The monolithic `cmd/nixperf/main.go` (1,427 LOC) was split into 6 focused, cohesive files with shared flag/validation/output helpers:

| File | Responsibility |
| --- | --- |
| `cmd/nixperf/main.go` | Entrypoint dispatch, grouped 3-section `printUsage()`, `nixperf help <command>`, version, and legacy aliases |
| `cmd/nixperf/flags.go` | Shared CLI plumbing: `multiFlag`, `splitPassthroughArgs`, `parseFlags`, `extractInstallable`, `validateEvaluator`, `validateTarget`, `parseSizeList`, `writeOutput`, and `extractModeFlag` |
| `cmd/nixperf/cmd_lint.go` | `lint`, `rules`, `superopt` |
| `cmd/nixperf/cmd_profile.go` | `profile` (with `-scale`), `optimize` (with `-autotune`), `compare` (with `-duel`), plus standalone `scale`, `duel`, `autotune` |
| `cmd/nixperf/cmd_analyze.go` | `complexity` (with `-bisect`), `bisect`, `graph` |
| `cmd/nixperf/cmd_serve.go` | `serve <mcp\|lsp>` umbrella plus standalone `mcp` and `lsp` |

### Simplified User-Facing Surface (100% Backwards-Compatible)

Top-level `nixperf --help` now presents **10 primary commands** across 3 intuitive groups instead of 15 flat commands:

1. **Core Workflow (5):** `lint`, `profile`, `optimize`, `compare`, `complexity`
2. **Inspect & Fix (2):** `superopt`, `graph`
3. **Editor, Agent & Reference (3):** `serve` (`mcp` / `lsp`), `rules`, `version`

Overlapping commands are folded into intuitive mode flags on the Core 5 while preserving every standalone command (`scale`, `duel`, `bisect`, `autotune`, `mcp`, `lsp`) as an identical alias:

- `nixperf serve <mcp|lsp> [flags]` ← `mcp`, `lsp`
- `nixperf profile -scale [workers] [flags]` ← `scale`
- `nixperf compare -duel [flags]` ← `duel`
- `nixperf optimize -autotune [flags]` ← `autotune`
- `nixperf complexity -bisect [flags]` ← `bisect`
- `nixperf help <command>` (including `nixperf help serve mcp` / `lsp`)

### Wave 8 CLI Integration Plan (Keeping the Surface Small)

When wiring Wave 7's new internal engines into `cmd/nixperf/` in Wave 8, prefer flags on existing commands over new top-level commands:

| Wave 7 Package | Recommended CLI Surface | Why |
| --- | --- | --- |
| `internal/cache` + `WatchPaths` | `nixperf lint -cache` / `-watch` | Natural execution modes of `lint`, zero new top-level commands |
| `internal/profile` (`FormatPprof`, `RunIetsDual`, `LiveWriter`) | `nixperf profile -format pprof`, `-dual`, `-live` | Direct extensions of `profile` output & sampling modes |
| `internal/absint` | `nixperf complexity -static` (with optional `cost` alias) | Unifies static symbolic Big-O with empirical Big-O under `complexity` |
| `internal/refactor` | `nixperf refactor` (under *Inspect & Fix*) or `lint -refactor` | Structural multi-site hoisting + advisory `flake.lock` audit |
| `internal/closure` | `nixperf closure` (under *Inspect & Fix*) | Distinct `.drv` ATerm & rebuild blast-radius domain |

This keeps top-level help at 10–12 commands even after shipping 5 major new engines.

---

## 2. Internal Codebase Footprint Snapshot

Non-test Go source lines across `internal/*` (pre-Wave 7 integration):

| Package | Non-Test Files | Source LOC | Test LOC | Notes |
| --- | ---: | ---: | ---: | --- |
| `internal/lint` | 56 | 24,832 | 3,674 | Includes 36 `rules_mined*.go` files (12,033 LOC; 242 rules) |
| `internal/profile` | 18 | 6,933 | 1,235 | Core Nix/iets runners, flamegraphs, HTML, NixOS modules |
| `internal/egraph` | 6 | 5,006 | 1,074 | Equality saturation engine + calibrated cost models |
| `internal/graph` | 3 | 3,229 | 770 | Static dependency graph, blame chains, Mermaid |
| `internal/complexity` | 4 | 3,161 | 676 | Empirical Big-O fitting, library hunter, git bisect |
| `internal/nixparse` | 5 | 2,321 | 697 | Zero-dep Nix lexer/parser/AST |
| `internal/compare` | 3 | 2,055 | 614 | Profile diffing, differential HTML, `nix` vs `iets` duel |
| `internal/superopt` | 2 | 1,958 | 207 | File-level superoptimizer & prelude synthesis |
| `internal/lsp` | 3 | 1,658 | 1,209 | LSP 3.17 server |
| `internal/mcp` | 2 | 1,183 | 728 | MCP JSON-RPC 2.0 server |
| `internal/autotune` | 2 | 969 | 804 | Speculative patch tournament + parity checker |
| `internal/optimize` | 3 | 824 | 329 | Combined profile + lint + superopt report |
| `internal/config` | 1 | 704 | 276 | `nixperf.toml` parser & discovery |
| `internal/stats` | 1 | 569 | 277 | Welch t-test, Mann-Whitney U, bootstrap CI |
| `internal/report` | 0 | 0 | 0 | **Empty directory** — ready for shared report utilities |

---

## 3. Wave 8 Refactoring Blueprint (Ranked by Lines Removed vs Risk)

### Rank 1 — Populate `internal/report/` for Shared JSON, Delta, and Source-Snippet Helpers
- **Estimated reduction:** ~180–250 LOC removed | **Risk:** Very Low
- **Duplicated implementations found:**
  - **JSON marshaling boilerplate (17 sites):** Identical `json.MarshalIndent(v, "", "  ")` + trailing newline wrappers exist across 12 `Format*JSON` functions:
    - `internal/autotune/format.go:147`
    - `internal/compare/compare.go:511` & `internal/compare/duel.go:430`
    - `internal/complexity/runner.go:591`, `bisect.go:725`, `hunt.go:1600`
    - `internal/graph/format.go:11`
    - `internal/lint/format.go:105` (plus SARIF `:259`)
    - `internal/optimize/optimize.go:330`
    - `internal/profile/format.go:10` & `iets_scaling.go:531` (plus exports `export.go:123,559`)
    - `internal/superopt/superopt.go:646`
  - **Percentage delta math (5 copies across 4 packages):**
    - `internal/stats/stats.go:475` (`pctDelta(before, after float64)`)
    - `internal/superopt/superopt.go:540` (`pctDelta(before, after int64)`)
    - `internal/complexity/bisect.go:329` (`computeDeltaPct(val, baseline float64)`)
    - `internal/autotune/autotune.go:787` (`pctDeltaFloat`) & `:794` (`pctDeltaInt64`)
  - **Source line / snippet lookup:**
    - `internal/complexity/runner.go:464` (`readSourceLine`) vs `internal/profile/flamegraph.go:554` (`lookupLineSnippet`) vs `internal/autotune/autotune.go:811` (`firstLine`).
  - **Median computation:**
    - `internal/profile/runner.go:429` (`medianFloat`) & `:440` (`medianInt64`) duplicate `internal/stats/stats.go:62,130` (`Summary` / `quantileSorted`).
- **Action:** Implement `report.MarshalJSON(v any)`, `report.PctDelta(before, after float64)`, `report.ReadSourceLine(cache, file, line)`, and reuse `stats.Summary` for medians. Keep existing exported `Format*JSON` functions as 1-line delegators for API stability.

### Rank 2 — Unify Nix / `iets` Subprocess Stats Execution & Evaluator Normalization
- **Estimated reduction:** ~280–350 LOC removed | **Risk:** Low–Medium
- **Duplicated implementations found:**
  - **Evaluator & target normalization:**
    - `normalizeEvaluator` duplicated in `internal/profile/iets.go:402` and `internal/autotune/autotune.go:196`, plus inline switches in `internal/complexity/{runner,bisect,hunt}.go`.
    - Cost target resolution duplicated in `internal/optimize/superopt_guided.go:31` (`resolveSuperoptTarget`) and `internal/autotune/autotune.go:203` (`resolveCostTarget`).
  - **Subprocess stats runner (14 `exec.CommandContext` sites across 4 packages):**
    - `internal/profile/runner.go:282`, `iets.go:103`, `iets_scaling.go:289`
    - `internal/complexity/runner.go:341,364,422` (`evalAtSize` / `evalAtSizeIets`)
    - `internal/complexity/bisect.go:440,460,514` (`evalSingleCounterNix` / `evalSingleCounterIets`)
    - `internal/complexity/hunt.go:694,698,718,722`
    - `internal/superopt/superopt.go:459,480,526` (`runNixStats` + equivalence checks)
    - All repeat temp-dir creation, `NIX_SHOW_STATS=1`/`NIX_SHOW_STATS_PATH`, `IETS_STATS=1`/`IETS_PROGRESS=0`, wall timing, stderr capture, and `ParseNixStats`/`ParseIetsStats`.
- **Action:** Export `profile.NormalizeEvaluator`, `profile.ResolveCostTarget`, and `profile.EvalStats(ctx, EvalStatsOptions)` (single-shot `nix`/`nix-instantiate`/`iets` counter measurement) so `complexity`, `bisect`, `hunt`, `superopt`, and `autotune` share one well-tested runner.

### Rank 3 — Consolidate Shared AST Predicates in `internal/nixparse` & Path Normalization
- **Estimated reduction:** ~150–220 LOC removed | **Risk:** Low
- **Duplicated implementations found:**
  - **AST literal/string predicates:**
    - `isStaticStringExpr`: `internal/lint/rules_mined.go:27` and `internal/superopt/synthesize.go:1273`
    - `staticStringOf` / `staticStringVal`: `internal/lint/rules_mined8.go:399` and `internal/superopt/synthesize.go:1266`
    - Integer literal helpers fragmented across `internal/lint/scope.go:227` (`isIntLitValue`), `rules_mined3.go:28` (`isNonNegIntLit`), `rules_mined6.go:176` (`isIntLitZero`), and `rules_mined15.go:197` (`extractSignedIntLit`).
  - **Path canonicalization / repo-relative cleaning:**
    - `internal/lint/crossfile_interproc.go:51` (`canonicalPath`)
    - `internal/lint/diff_filter.go:153` (`cleanRepoRelPath`)
    - `internal/config/config.go:383` (`normalizeRelPath`)
    - `internal/profile/flamegraph.go:485` (`normalizeFilePath`)
    - `internal/graph/graph.go:446` (`pathDir`)
- **Action:** Add `nixparse.StaticString(e Expr) (string, bool)` and `nixparse.StaticInt(e Expr) (int64, bool)` alongside existing `nixparse.UnwrapParen` and `nixparse.StaticCallPath`. Consolidate canonical/relative path helpers in `internal/report/paths.go` (or `internal/config`).

### Rank 4 — Extract Shared Standalone HTML/CSS Report Shell (`internal/report/html.go`)
- **Estimated reduction:** ~250–350 LOC removed | **Risk:** Medium (requires HTML snapshot checks)
- **Duplicated implementations found:**
  - `internal/profile/html.go:68`, `internal/compare/diff_html.go:56`, and Wave 7's `internal/closure/format.go` each inline full `<!DOCTYPE html>` headers, dark/light CSS token blocks, KPI metric cards, and table rendering helpers.
- **Action:** Build a tiny zero-dep HTML layout builder in `internal/report/html.go` (`Page`, `Card`, `Table`, shared CSS theme) used by `profile`, `compare`, and `closure` HTML reports for uniform visual polish and single-place styling fixes.

### Rank 5 — Reorganize `internal/lint/rules_mined*.go` by Domain & Sharpen Analysis Boundaries
- **Estimated reduction:** ~200–400 LOC of duplicated local helpers + dramatic navigation improvement | **Risk:** Medium (mechanical moves; guarded by full `lint` + `docs_test.go` suite)
- **Current pain points:**
  - 36 chronologically numbered files (`rules_mined.go` through `rules_mined36.go`, 12,033 LOC) make locating a rule require full-text search and encourage ad-hoc helper duplication inside each file.
  - **Overlapping engine boundaries:**
    1. **E-Graph candidate selection (`internal/lint/plt_egraph.go:44` vs `internal/superopt/superopt.go:352`):** Both wrap `egraph.OptimizeNixExpr` with separate candidate filters (`isEGraphLintTrigger` vs `isSuperoptCandidate`) and separate cost-drop gates (`120.0` vs `50.0`). Moving a parameterized candidate predicate into `internal/egraph` ensures `lint` (`PERF239`), `superopt`, `lsp`, and `autotune` stay consistent.
    2. **Abstract interpretation (`internal/lint/plt_abstract.go` vs Wave 7 `internal/absint/`):** `plt_abstract.go` mixes repo-root/IFD taint tracking (`taintRepoRoot`, `taintDerivation`) with 1-hop quadratic fold-helper summaries (`foldHelperSummary`). In Wave 8, keep `plt_abstract.go` focused on taint/IFD rules while delegating multi-hop complexity and recursion analysis to `internal/absint/`.
    3. **MCP & LSP tool glue (`internal/mcp/tools.go` & `internal/lsp/handlers.go`):** Expose Wave 7 engines (`absint`, `closure`, `refactor`, `cache`) through thin shared option builders so CLI, MCP, and LSP never drift on defaults or validation.
- **Action:** In Wave 8, regroup `rules_mined*.go` into domain files matching `RuleMeta.Category` (`rules_collections.go`, `rules_strings.go`, `rules_attrsets.go`, `rules_nixos.go`, `rules_derivations.go`, `rules_imports.go`, `rules_algebra.go`) without changing any rule ID (`PERF001`–`PERF242`), and unify the `egraph` candidate selector.

---

## 4. Summary Impact Table

| Wave 8 Priority | Target Area | Est. Net LOC Removed | Risk | Main Payoff |
| :---: | --- | ---: | :---: | --- |
| 1 | `internal/report/` (JSON, deltas, snippets, medians) | 180–250 | Very Low | Eliminates 17 JSON & 5 delta duplicates; uses existing empty package |
| 2 | `profile.EvalStats` + evaluator normalization | 280–350 | Low–Med | Single `nix`/`iets` stats runner across 4 packages |
| 3 | `nixparse` static literal predicates + path helpers | 150–220 | Low | Stops AST & path normalization drift |
| 4 | `internal/report/html.go` shared HTML/CSS shell | 250–350 | Medium | Consistent UI across `profile`, `compare`, and `closure` HTML |
| 5 | Domain-grouped lint rules + `egraph`/`absint` boundaries | 200–400 | Medium | Makes 24.8k LOC `internal/lint/` navigable and cohesive |
| **Total** | | **~1,060–1,570 LOC** | | Cleaner, faster-to-evolve zero-dep Go architecture |
