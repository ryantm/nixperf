# PERF008: `concatLists (map f xs)` can be fused into `builtins.concatMap` {#perf008}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF008` |
| **Slug** | `concat-lists-of-map` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF008]` |

## Overview

`builtins.concatLists (builtins.map f xs)` allocates an intermediate list of lists before flattening.

## Why this is slow

`map` allocates an intermediate array of `n` list thunks, and `concatLists` then forces and copies them into a second flat array. `builtins.concatMap` performs both steps in one native C++ primop.

**Evaluation impact:** Extra intermediate list allocations and thunk overhead.

## Bad

```nix
builtins.concatLists (builtins.map f xs)
```

## Good

```nix
builtins.concatMap f xs
```

## How to fix

Replace with `builtins.concatMap f xs`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

None — `builtins.concatMap f xs` is semantically equivalent to `builtins.concatLists (builtins.map f xs)`.

## Related

[PERF001](#perf001), [PERF023](#perf023)
