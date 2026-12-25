# PERF218: `empty-gen-list-zero` {#perf218}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.genList f 0` with a literal count of `0` invokes the `genList` primop and performs lookups only to always return `[ ]`.

```nix
# Unnecessary primop call for empty list
empty = builtins.genList (i: i) 0;
```

## Fix

Replace with `[ ]` directly:

```nix
empty = [ ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-40.2%` to `-89.1%` (at `n=500`/`2000`, `0.0%` at `n=50`)
- **Lookups**: `-98.0%` to `-100.0%`
