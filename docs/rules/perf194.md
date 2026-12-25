# PERF194: `static-drv-name-version-parse` {#perf194}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.getName` or `lib.getVersion` on a constant string literal invokes pure-Nix wrapper functions and `builtins.parseDrvName` at evaluation time to extract a constant substring.

```nix
# Unnecessary eval-time parseDrvName on constant string
ver = lib.getVersion "foo-1.2.3";
```

## Fix

Replace with the constant name or version string literal directly:

```nix
ver = "1.2.3";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-88.6%` to `-97.7%`
- **Thunks**: `-99.8%`
- **Envs / Function Calls**: `-66.7%` to `-69.3%`
- **Lookups**: `-99.0%` to `-100.0%`
