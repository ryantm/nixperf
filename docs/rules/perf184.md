# PERF184: `filter-attrs-empty-check` {#perf184}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Testing whether any entry in an attrset satisfies a predicate via `lib.filterAttrs (k: _: pred) s == { }` (or `!= { }`, or value-only `lib.filterAttrs (_: v: pred) s == { }`) evaluates the predicate across every entry and allocates an intermediate filtered attrset via `listToAttrs` just to check whether it is empty.

```nix
# Slow: evaluates every entry and allocates a throwaway attrset
if lib.filterAttrs (k: _: k == "target") attrs == { } then ... else ...
```

## Fix

Use short-circuiting `builtins.any` over `builtins.attrNames` (for key-only predicates) or `builtins.attrValues` (for value-only predicates):

```nix
# Fast: short-circuits on the first match with zero attrset allocation
if !(builtins.any (k: k == "target") (builtins.attrNames attrs)) then ... else ...
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-60.7%` to `-96.8%` (even in the worst case with zero matches!)
- **Thunks**: `-99.7%` to `-99.9%`
- **Envs / Function Calls**: `-66.8%` to `-100.0%`
