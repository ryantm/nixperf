# Differential Soundness & Parser Fuzzing Report (Wave 9)

- **Seed**: `20260401` (deterministic, seed-reproducible PRNG in [`internal/fuzz/generator.go`](../internal/fuzz/generator.go))
- **Evaluators**:
  - `nix-instantiate` (Determinate Nix 3.25.0) **2.35.6** (`--eval --strict --json`, `--parse`)
  - `iets` **0.4.1** (`eval --strict --json --no-cache`)
- **Test Harness**: [`internal/fuzz/differential_test.go`](../internal/fuzz/differential_test.go), [`internal/fuzz/soundness_test.go`](../internal/fuzz/soundness_test.go)
- **Verification Command**: `nix develop --command go test -race -v -count=1 ./internal/fuzz/...`

---

## Executive Summary

| Engine / Suite | Expressions Fuzzed | Rewrites Fired | Live Nix Checks | Live `iets` Checks | Parse / Idempotence Failures | Semantic / Soundness Failures | Status |
|---|---:|---:|---:|---:|---:|---:|---|
| `nixparse.ParseBytes` vs `nix-instantiate --parse` | 360 | — | 360 | 60 (spot parity) | 0 | 0 | **PASS (100%)** |
| `refactor.RefactorSource` (`PERF112`, `PERF228`, `PERF229`) | 180 | 163 files / 187 changes | 163 | 163 | 0 | 0 | **PASS (100%)** |
| `lint.ApplyFixes` + `ApplyFixesConverge` | 260 | 205 files / 232 fixes (65 rules) | 205 | 205 | 0 | 11 (8 distinct root triggers) | **BUGS FOUND** |
| `egraph` + `superopt` (`target=nix`) | 180 | 157 egraph / 140 superopt (99 rules) | 273 | 273 | 0 | 24 | **BUGS FOUND** |
| `egraph` + `superopt` (`target=iets`) | 180 | 155 egraph / 138 superopt (97 rules) | 269 | 269 | 0 | 24 | **BUGS FOUND** |
| `egraph` + `superopt` (`target=both`) | 180 | 156 egraph / 139 superopt (98 rules) | 271 | 271 | 0 | 24 | **BUGS FOUND** |
| Cross-Evaluator Parity (`nix-instantiate` vs `iets`) | 730 | — | 730 | 730 | — | 0 | **730/730 (100.00%)** |

### Key Highlights
- **Zero parser discrepancies**: `nixparse.ParseBytes` accepted **360/360 (100%)** valid Nix expressions accepted by `nix-instantiate --parse`, including indented strings, nested antiquotations, tight token boundaries (`(x)-1`, `in{...}`, `then(...)else(...)`, `f or`, legacy `let { body = ...; }`), comments, paths, floats, and mutated syntax — with **0 invalid AST spans**.
- **Zero refactorer bugs**: `refactor.RefactorSource` applied **187 structural transforms** (`PERF112`: 53, `PERF228`: 102, `PERF229`: 32) across 163/180 fuzzed files with shadowing, `with`, `rec`, comments, token boundaries, empty lists, and lazy throwing invariants — achieving **100% parse validity, 100% pass-2 idempotence, and 163/163 byte-for-byte JSON parity** on both Nix 2.35.6 and `iets 0.4.1`.
- **100.00% evaluator parity**: Across **730** diverse Nix expressions (parser corpus + lint corpus + refactor corpus + `MiniLibArgs` prelude), `nix-instantiate 2.35.6` and `iets 0.4.1` produced **100.00% identical JSON outputs and exit statuses (730/730)**.
- **Zero syntax/parse or idempotence regressions across all rewriters**: Every rewrite emitted by `lint`, `refactor`, `egraph`, and `superopt` parsed cleanly under both `nixparse.ParseBytes` and `nix-instantiate --parse`, and passed convergence/idempotence checks.
- **5 distinct soundness bug classes uncovered** in `internal/lint`, `internal/egraph`, and `internal/superopt` — all preserved as live red->green failing tests in `internal/fuzz/` for Wave 10 remediation.

---

## Detailed Bug Catalog

### BUG-1 [HIGH — Miscompilation]: `internal/lint` ignores local lexical shadowing across auto-fixable rules

