# PERF199: `identity-concat-map` {#perf199}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.concatMap (x: x) xs` (or `builtins.concatMap lib.id xs`) invokes a Nix closure and allocates an `Env` frame on every element when native C++ `builtins.concatLists xs` flattens the list directly with zero closures.

```nix
# Slow: runs N identity closures before concatenating
builtins.concatMap (x: x) listOfLists
builtins.concatMap lib.id listOfLists
```

## Fix

Call `builtins.concatLists` directly:

```nix
# Fast: zero closures, native C++ primop
builtins.concatLists listOfLists
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-50.0%` to `-66.9%`
- **Envs / Function Calls**: `-100.0%`
