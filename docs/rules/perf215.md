# PERF215: `static-length-and-tail-literal-list` {#perf215}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.length [ a b c ]` or `builtins.tail [ a b c ]` on a literal list allocates the list (and a sliced copy for `tail`) and invokes a primop at evaluation time for a statically known result.

```nix
# Unnecessary list allocation and primop call
n = builtins.length [ a b c ];
rest = builtins.tail [ a b c ];
```

## Fix

Replace with the constant length or sliced list literal directly:

```nix
n = 3;
rest = [ b c ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-44.6%` to `-94.6%`
- **Thunks / Lookups**: `-98.0%` to `-100.0%`