- **Engine**: `internal/lint` (`AnalyzeFile` + `ApplyFixes`)
- **Confirmed Rules**: `PERF009`, `PERF076`, `PERF098`, `PERF120`, `PERF136` (systemic: rules matching bare `map`, `filter`, `elem`, or `lib.*` do not check whether the callee identifier is shadowed by an enclosing `let`/`rec`/`with`/lambda binding)
- **Minimal Reproducers & Live Evaluator Outputs (identical on Nix 2.35.6 and `iets 0.4.1`)**:

| Rule | Before | After (`lint -fix`) | Before Eval | After Eval |
|---|---|---|---|---|
| `PERF076` | `let map = f: xs: [ 999 ]; in map (x: x) [ 1 2 3 ]` | `let map = f: xs: [ 999 ]; in [ 1 2 3 ]` | `[999]` | `[1,2,3]` |
| `PERF120` | `let lib = { singleton = x: [ x x ]; }; in lib.singleton 1` | `let lib = { singleton = x: [ x x ]; }; in [ 1 ]` | `[1,1]` | `[1]` |
| `PERF009` | `let elem = a: b: false; in elem "a" (builtins.attrNames { a = 1; })` | `let elem = a: b: false; in true` | `false` | `true` |
| `PERF098` | `let lib = { forEach = xs: f: [ 99 ]; }; in lib.forEach [ 1 2 ] (x: x + 1)` | `let lib = { forEach = xs: f: [ 99 ]; }; in builtins.map (x: x + 1) [ 1 2 ]` | `[99]` | `[2,3]` |
| `PERF136` | `let filter = p: xs: [ 42 ]; in filter (x: x > 1) (filter (x: x < 5) [ 1 2 3 ])` | `let filter = p: xs: [ 42 ]; in builtins.filter (x: x < 5 && x > 1) [ 1 2 3 ]` | `[42]` | `[2,3]` |

---

### BUG-2 [HIGH — Runtime Crash on Valid Nix]: `internal/egraph` + `internal/superopt` `catAttrs` rewrite crashes on heterogeneous lists

- **Engine**: `internal/egraph` (`rules.go:691` `map-filter-catAttrs`, `rules.go:721` `concatMap-catAttrs`) & `internal/superopt` (all cost models: `nix`, `iets`, `both`)
- **Root Cause**: In Nix, `42 ? k` evaluates safely to `false`, so `builtins.map (x: x.k) (builtins.filter (x: x ? k) xs)` tolerates non-attrset elements in `xs`. By contrast, `builtins.catAttrs "k" xs` throws a runtime type error if ANY element of `xs` is not an attrset. (`internal/lint` already marks `PERF058` as `Safe: false` for this reason, but `egraph` applies it unconditionally.)
- **Minimal Reproducer**:
  - **Before**: `builtins.map (x: x.k) (builtins.filter (x: x ? k) [ { k = 1; } 42 ])`
  - **After**: `builtins.catAttrs "k" [ { k = 1; } 42 ]`
  - **Nix 2.35.6 & `iets 0.4.1`**: Before = `[1]` (exit 0) -> After = **CRASH** (`error: expected a set but found an integer: 42`, exit 1).

---

### BUG-3 [HIGH — Miscompilation]: `internal/superopt` + `internal/egraph` ignore `with`-scope shadowing for bare `filter` and `lib.*`

- **Engine**: `internal/superopt` (`superopt.go:335`) & `internal/egraph` (`ast_bridge.go:18`) across all cost models (`nix`, `iets`, `both`)
- **Root Cause**:
  1. `superoptimizeParsedFile` walks `WithExpr.Body` without adding `with`-shadowable names (`filter`, `lib`, etc.) to `shadowed`.
  2. `canonicalBuiltins` maps bare `"filter"` to `builtins.filter`, even though bare `filter` is **not** a top-level global builtin in Nix — it can only be bound by `let`, a lambda parameter, or `with`.
