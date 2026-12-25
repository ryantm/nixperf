# PERF217: `static-has-attr-literal-set` {#perf217}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Testing `{ a = 1; b = x; } ? a` or `builtins.hasAttr "a" { a = 1; b = x; }` on a plain non-recursive attrset literal with static keys allocates the attrset just to evaluate to a compile-time constant boolean.

```nix
# Unnecessary throwaway attrset allocation
present = { a = 1; b = x; } ? a;
```

## Fix

Replace with `true` or `false` directly:

```nix
present = true;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-73.4%` to `-90.4%`
