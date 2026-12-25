# PERF189: `static-remove-prefix-suffix` {#perf189}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.removePrefix "" s` or `lib.removeSuffix "" s` runs pure-Nix string length and slicing logic for a guaranteed no-op. Likewise, calling `lib.removePrefix`, `lib.removeSuffix`, `lib.hasPrefix`, `lib.hasSuffix`, or `lib.hasInfix` on two constant string literals allocates pure-Nix closures and thunks on every evaluation to compute a compile-time constant.

```nix
# Unnecessary eval-time pure-Nix string work
base = lib.removeSuffix ".nix" "default.nix";
unchanged = lib.removePrefix "" name;
```

## Fix

Simplify empty-affix removal directly to `s` and fold constant string calls into their literal results:

```nix
base = "default";
unchanged = name;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-88.6%` to `-97.9%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-66.7%` to `-80.9%`
