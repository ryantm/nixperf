# PERF191: `static-build-flag-helper` {#perf191}

- **Severity**: `info`
- **Category**: `nixpkgs`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling nixpkgs build-flag formatting helpers (`lib.cmakeBool`, `lib.cmakeFeature`, `lib.mesonBool`, `lib.mesonEnable`, `lib.mesonOption`, `lib.enableFeature`, `lib.enableFeatureAs`, `lib.withFeature`, `lib.withFeatureAs`) with constant literal arguments evaluates pure-Nix assertions, curried function applications, and string formatting on every evaluation when the output is a compile-time constant string.

```nix
# Pure-Nix helper calls on constant literals
cmakeFlags = [
  (lib.cmakeBool "BUILD_TESTING" false)
  (lib.cmakeFeature "CMAKE_BUILD_TYPE" "Release")
];
```

## Fix

Fold constant build-flag helper calls directly to their string literals:

```nix
cmakeFlags = [
  "-DBUILD_TESTING:BOOL=FALSE"
  "-DCMAKE_BUILD_TYPE:STRING=Release"
];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-78.6%` to `-99.2%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: `-66.7%` to `-85.5%`
- **Lookups**: `-98.1%` to `-100.0%`
