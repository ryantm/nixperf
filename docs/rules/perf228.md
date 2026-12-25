# PERF228: Loop-invariant expensive computation inside a traversal callback is recomputed on every element {#perf228}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF228` |
| **Slug** | `loop-invariant-expensive-computation` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF228]` |

## Overview

The Nix evaluator does not perform loop-invariant code motion (LICM). Calling an expensive pure transformation (`filterAttrs`, `mapAttrs`, `mapAttrsToList`, `sort`, `unique`, `flatten`, `splitString`, `split`, `recursiveUpdate`, `mergeAttrsList`, `listToAttrs`, `toJSON`) inside a `map`/`filter`/`mapAttrs`/`foldl'` callback when its arguments do not depend on any loop parameter recomputes the identical result on every iteration.

## Why this is slow

Re-running `lib.splitString`, `lib.filterAttrs`, or `builtins.sort` on the same invariant input across N loop iterations multiplies GC allocations by **12%–71%**, thunks by **49%–92%**, and function calls by **82%–95%**.

## Bad

```nix
builtins.map (x: lib.splitString ":" envPath ++ [ x ]) items
```

## Good

```nix
let
  parts = lib.splitString ":" envPath;
in
builtins.map (x: parts ++ [ x ]) items
```

## How to fix

Hoist the loop-invariant expression into a `let` binding outside the traversal callback so Nix evaluates and memoizes its thunk once.

## Related

[PERF021](#perf021), [PERF088](#perf088), [PERF112](#perf112)
