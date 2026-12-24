# PERF004: Quadratic `lib.recursiveUpdate` inside fold {#perf004}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF004` |
| **Slug** | `quadratic-recursive-update` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF004]` |

## Overview

Folding `lib.recursiveUpdate` over a list recursively clones nested attribute sets on every iteration.

## Why this is slow

`lib.recursiveUpdate` walks both input attrsets and allocates fresh merged attrsets at every overlapping path. Folding it left-to-right across `n` nested sets re-clones the entire accumulated tree `n` times, producing O(n^2 * depth) attrset and thunk allocations.

**Evaluation impact:** O(n^2 * depth) attrsets, thunks, and GC pressure; often triggers [RT001](#rt001) and [RT009](#rt009).

## Bad

```nix
builtins.foldl' lib.recursiveUpdate { } listOfConfigs
```

## Good

```nix
# Inside NixOS / Home Manager modules:
lib.mkMerge listOfConfigs

# For general nested attrsets, use a recursive zipAttrsWith or balanced binary tree merge
```

## How to fix

In NixOS or Home Manager modules, always prefer `lib.mkMerge` (which merges in one pass per option path). Outside the module system, merge via recursive `lib.zipAttrsWith` or a balanced binary tree reduction (O(n log n) merges instead of O(n^2)).

## Caveats

`recursiveUpdate` is not associative when a non-attrset value sits between two attrsets at the same path (`{ a.x = 1; }`, `{ a = 2; }`, `{ a.y = 3; }`). Verify that all merged paths have consistent nesting structure before switching to a balanced tree merge.

## Related

[PERF002](#perf002), [RT001](#rt001), [RT009](#rt009)
