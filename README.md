# nixperf

**`nixperf`** is a fast, zero-dependency Go CLI designed for **LLMs and Nix engineers** to measure, diagnose, lint, and optimize Nix expressions for **evaluation time, CPU, and memory usage**.

- **Documentation & Rule Reference**: https://ryantm.github.io/nixperf/ (built with [mmdoc](https://github.com/ryantm/mmdoc) — also available as agent-friendly [`llms.txt`](https://ryantm.github.io/nixperf/llms.txt) and [`llms-full.txt`](https://ryantm.github.io/nixperf/llms-full.txt))
- **Rule Explanations**: https://ryantm.github.io/nixperf/rules/ (`PERF001`–`PERF242`)
- **Runtime Anomalies**: https://ryantm.github.io/nixperf/anomalies/ (`RT001`–`RT028`)

## Key Capabilities

1. **LLM-Digestible Evaluation Traces (`nixperf profile`)**
   - Combines OS-level `getrusage` (**wall time, user/sys CPU, peak RSS**), Nix evaluator stats (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`: **GC time/fraction, GC total allocated bytes, values/sets/lists/envs/symbols breakdown, thunks, `//` copy counts, `++` concats, primop & function counts**), **folded flamegraph call stacks**, optional **nanosecond `--trace-function-calls`**, and **Import From Derivation (IFD)** detection.
   - Normalizes `/nix/store/<hash>-<name>/...` store paths, collapses recursive stack cycles (`[x200]`), computes **Call-Graph Dominator Choke-Points** (Cooper-Harvey-Kennedy iterative dominators ranked by `Retained %` subtree weight) and **Memoization ROI Candidates**, attributes nixpkgs/library time back to **user-code boundary callers**, embeds inline source snippets, and automatically flags runtime anomalies (`RT001`–`RT028`).
   - Supports **both C++ Nix and Rust `iets` (`-evaluator iets`)**: captures `IETS_STATS=1` bump-arena per-object allocation breakdowns, `IETS_PROFILE=eval|alloc` time & allocation flamegraphs (with `«__builtin»` frame normalization so `nixperf compare` works across Nix and `iets`!), and `IETS_EVENTS=store` store-copy telemetry.
   - Supports multi-run median benchmarking (`-runs N -warmup W`) and automatic exact-call resampling (`freq=0`) for fast sub-350ms evaluations without biasing wall/RSS numbers.

2. **Combined Static + Dynamic Optimization Dossier (`nixperf optimize`)**
   - Profiles your Nix evaluation, automatically discovers user-code `.nix` files in the hot call paths, lints them, **cross-references static pathological patterns directly with measured runtime hotspots**, and emits **profile-guided dynamic hotspot diagnostics (`PG001`–`PG014`)** for scale-dependent patterns confirmed hot at ≥2% runtime share.

3. **Before/After Verification & CI Regression Gating (`nixperf compare`)**
   - Diffs two profile JSON snapshots across wall time, CPU, GC, peak RSS, GC allocations, thunks, `//` copies, `++` concats, **exact per-function and per-primop call-count deltas**, **call-graph dominator shifts**, resolved/new anomalies, and flamegraph hotspot shifts.
   - Optional CI gates (`-max-time-regression`, `-max-rss-regression`, `-max-alloc-regression`).

4. **E-Graph Equality-Saturation Superoptimizer (`nixperf superopt`)**
   - Pure-Go Equality Saturation engine with an empirically calibrated Nix C++ evaluator cost model that solves the phase-ordering problem to discover multi-step deforestation, `catAttrs`/`intersectAttrs`/`removeAttrs` synthesis, `mapAttrs` fusion, and `lib.pipe` collapses across expressions or repositories.
   - Closed-loop `-verify` mode runs live `nix-instantiate --eval --strict` semantic equivalence checks (`orig == opt`) and `NIX_SHOW_STATS` allocation/call benchmarks on every discovered rewrite.

5. **Deterministic Empirical Asymptotic Complexity Profiler (`nixperf complexity`)**
   - Sweeps parameterized Nix expressions across input sizes $N$ (`-sizes 20,40,80,160`) using exact, zero-noise Nix evaluator counters (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`) to classify $O(1)$ / $O(\log N)$ / $O(N)$ / $O(N \log N)$ / $O(N^2)$ / $O(N^3)$ / $O(b^N)$ per function, per primop, and per allocation bucket — pinpointing superlinear bottlenecks with exact `file:line:col` attribution and $N=10,000$ forecasts even when wall-clock time is flat.

6. **Ultra-Fast Static Linter & Deterministic Auto-Fixer (`nixperf lint`)**
   - Hand-written zero-dependency Nix lexer/parser + single-pass parallel AST analyzer + whole-program cross-file/`flake.lock` graph pass scanning **>140 MiB/s** (45,995 `nixpkgs` files in ~1s).
   - Detects **242 pathological Nix patterns (`PERF001`–`PERF242`)** across **PLT program analysis & evaluation complexity** (E-Graph multi-step algebraic fusion, cross-file inter-procedural quadratic fold summary propagation, cross-file heavy-module parameterized import amplification, NixOS module eager top-level I/O spine leaks, demand/usage cardinality cross-`let` deforestation, Safe-for-Space closure `Env` leak detection, abstract taint propagation for indirect repo-root `src` & hidden IFD, intra-file inter-procedural quadratic fold summaries, Bird-Meertens catamorphism quantifier-over-concat fusion, `foldl'`/`foldlAttrs` WHNF container accumulator thunk leaks, $O(n^2)$ folds, $O(n^3)$ `unique`-in-fold, $O(n^2 \log n)$ `deepSeq`-in-fold, O(n^2) `lib.compareLists lib.compare`, per-key `removeAttrs` folds & nested `removeAttrs`, `elem`-in-loop, tiny & large static `elem` lookups, static-enum `findFirstIndex`, string-eq `findFirst`, counting `foldl' (acc: _: acc + 1)`, `any (x: x == val)`/`all (x: x != val)` over `elem`, `elem val (map f xs)` over `any`, `any`/`all` over `filter`, `head`/`last`/`elemAt` over `map`, single-key `filterAttrs (k: _: k == "key")`, emptiness checks over `map`/`reverseList`/`sort`/`unique`/`listToAttrs`/`mapAttrs`, loop-invariant expensive computations in traversal callbacks, nested `filter`/`map`/`mapAttrs`, key-only `filterAttrs` over `mapAttrs`, `filterAttrs ... == { }` emptiness checks, `mapAttrsToList` over `filterAttrs` unused-key/unused-value, `filter` over `attrNames` key intersection, static & dynamic literal-list `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath`, `imap0` unused-value, `concatLists` of literal lists, static/empty-affix `removePrefix`/`removeSuffix`/`hasPrefix`/`hasSuffix`/`hasInfix`, constant-predicate `any`/`all`/`count` & zero-count `sublist`, constant `cmakeBool`/`cmakeFeature`/`mesonBool`/`mesonEnable`/`mesonOption`/`enableFeature`/`withFeature`, trivial `fileset.unions`, static `versions.pad`/`fixedWidthNumber`/`getName`/`getVersion`/`splitVersion`, shallow `lib.matchAttrs`, `lib.boolToYesNo`/`mapNullable`/`concat`, static `toHexString`/`fromHexString` & zero-count `takeEnd`/`dropEnd`, trivial `unique`/`uniqueStrings`, identity `concatMap`, empty-collection & empty recursive/zip/indexed/combinatorial helpers (`updateManyAttrsByPath`, `filterAttrsRecursive`, `mapAttrsRecursive`, `zipLists`, `imap0`/`imap1`, `concatImapStrings`, `mutuallyExclusive`, `cartesianProduct`, `attrsToList`, `crossLists`, pure-Nix `foldr`/`foldl` on `[ ]`), singleton string `concatStringsSep`, deprecated `overrideDerivation` & no-op `.override { }` / `.overrideAttrs { }`, `generators.toJSON { }`, static `escapeRegex`/`escapeXML`/`escapeShellArg`/`escapeNixIdentifier`/`escapeNixString`/`sanitizeDerivationName`/`normalizePath`, static `versionOlder`/`versionAtLeast`, trivial `partition`/`groupBy`/`sort`, static `showAttrPath`/`baseNameOf`/`dirOf`/`toJSON`/`typeOf`, unlocked `getFlake` & loop `trace`, static literal `take`/`drop`/`init`, trivial `naturalSort`/`sortOn`, empty `zipAttrs`/`zipAttrsWith`/`toShellVars`, static `charToInt`, static literal `length`/`tail`/`attrValues`/`?`/`hasAttr` & `genList f 0`, single-side `lib.partition`, `elem`/`any`/`all`/`length` over `a ++ b`, `sort (a: b: a < b)` & `foldl' (a: b: a + b)` missing C++ primop fast paths, `lib.count`, `lib.getAttrs` static lists, static `listToAttrs` literals, small static `lib.genAttrs`, `lib.filterAttrs` over `intersectAttrs`/`removeAttrs`, trivial `lib.composeManyExtensions`, chained `.overrideAttrs`/`.override`, `lib.foldAttrs` lazy `foldr`, `lib.replaceString`, `lib.singleton`, `lib.toList` known types, `lib.boolToString`, `lib.defaultTo`, `lib.isDerivation` in loops, `lib.drop 1`, `lib.stringAsChars`, static `lib.stringToCharacters`, `lib.toLower`/`toUpper`/`trim`, empty `makeBinPath`/`makeLibraryPath`/`makeSearchPath`/`makeSearchPathOutput`/`escapeShellArgs`, `lib.range`, `lib.toInt`, `lib.concatLines`, `lib.intersperse`/`reverseList`, `head`/`last`/`elemAt`, `substring`/`replaceStrings`/`fixedWidthString`, `attrNames`, & `lib.versions.*`, `lib.concatLines (map ...)`, `concatStringsSep` of `lib.optional`, `head`/`last`/`elemAt N`, `length > 1`, & static literals over `lib.splitString`, redundant `if hasPrefix`/`hasSuffix` before `removePrefix`/`removeSuffix`, loop-body static `lib.hasPrefix`/`lib.hasSuffix`/`lib.hasInfix`, `if hasAttr ... then getAttr ... else ...`, constant-bool `lib.optional*`, adjacent same-condition & complementary `lib.optionalAttrs`, `lib.optionals`, & `lib.optionalString`, 2-element `concatLists [ a b ]`, loop-body `lib.min`/`lib.max`, double idempotent `flatten`/`toLower`/`toUpper`/`trim`/`cleanSource`, `lib.mergeAttrs`/`lib.replicate`/`lib.flip`/`lib.id`/`lib.const` pure-Nix combinators, single-key `lib.concatMapAttrs`, `listToAttrs (mapAttrsToList ...)`, `mapAttrs`/`mapAttrs'` over `genAttrs`, `mapAttrs'` over `filterAttrs`, redundant non-empty `optionals`/`optionalString`/`optionalAttrs` guards, inline attrset dispatch `{ ... }.${x}`, chained binary string `+`, multi-dynamic attrset literal $O(K(S+K)\log(S+K))$ sorting, empty `let in`, `scopedImport` cache bypass, `tryEval` in loops, unhoisted `lib.*` selects in loops, shallow `recursiveUpdate`, unbounded `mapAttrsRecursive` on `pkgs`, expensive `sort` comparators, eta-reducible loop callbacks, single-attr `inherit (expr) a;` in loops, chained literal `//` updates, unused-key & unused-value attrset traversals, `lib.forEach`, small literal `concatStringsSep`, pure-Nix wrappers over C++ primops, redundant transforms & pipes), **flake & cross-file import/data graphs** (1-hop & multi-hop transitive duplicate `nixpkgs` in `flake.lock`, repeated cross-file `import nixpkgs` / parameterized local imports, cross-file repeated data reads on the same local file/directory, system-only flake `import nixpkgs`), **NixOS/Home Manager modules** (strict `types.attrsOf` on packages/attrsets/submodules/`submoduleWith`, `types.either`/`oneOf` ordering, dynamic `imports`, redundant/nested `mkMerge`, nested `mkIf`, constant-bool `mkIf true` / dead `mkIf false`), **store I/O & eval cache** (unfiltered `./.`/`../.` & `builtins.path { path = ./.; }` without `filter`, parent-dir `"${./.}/file"` interpolations, path literals in `stringLength`/`substring`/`unsafeDiscardStringContext`, legacy `sourceByRegex`/`sourceByGlobs`/`sourceFilesBySuffices` & stacked `filterSource`, IFD, unpinned `fetchTarball`/`fetchurl`, non-shallow remote `builtins.fetchGit`, impure `currentTime`/`currentSystem`/`getEnv`, root `readDir`/`listFilesRecursive`, repeated intra-file `readFile`/`readDir`/`fromJSON`/`fromTOML`/`importJSON`/`importTOML`), and **derivation builds** (trivial `runCommand`, `mkDerivation` missing `dontConfigure`/`dontBuild`, single-core `make` in `buildPhase`, monolithic `dockerTools.buildImage`, `leaveDotGit`/`fetchSubmodules`, repeated `wrapProgram`/`makeWrapper` `--prefix`/`--suffix`).
   - Applies **semantics-preserving multi-pass converged auto-fixes** (`-fix`, `-fix-dry-run`, `-diff`) for 183 rules.
   - CI-ready outputs: `text`, `llm` (Markdown), `json`, `sarif` (SARIF 2.1.0), and `github` (GitHub Actions annotations).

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
# Lint a repository (exits 1 on warning/error by default)
nixperf lint .

# Preview deterministic fixes as a unified diff
nixperf lint -fix-dry-run -diff .

# Apply safe deterministic fixes in place
nixperf lint -fix .

# Output SARIF 2.1.0 for GitHub Code Scanning or GitHub Actions annotations
nixperf lint -format sarif . > nixperf.sarif
nixperf lint -format github .

# LLM-friendly Markdown report
nixperf lint -format llm .
```

### 2. Profile a Nix Evaluation (LLM-Digestible Trace)

```bash
# Profile a flake output (disables eval-cache by default for honest measurement)
nixperf profile -json-out before.json .#packages.x86_64-linux.default

# Profile a file or inline expression with 3 runs (median) and exact call trace
nixperf profile -runs 3 -trace-calls -file testdata/pathological.nix

# Pass arbitrary extra flags to `nix eval` after `--`
nixperf profile .#nixosConfigurations.myhost.config.system.build.toplevel -- --raw
```

### 3. Combined Static + Dynamic Optimization Dossier

```bash
nixperf optimize -save-baseline before.json -file testdata/pathological.nix
```

### 4. Verify Optimization Gains

```bash
nixperf profile -file testdata/pathological.nix -json-out after.json >/dev/null
nixperf compare before.json after.json

# With CI regression gates
nixperf compare -max-time-regression 10 -max-rss-regression 10 before.json after.json
```

### 5. Inspect Rules

```bash
nixperf rules
nixperf rules PERF001
nixperf rules -format llm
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

## GitHub Actions CI Example

```yaml
name: Nix Performance Lint
on: [pull_request, push]
jobs:
  nixperf-lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: DeterminateSystems/nix-installer-action@main
      - run: nix run github:ryantm/nixperf -- lint -format github -fail-on warning .
```

See [docs/llm-workflow.md](docs/llm-workflow.md) (or https://ryantm.github.io/nixperf/llm-workflow/) for the recommended autonomous LLM optimization loop.

## License

[CC0 1.0 Universal](LICENSE)
