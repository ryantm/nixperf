# PERF025: Recursive `tail` copies the remaining list array on every step {#perf025}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF025` |
| **Slug** | `recursive-tail` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF025]` |

## Overview

Calling `builtins.tail`, `tail`, `lib.drop`, or `lib.init` inside a recursive function copies an O(n) contiguous pointer array on every recursive call.

## Why this is slow

Because Nix lists are contiguous C++ arrays rather than linked lists, `tail xs` allocates a brand-new array of length `n - 1` and copies `n - 1` pointers. Recursing via `go (tail xs)` copies `(n - 1) + (n - 2) + ... + 1 = O(n^2)` pointers — e.g., on a 5,000-element list, `lib.lists.compareLists` allocated 192 MiB before switching to indexed `elemAt` (which reduced it to 1.2 MiB, -99.4%).

**Evaluation impact:** O(n^2) memory allocation and CPU time plus O(n) evaluator stack depth.

## Bad

```nix
let
  sum = xs: if xs == [ ] then 0 else builtins.head xs + sum (builtins.tail xs);
in
sum list
```

## Good

```nix
builtins.foldl' (acc: x: acc + x) 0 list
```

## How to fix

Use `builtins.foldl'`, `builtins.map`, `builtins.genList`, or track an integer index `i` with `builtins.elemAt list i` and `builtins.length list` (checking empty / index 0 first if early exit is common).

## Caveats

If early exit on index 0 is the hot path (as in list comparison during sorting), compare `head a` and `head b` before allocating `length` / indexed loop bindings to avoid small-`n` overhead.

## Related

[PERF001](#perf001), [PERF012](#perf012), [RT002](#rt002)
