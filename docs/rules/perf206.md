# PERF206: `empty-builtin-partition-sort-groupby` {#perf206}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.partition p [ ]`, `builtins.groupBy f [ ]`, or `builtins.sort cmp [ ]` / `[ x ]` invokes a builtin primop and allocates thunks for a known constant result.

```nix
# Trivial builtin calls on empty or singleton literals
p = builtins.partition (x: x > 0) [ ];
g = builtins.groupBy (x: x) [ ];
s = builtins.sort builtins.lessThan [ x ];
```

## Fix

Replace with the direct literal result:

```nix
p = { right = [ ]; wrong = [ ]; };
g = { };
s = [ x ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-34.9%` to `-89.1%` (at `n=500`/`2000`, `0.0%` at `n=50`)
- **Thunks / Lookups**: `-98.0%` to `-100.0%`