- **Minimal Reproducers (identical on Nix 2.35.6 & `iets 0.4.1`)**:
  - **Rewrite `length-filter-any`**:
    - Before: `with { filter = p: xs: [ ]; }; builtins.length (filter (x: x > 0) [ 1 2 ]) > 0` -> `false`
    - After: `with { filter = p: xs: [ ]; }; builtins.any (x: x > 0) [ 1 2 ]` -> `true`
  - **Rewrite `reverse-involution`**:
    - Before: `with { lib = { reverseList = xs: [ 99 ]; }; }; lib.reverseList (lib.reverseList [ 1 2 ])` -> `[99]`
    - After: `with { lib = { reverseList = xs: [ 99 ]; }; }; [ 1 2 ]` -> `[1,2]`

---

### BUG-4 [MEDIUM-HIGH — Laziness-Breaking Crash]: `filterAttrs` / `overrideExisting` rewrites eagerly force the second attrset on `{}`

- **Engines**:
  - `internal/lint`: `PERF166` / `PERF031` / `PERF032`, `PERF066`
  - `internal/egraph` + `internal/superopt`: `filterAttrs-intersectAttrs`, `filterAttrs-removeAttrs` (all cost models: `nix`, `iets`, `both`)
- **Root Cause**: `lib.filterAttrs (k: _: ...) {}` and `lib.overrideExisting {} other` never evaluate `other` when the first/target attrset is empty (`{}`). Replacing them with `builtins.intersectAttrs other s`, `builtins.removeAttrs s (builtins.attrNames other)`, or `s // builtins.intersectAttrs s other` strictly forces `other`, turning valid expressions into runtime crashes!
- **Minimal Reproducers (identical on Nix 2.35.6 & `iets 0.4.1`)**:
  - **Before (`PERF166`/`PERF032` & `filterAttrs-intersectAttrs`)**:
    `{ lib, emptyAttrs }: lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) emptyAttrs` -> `{}` (exit 0)
  - **After**:
    `{ lib, emptyAttrs }: builtins.intersectAttrs (throw "boom") emptyAttrs` -> **CRASH** (`error: boom`, exit 1)
  - **Before (`PERF166`/`PERF031` & `filterAttrs-removeAttrs`)**:
    `{ lib, emptyAttrs }: lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) emptyAttrs` -> `{}` (exit 0)
  - **After**:
    `{ lib, emptyAttrs }: builtins.removeAttrs emptyAttrs (builtins.attrNames (throw "boom"))` -> **CRASH** (`error: boom`, exit 1)
  - **Before (`PERF066`)**:
    `{ lib, emptyAttrs }: lib.overrideExisting emptyAttrs (throw "boom")` -> `{}` (exit 0)
  - **After**:
    `{ lib, emptyAttrs }: emptyAttrs // builtins.intersectAttrs emptyAttrs (throw "boom")` -> **CRASH** (`error: boom`, exit 1)

---

### BUG-5 [MEDIUM — Strictness / Error-Swallowing Rewrites]: `internal/egraph` turns throwing / ill-typed expressions into values

- **Engine**: `internal/egraph` (`internal/egraph/rules.go`) across all cost models (`nix`, `iets`, `both`)
- **Affected Rules & Minimal Reproducers (Nix 2.35.6 & `iets 0.4.1`)**:
  1. `if-same-branch` (`rules.go:1400`):
     - `if (throw "boom") then 1 else 1` (exit 1: `boom`) -> `1` (exit 0)
     - `if 42 then 1 else 1` (exit 1: type error) -> `1` (exit 0)
  2. `if-bool-id` (`rules.go:1406`):
     - `if 42 then true else false` (exit 1: type error) -> `42` (exit 0)
  3. `elem-filter-any` (`rules.go:787`) & `any-filter-fuse` (`rules.go:835`):
     - `builtins.elem 1 (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])` (exit 1: `boom`, because `builtins.filter` strictly evaluates every element before `elem`) -> `builtins.any (y: (if y == 2 then throw "boom" else true) && y == 1) [ 1 2 ]` (exit 0: `true`, short-circuiting past the throwing element)
     - `builtins.any (x: x == 1) (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])` (exit 1: `boom`) -> `true` (exit 0)
  4. Type-erasing identities on non-matching operand types:
     - `map-id-elim`: `builtins.map (x: x) 42` (type error) -> `42`
     - `concat-empty-right`: `42 ++ [ ]` (type error) -> `42`
     - `update-empty-right`: `42 // { }` (type error) -> `42`
     - `and-true-right`: `42 && true` (type error) -> `42`
     - `or-false-right`: `42 || false` (type error) -> `42`
     - `double-neg-elim`: `!!42` (type error) -> `42`

