# PERF197: `static-hex-and-end-slice-trivial` {#perf197}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.toHexString N` or `lib.fromHexString "hex"` on constant literals runs pure-Nix base-16 digit conversion at evaluation time. Similarly, `lib.takeEnd 0 xs` and `lib.dropEnd 0 xs` invoke pure-Nix list slicing only to return `[ ]` or `xs`.

```nix
# Unnecessary eval-time pure-Nix conversion and slicing
hex = lib.toHexString 255;
num = lib.fromHexString "0xff";
same = lib.dropEnd 0 items;
```

## Fix

Fold constant hex conversions and eliminate zero-count `takeEnd`/`dropEnd`:

```nix
hex = "FF";
num = 255;
same = items;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-94.7%` to `-100.0%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-90.0%` to `-100.0%`
