# PERF060: `filter pred (lib.unique xs)` runs O(n^2) deduplication before shrinking the list {#perf060}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF060` |
| **Slug** | `filter-of-unique` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF060]` |

## Overview

Applying O(n^2) `lib.unique` before O(n) `builtins.filter` forces quadratic deduplication over elements that `filter` immediately discards.

## Why this is slow

`lib.unique` runs in O(n^2) via `foldl'` + `elem` + `++`. If `filter` discards a fraction `f` of the list, filtering first reduces `unique`'s work by `(1 - f)^2` (for example, discarding 50% of items cuts deduplication cost by 4x; discarding 80% cuts it by 25x) while producing the exact same result in the exact same order.

**Evaluation impact:** Measured at n=500: **26.4% less GC allocation** with zero regressions at any input size, scaling quadratically with predicate selectivity.

## Bad

```nix
builtins.filter (x: x != "") (lib.unique profiles)
```

## Good

```nix
lib.unique (builtins.filter (x: x != "") profiles)
```

## How to fix

Swap the order so `builtins.filter` runs inside `lib.unique`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF054](#perf054), [PERF055](#perf055)
