# PERF055 — O(n^2) `lib.unique` called inside a fold accumulator causes O(n^3) blowup {#perf055}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF055` (`cubic-unique-in-fold`) |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF055]` |

## Why it hurts

`lib.unique` runs in O(k^2) time and O(k^2) list-concat allocations on a list of length `k`. Calling `lib.unique` on the growing accumulator inside `foldl'`, `foldl`, `foldr`, or `foldlAttrs` executes that O(k^2) pass at every step `k = 1, 2, ..., n`, escalating total evaluation complexity to **O(n^3)**.

- **C++ Nix:** Every fold step copies `acc ++ x`, then `lib.unique` re-scans and re-copies the entire prefix quadratically via `elem` and `++`, flooding `list.concats`, `list.bytes`, and Boehm GC mark-sweep pauses. Concatenating once in O(n) with `builtins.concatLists` / `builtins.concatMap` and deduplicating once outside the fold drops complexity by an entire order of magnitude.
- **`iets`:** Because bump-allocated worker arenas never reclaim dead intermediate lists mid-evaluation, O(n^3) dead list allocations permanently exhaust gigabytes of RSS even for moderate `n`.

Measured across `n = 5..200`: **94.0% fewer GC allocations at `n = 50`** (16.6x) and **97.9% fewer GC allocations at `n = 200`** (48.5x — 13.7 MiB → 0.28 MiB).

## Before (slow)

```nix
builtins.foldl' (acc: x: lib.unique (acc ++ x)) [ ] packageGroups
```

## After (fast)

```nix
lib.unique (builtins.concatLists packageGroups)
```

## When to ignore / Edge cases

- **String-only lists:** If the elements are strings and `n` is large (hundreds+), you can drop even the outer O(n^2) `lib.unique` to O(n log n) via `builtins.attrNames (builtins.groupBy (x: x) (builtins.concatLists groups))` (note that `attrNames` returns strings in sorted order rather than first-seen order).
- **Order preservation:** `lib.unique (builtins.concatLists lists)` preserves the exact first-occurrence order of `foldl' (acc: x: lib.unique (acc ++ x)) [ ] lists`.
- **High-duplication degenerate case:** Only if a fold merges thousands of copies of the exact same 3-element list so `|acc|` stays tiny while raw `concatLists` would grow huge could per-step deduplication hold a smaller list — even then, deduplicating per-chunk or using an attrset set representation is dramatically faster. Suppress rare cases with `# nixperf: ignore[PERF055]`.

## See also

[PERF001](#perf001), [PERF054](#perf054), [PERF060](#perf060), [PERF071](#perf071), [RT002](#rt002), [RT031](#rt031)
