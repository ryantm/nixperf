# PERF055: O(n^2) `lib.unique` called inside a fold accumulator causes O(n^3) blowup {#perf055}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF055` |
| **Slug** | `cubic-unique-in-fold` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF055]` |

## Overview

Calling `lib.unique` on the growing accumulator inside `foldl'` / `foldl` / `foldr` / `foldlAttrs` (for example, `foldl' (acc: x: lib.unique (acc ++ x)) [ ] lists`) re-runs an O(n^2) deduplication pass on every iteration, escalating total evaluation cost to **O(n^3)**.

## Why this is slow

`lib.unique` itself performs O(k^2) `elem` scans and `++` list copies on a list of length `k`. Running `lib.unique` inside a fold over `n` items invokes O(k^2) work for `k = 1, 2, ..., n`, resulting in O(n^3) CPU and allocation blowup. Collecting all items first with O(n) `builtins.concatLists` / `builtins.concatMap` and calling `lib.unique` once outside the fold drops complexity by an entire order of magnitude.

**Evaluation impact:** Measured across n=5..200: **94.0% less GC allocation at n=50** (16.6x) and **97.9% less GC allocation at n=200** (48.5x — 13.7 MiB → 0.28 MiB).

## Bad

```nix
builtins.foldl' (acc: x: lib.unique (acc ++ x)) [ ] lists
```

## Good

```nix
lib.unique (builtins.concatLists lists)
```

## How to fix

Hoist `lib.unique` outside the fold and concatenate once using `builtins.concatLists` or `builtins.concatMap`. Safe deterministic rewrite via `nixperf lint -fix` for direct `foldl' (acc: x: lib.unique (acc ++ ...)) [ ] xs` folds.

## Related

[PERF001](#perf001), [PERF054](#perf054)
