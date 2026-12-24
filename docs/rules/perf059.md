# PERF059: `head (tail xs)` / `head (drop n xs)` / `last (reverseList xs)` copies the list just to index one element {#perf059}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF059` |
| **Slug** | `head-of-tail-or-drop` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF059]` |

## Overview

Reading an element at a known index by first slicing or reversing the list (`builtins.head (builtins.tail xs)`, `builtins.head (lib.drop n xs)`, `builtins.elemAt (lib.drop n xs) m`, or `lib.last (lib.reverseList xs)`) copies an O(n) contiguous pointer array just to read a single element.

## Why this is slow

Nix lists are contiguous arrays, not linked cons-cells. `builtins.tail xs` allocates and copies an N-1 element array, `lib.drop n xs` allocates a sliced array via `genList` + `elemAt`, and `lib.reverseList xs` allocates an N-element reversed array. Direct indexing via `builtins.elemAt` or `builtins.head` is O(1) with zero list allocation.

**Evaluation impact:** Measured across n=5..2000:
- `head (tail xs)` → `builtins.elemAt xs 1`: **40%–50% less GC allocation** and **33% fewer thunks**.
- `head (drop n xs)` → `builtins.elemAt xs n`: **50%–97% less GC allocation** and **95% fewer thunks**.

## Bad

```nix
builtins.head (builtins.tail parts)
builtins.head (lib.drop 2 items)
lib.last (lib.reverseList items)
```

## Good

```nix
builtins.elemAt parts 1
builtins.elemAt items 2
builtins.head items
```

## How to fix

Replace with `builtins.elemAt xs 1`, `builtins.elemAt xs n`, `builtins.elemAt xs (n + m)`, or `builtins.head xs`. Safe deterministic rewrite via `nixperf lint -fix` (for `drop n`, auto-fix applies when `n` is a non-negative integer literal).

## Related

[PERF025](#perf025), [PERF041](#perf041)
