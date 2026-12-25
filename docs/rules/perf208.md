# PERF208: `static-base-name-and-dir-of` {#perf208}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.baseNameOf` or `builtins.dirOf` on a constant string literal containing `/` invokes a primop and allocates a substring on every evaluation.

```nix
# Unnecessary eval-time path-string slicing on a constant
file = builtins.baseNameOf "/etc/nixos/configuration.nix";
dir = builtins.dirOf "/etc/nixos/configuration.nix";
```

## Fix

Replace with the constant string literal directly:

```nix
file = "configuration.nix";
dir = "/etc/nixos";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-43.0%` to `-90.2%`
- **Lookups**: `-98.0%` to `-100.0%`
