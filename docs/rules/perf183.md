# PERF183: `filter-attrs-key-only-of-map-attrs` {#perf183}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Wrapping `builtins.mapAttrs` inside a key-only `lib.filterAttrs (k: _: pred) (builtins.mapAttrs f s)` maps every attribute in `s` first—allocating an intermediate attrset and a closure thunk for every entry—and then immediately discards every entry whose key fails `pred`. Because `mapAttrs` preserves all attribute names and the predicate never inspects values, filtering first is semantically identical and avoids allocating mapped thunks for discarded keys.

```nix
# Slow: allocates mapped attrset entries for keys that will be discarded
lib.filterAttrs (k: _: k != "default") (builtins.mapAttrs (k: v: mkPkg k v) inputs)
```

## Fix

Push the key-only `filterAttrs` inside `builtins.mapAttrs`:

```nix
# Fast: filters keys first so mapAttrs only runs on surviving entries
builtins.mapAttrs (k: v: mkPkg k v) (lib.filterAttrs (k: _: k != "default") inputs)
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-3.9%` to `-11.9%` (scales higher as the filtered-out ratio grows, with 0% regression even at low filter ratios)
