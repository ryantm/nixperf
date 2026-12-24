# PERF012: `genList (i: ... elemAt xs i ...) (length xs)` instead of `builtins.map` {#perf012}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF012` |
| **Slug** | `gen-list-elem-at` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF012]` |

## Overview

Iterating a list by index with `genList` + `elemAt` creates index thunks and repeated bounds-checked lookups when the index is only used to index `xs`.

## Why this is slow

`builtins.map` walks the underlying C++ pointer array directly, whereas `genList` allocates an integer value for every index `i` and invokes `elemAt` with bounds checks on every element.

**Evaluation impact:** Extra integer values, thunks, and primop dispatches per element.

## Bad

```nix
builtins.genList (i: f (builtins.elemAt xs i)) (builtins.length xs)
```

## Good

```nix
builtins.map (x: f x) xs
```

## How to fix

Replace with `builtins.map (x: f x) xs` when `i` is only used inside `elemAt xs i`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

If `i` is also used directly (e.g. `i * 2` or indexing a second list `elemAt ys i`), keep `genList`.

## Related

[PERF025](#perf025)
