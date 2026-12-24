# PERF052: `lib.reverseList (builtins.sort ...)` allocates an extra reversed copy instead of inverting the comparator {#perf052}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF052` |
| **Slug** | `reverse-list-of-sort` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF052]` |

## Overview

Sorting a list in ascending order and immediately reversing it with `lib.reverseList` performs a second O(n) pass and allocates a full copy of the list.

## Why this is slow

`lib.reverseList` is implemented in pure Nix as `builtins.genList (i: builtins.elemAt xs (l - i - 1)) l`, allocating a brand-new N-element list of `elemAt` thunks after `builtins.sort` already allocated the sorted list. Sorting directly in descending order by inverting the comparator performs only a single C++ `builtins.sort` allocation.

**Evaluation impact:** Measured across n=5..2000: **43%–95% less GC allocation** and **96%–99.9% fewer thunks**.

## Bad

```nix
lib.reverseList (builtins.sort (a: b: a < b) versions)
lib.reverseList (builtins.sort builtins.lessThan scores)
```

## Good

```nix
builtins.sort (a: b: a > b) versions
builtins.sort (a: b: a > b) scores
```

## How to fix

Invert the `builtins.sort` comparator directly. Safe deterministic rewrite via `nixperf lint -fix` for direct primitive comparators (`builtins.lessThan`, `a: b: a < b`, `a: b: a > b`).

## Caveats

For custom comparators projecting a key from attrsets (e.g., `a: b: a.prio < b.prio`), reversing a stable ascending sort flips the relative order of equal-key elements, whereas inverting `<` to `>` preserves their original order. `nixperf` only auto-fixes direct value comparisons where equal elements are indistinguishable.

## Related

[PERF041](#perf041)
