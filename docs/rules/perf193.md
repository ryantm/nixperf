# PERF193: `static-versions-pad-and-fixed-width` {#perf193}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.versions.pad n "ver"` or `lib.fixedWidthNumber width n` on constant literal arguments executes pure-Nix version splitting, list padding, and string concatenation on every evaluation.

```nix
# Unnecessary eval-time pure-Nix padding
ver = lib.versions.pad 3 "1.2";
num = lib.fixedWidthNumber 4 7;
```

## Fix

Replace with the constant padded string literal directly:

```nix
ver = "1.2.0";
num = "0007";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-96.4%` to `-99.7%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-91.7%` to `-94.8%`