---

## Corpus Breakdown & Reproducibility

All corpora are deterministically generated from fixed seeds in [`internal/fuzz/generator.go`](../internal/fuzz/generator.go):
- `GenerateParserCorpus(20260401, 360)`: 83 curated torture tests + 277 grammar-generated & mutated Nix expressions (token boundaries, strings, indented strings, antiquotations, comments, lambdas/formals, `let`/`rec`/`inherit`/`with`/`assert`, lazy thunks, floats, paths).
- `GenerateLintFixCorpus(20260402, 260)`: 146 targeted patterns across 65+ distinct auto-fixable lint rules + 35 curated shadowing/laziness/precedence/token-boundary probes + 79 context-mutated compositions.
- `GenerateRefactorCorpus(20260403, 180)`: 60 curated `PERF112`/`PERF228`/`PERF229` edge cases (shadowing, `with`, `rec`, comments, token boundaries, empty lists, nested loops) + 120 randomized multi-transform combinations.
- `GenerateSuperoptCorpus(20260404, 180)`: 138 curated egraph/superopt patterns covering all rule families + laziness/error/shadowing/precedence probes + 42 context-mutated compositions, each tested on both direct `egraph.OptimizeNixExprWithCostModel` and file-level `superopt.Run(Fix: true)` across `nix`, `iets`, and `both` cost models.

Every live evaluator test guards binary lookup with `exec.LookPath("nix-instantiate")` and `exec.LookPath("iets")` so sandboxed `nix flake check` builds pass without external binaries.

---

## Wave 10 Post-Fix Verification

All 5 bug classes cataloged above (BUG-1 through BUG-5) were remediated in Wave 10 (`internal/lint` lexical/`with` shadowing, string unescaping, empty-attrset laziness guards, and scope checks; `internal/egraph` + `internal/superopt` static type/purity/non-empty lattices and `with`-scope tainting) and re-verified with `nix develop --command go test -race -count=1 ./internal/fuzz/...` (0 failures, 0 data races across all 21/21 packages):

| Test Suite | Expressions Fuzzed | Rewrites Fired | Live Nix Checks (`2.35.6`) | Live `iets` Checks (`0.4.1`) | Failures | Status |
|---|---:|---:|---:|---:|---:|---|
| `TestParserDifferential` | 360 | — | 360 | 60 (spot parity) | **0** | **PASS (360/360)** |
| `TestRefactorDifferential` | 180 | 163 files / 187 transforms | 163 | 163 | **0** | **PASS (180/180)** |
| `TestLintAutoFixDifferential` | 260 | 187 files / 213 fixes (66 rules) | 187 | 187 | **0** | **PASS (260/260)** |
| `TestSuperoptAndEGraphDifferential` (`nix`) | 180 | 134 egraph / 120 superopt (86 rules) | 254 | 254 | **0** | **PASS (180/180)** |
| `TestSuperoptAndEGraphDifferential` (`iets`) | 180 | 132 egraph / 118 superopt (84 rules) | 250 | 250 | **0** | **PASS (180/180)** |
| `TestSuperoptAndEGraphDifferential` (`both`) | 180 | 133 egraph / 119 superopt (85 rules) | 252 | 252 | **0** | **PASS (180/180)** |
| `TestEvaluatorParityNixVsIets` | 730 | — | 730 | 730 | **0** | **PASS (730/730)** |

- **Superopt & E-Graph Total**: `180 × 3` cost-model targets (**756 live semantic equivalence checks each** on Nix 2.35.6 and `iets 0.4.1`) — **0 failures**.
- **Combined Differential Soundness**: **0 parse, idempotence, or semantic failures** across **1,466 live Nix checks**, **1,166+ live `iets` checks**, and **730/730 cross-evaluator parity checks**.
- **Real-World Precision Calibration**: Across all **45,995 `nixpkgs` files**, Wave 10 eliminated **-4,068+ false positives and shadowed corruptions** (`21,162 -> 17,251` diagnostics net, including `+157` newly detected `PERF070` `types.attrsOf types.str` findings) and brought real multi-host `nixfiles` (56 files) from `8 -> 2` diagnostics (**0 false positives**).
