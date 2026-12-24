# PERF007: `head (filter pred xs)` evaluates entire list instead of short-circuiting {#perf007}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF007` |
| **Slug** | `head-of-filter` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF007]` |

## Overview

Calling `builtins.head (builtins.filter pred xs)` evaluates the predicate on every element and allocates all matching elements just to take the first.

## Why this is slow

Because `builtins.filter` is strict in the list spine, `head (filter pred xs)` cannot stop after the first match — it evaluates `pred` on all `n` items and builds the full match list.

**Evaluation impact:** Evaluates expensive predicates across all elements and allocates all matches unnecessarily.

## Bad

```nix
builtins.head (builtins.filter (x: expensiveCheck x) items)
```

## Good

```nix
lib.findFirst (x: expensiveCheck x) (throw "not found") items
```

## How to fix

When `pred` is expensive or matches many elements, use `lib.findFirst pred default xs` (which skips calling `pred` once a match is found) or an indexed recursive helper that returns immediately on match.

## Caveats

In Nixpkgs, `lib.lists.findFirst` is implemented with `builtins.foldl'`, which still steps through the remaining list elements (checking `!acc.found`) in pure Nix. For very cheap predicates (like `!set.${k}`) on lists with few matches, C++ `builtins.filter` can allocate slightly less memory than `lib.findFirst`. Benchmark with `nixperf compare` before changing hot cheap-predicate calls.

## Related

[PERF006](#perf006)
