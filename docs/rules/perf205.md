# PERF205: `static-version-compare` {#perf205}

- **Severity**: `info`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.versionOlder` or `lib.versionAtLeast` with two constant dot-numeric version literals invokes pure-Nix curried wrappers and `builtins.compareVersions` on every evaluation to produce a compile-time constant boolean.

```nix
# Unnecessary eval-time version comparison on constants
ok = lib.versionAtLeast "2.10.0" "2.2.0";
```

## Fix

Fold directly to `true` or `false`:

```nix
ok = true;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-69.2%` to `-96.6%`
- **Thunks**: `-99.8%`
- **Envs / Function Calls**: `-66.7%` to `-69.1%`
