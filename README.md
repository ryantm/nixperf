# nixperf

**`nixperf`** is a fast, zero-dependency Go CLI designed for **LLMs and Nix engineers** to measure, diagnose, lint, and optimize Nix expressions for **evaluation time, CPU, and memory usage**.

- **Documentation & Rule Reference**: https://ryantm.github.io/nixperf/ (built with [mmdoc](https://github.com/ryantm/mmdoc) — also available as agent-friendly [`llms.txt`](https://ryantm.github.io/nixperf/llms.txt) and [`llms-full.txt`](https://ryantm.github.io/nixperf/llms-full.txt))
- **Rule Explanations**: https://ryantm.github.io/nixperf/rules/ (`PERF001`–`PERF077`)
- **Runtime Anomalies**: https://ryantm.github.io/nixperf/anomalies/ (`RT001`–`RT010`)

## Key Capabilities

1. **LLM-Digestible Evaluation Traces (`nixperf profile`)**
   - Combines OS-level `getrusage` (**wall time, user/sys CPU, peak RSS**), Nix evaluator stats (`NIX_SHOW_STATS`, `NIX_COUNT_CALLS`: **GC time/fraction, GC total allocated bytes, values/sets/lists/envs/symbols breakdown, thunks, `//` copy counts, `++` concats, primop & function counts**), **folded flamegraph call stacks**, optional **nanosecond `--trace-function-calls`**, and **Import From Derivation (IFD)** detection.
   - Normalizes `/nix/store/<hash>-<name>/...` store paths, collapses recursive stack cycles (`[x200]`), attributes nixpkgs/library time back to **user-code boundary callers**, embeds inline source snippets, and automatically flags runtime anomalies (`RT001`–`RT010`).
   - Supports multi-run median benchmarking (`-runs N -warmup W`) and automatic exact-call resampling (`freq=0`) for fast sub-350ms evaluations without biasing wall/RSS numbers.

2. **Combined Static + Dynamic Optimization Dossier (`nixperf optimize`)**
   - Profiles your Nix evaluation, automatically discovers user-code `.nix` files in the hot call paths, lints them, and **cross-references static pathological patterns directly with measured runtime hotspots**.

3. **Before/After Verification & CI Regression Gating (`nixperf compare`)**
   - Diffs two profile JSON snapshots across wall time, CPU, GC, peak RSS, GC allocations, thunks, `//` copies, `++` concats, resolved/new anomalies, and flamegraph hotspot shifts.
   - Optional CI gates (`-max-time-regression`, `-max-rss-regression`, `-max-alloc-regression`).

4. **Ultra-Fast Static Linter & Deterministic Auto-Fixer (`nixperf lint`)**
   - Hand-written zero-dependency Nix lexer/parser + single-pass parallel AST analyzer scanning **>140 MiB/s** (2,800+ `nixpkgs` files in ~130ms).
   - Detects **77 pathological Nix patterns (`PERF001`–`PERF077`)** covering $O(n^2)$ folds (`++`, `concatLists`, `//`, `mergeAttrs`, `+`, `recursiveUpdate` in `foldl'`/`foldl`/`foldr`/`foldlAttrs`), $O(n^3)$ `unique`-in-fold, per-key `removeAttrs` folds, `elem`-in-loop, `length (filter ...)`, `head (filter ...)`, `concatLists (map ...)`, `elem k (attrNames s)`, `listToAttrs (map ... (attrNames s))`, empty attrset via `attrNames`/`attrValues`, `genList` + `elemAt`, lazy `foldr`/`foldl`/`fold`, repeated `import nixpkgs`, system-only flake `import nixpkgs { inherit system; }`, chained/repeated `pkgs.extend`, unfiltered `./.` store copies (including `builtins.path`), IFD, unpinned `builtins.fetchTarball`, nested/loop `with`, unnecessary `rec`, root `readDir` / `listFilesRecursive`, repeated static `readFile`, loop-invariant I/O, `mkDerivation rec`, `lib.flatten`, chained `replaceStrings`, recursive `tail`/`drop`/`init`, `length xs == 0`, boolean `foldl'`/`foldr` (`||`/`&&`), `map (k: s.${k}) (attrNames s)`, unused-key `mapAttrsToList` / `foldlAttrs` / `concatMapAttrsStringSep`, unused-index `imap0`/`imap1`, key-only `filterAttrs` (`removeAttrs`/`intersectAttrs`), all `attrValues`/`attrNames` + `mapAttrsToList` over `filterAttrs`, nested `filterAttrs`, key-preserving `mapAttrs'`, `genAttrs (attrNames s)`, `any (==)` / `all (!=)` over `elem`/`hasAttr`, `any (k: elem k ...) (attrNames s)`, `elem`/`any`/`all` over `map`, singleton/empty `elem`, `findFirst ... null xs != null`, `filter (x: x != null) (map (if ... else null) xs)`, no-op/redundant collection transforms (`map (x: x)`, `mapAttrs (_: v: v)`, `concatLists [ xs ]`, `length (map/sort/reverseList ...)`, `attrVals (attrNames s) s`), long chained `++`, `subtractLists`/`intersectLists` over `attrNames` and empty checks, `map` over `range`, `head (reverseList/tail/drop ...)` & `last (reverseList ...)`, `reverseList (sort ...)`, `concatStrings (intersperse ...)`, nested `filter`, `filter (unique ...)`, `length (unique xs) == length xs`, `lib.remove`, `lib.overrideExisting`, tiny literal `mergeAttrsList`, static `attrByPath`/`hasAttrByPath`/`getAttrFromPath`/`setAttrByPath`, singleton/optional `concatMap`, loop-body `optional`/`optionals`/`optionalAttrs`/`optionalString`, redundant/fusable `lib.pipe`, strict `types.attrsOf`, identity `concatMapStringsSep`, `lib.count` zero checks, redundant `lib.unique`, `lib.nameValuePair` in `listToAttrs (map ...)` / `mapAttrs'`, and `map (x: x.k) (filter (x: x ? k) xs)`.
   - Applies **semantics-preserving deterministic auto-fixes** (`-fix`, `-fix-dry-run`, `-diff`) for 56 rules.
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
