# PERF001: Quadratic list concatenation inside fold {#perf001}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF001` |
| **Slug** | `quadratic-list-concat` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF001]` |

## Overview

Accumulating a list with `++` inside `foldl'`, `foldl`, or `foldr` (including inside `if`/`let` branches) copies the entire prefix array on every step.

## Why this is slow

Nix lists are contiguous C++ arrays of `Value*` pointers, not linked cons-cells. Evaluating `acc ++ [ elem ]` allocates a brand-new array of size `len(acc) + 1` and copies every existing pointer into it. Doing this inside a fold over `n` elements copies `1 + 2 + ... + n = O(n^2)` pointers and drives massive Boehm GC churn (`list.concats` and `list.bytes`).

**Evaluation impact:** O(n^2) evaluation CPU time and O(n^2) GC allocations; frequently surfaces as runtime anomaly [RT002](#rt002).

## Bad

```nix
builtins.foldl' (acc: x: acc ++ [ (f x) ]) [ ] xs
```

## Good

```nix
builtins.map (x: f x) xs
```

## How to fix

Replace simple append folds with `builtins.map` or `builtins.concatMap`. For conditional appends (`if cond then acc ++ [ x ] else acc`), use `builtins.filter` + `builtins.map`, or `builtins.concatMap (x: if cond then [ (f x) ] else [ ]) xs`. For stateful folds that must produce a list, emit chunks and call `builtins.concatLists` once at the end.

## Caveats

For very small fixed lists (< 10 elements), the difference is minor, but keeping folds linear prevents surprise slowdowns when inputs grow.

## Related

[RT002](#rt002), [PERF008](#perf008), [PERF025](#perf025)
