# PERF140: `(lib.partition p xs).right` / `.wrong` builds two lists and discards half instead of `builtins.filter` {#perf140}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF140` |
| **Slug** | `partition-single-side-over-filter` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF140]` |

## Overview

Immediately projecting `.right` or `.wrong` from `lib.partition p xs` constructs both matching and non-matching lists plus the `{ right; wrong; }` wrapper attrset, only to discard one of the two lists.

## Why this is slow

C++ `builtins.filter` constructs only the single requested list without allocating the discarded half or wrapper attrset — cutting **21%–82% of GC allocations** for `.right` and **40%–95% of GC allocations** for `.wrong`.

## Bad

```nix
(lib.partition (x: x > 0) items).right
(lib.partition (x: x > 0) items).wrong
```

## Good

```nix
builtins.filter (x: x > 0) items
builtins.filter (x: !(x > 0)) items
```

## How to fix

Run `nixperf lint -fix` or replace `(lib.partition p xs).right` with `builtins.filter p xs` (and `.wrong` with negated `builtins.filter`).

## Related

[PERF033](#perf033), [PERF076](#perf076), [PERF136](#perf136)
