# PERF216: `static-attr-values-literal` {#perf216}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.attrValues` on a plain non-recursive attrset literal with static keys allocates an attrset and sorts its bindings just to produce a known list of values in lexicographical key order.

```nix
# Unnecessary throwaway attrset allocation
vals = builtins.attrValues { b = 2; a = x; };
```

## Fix

Write the key-sorted list literal directly:

```nix
vals = [ x 2 ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-77.5%` to `-94.5%`
- **Thunks / Lookups**: `-98.0%` to `-100.0%`
