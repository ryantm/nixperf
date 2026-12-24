# PERF038: Long chained list concatenation (`++`) copies intermediate arrays repeatedly {#perf038}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF038` |
| **Slug** | `chained-list-concat` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF038]` |

## Overview

Chaining 6 or more `++` operators (`a ++ b ++ c ++ d ++ e ++ f ++ g`) allocates and copies intermediate list arrays in O(k^2 * m) instead of computing total length once.

## Why this is slow

In Nix, `++` is right-associative (`a ++ (b ++ (c ++ ...))`). Each `++` allocates a new contiguous pointer array and copies both operands, so chaining `k` lists copies elements up to `k - 1` times. `builtins.concatLists [ ... ]` sums all lengths in one C++ pass and copies every element exactly once.

**Evaluation impact:** Measured on 10-list chains (n=1..100 elements/list): **45%–80% less GC allocation** and up to **17% less CPU**.

## Bad

```nix
a ++ b ++ c ++ d ++ e ++ f ++ g
```

## Good

```nix
builtins.concatLists [ a b c d e f g ]
```

## How to fix

Replace long `++` chains (6+ operators) with `builtins.concatLists [ ... ]`. Safe deterministic rewrite via `nixperf lint -fix` (automatically parenthesizing function applications and binary expressions inside the list literal).

## Caveats

Only flags chains of 6 or more `++` operators (`>= 7` operands); short 2–5 list concatenations are left alone.

## Related

[PERF001](#perf001), [PERF008](#perf008), [RT002](#rt002)
