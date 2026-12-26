# PERF060 — `filter pred (lib.unique xs)` runs O(n^2) deduplication before shrinking the list {#perf060}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF060` (`filter-of-unique`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF060]` |

## Why it hurts

`lib.unique` runs in **O(n^2)** time and O(n^2) list-concat allocations via `foldl'` + `elem` + `++`, whereas `builtins.filter` is a single linear **O(n)** C++ pass. Running `unique` before `filter` pays quadratic deduplication work over elements that `filter` immediately throws away.

- **C++ Nix:** If `filter` rejects a fraction `f` of elements, running `builtins.filter pred xs` first shrinks `lib.unique`'s input to `k = (1 - f) * n`, cutting quadratic comparisons and `++` array copies by `(1 - f)^2` (discarding 50% of items cuts `unique` cost by 4x; discarding 80% cuts it by 25x).
- **`iets`:** Dramatically reduces the number of dead quadratic `acc ++ [ e ]` arrays left permanently allocated in `iets`'s bump-allocated worker arenas (`RT031`).

Measured at `n = 500`: **26.4% fewer GC allocations** even at moderate selectivity, scaling quadratically as predicate selectivity increases. Occurs in `nixpkgs` with 100% precision.

## Before (slow)

```nix
builtins.filter (x: x != "") (lib.unique profiles)
```

## After (fast)

```nix
lib.unique (builtins.filter (x: x != "") profiles)
```

## When to ignore / Edge cases

- **Semantic equivalence:** Because Nix predicates are pure, `filter p (unique xs)` and `unique (filter p xs)` return the exact same elements in the exact same first-occurrence order.
- **Expensive predicate on heavily duplicated input:** In the rare case where `xs` has 10,000 duplicates of 5 unique strings AND `pred` performs expensive work (such as regex matching or `readFile`), deduplicating *before* `pred` evaluates `pred` 5 times instead of 10,000 times. In that case, keep deduplication first (preferring O(n log n) `builtins.attrNames (builtins.groupBy (x: x) xs)` for strings) and suppress with `# nixperf: ignore[PERF060]`.

## See also

[PERF054](#perf054), [PERF055](#perf055), [PERF069](#perf069), [PERF071](#perf071), [RT031](#rt031)
