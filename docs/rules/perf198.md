# PERF198: `trivial-unique-and-unique-strings` {#perf198}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.unique` or `lib.uniqueStrings` on a 0- or 1-element literal list (`[ ]`, `[ x ]`), or calling `lib.uniqueStrings` on `builtins.attrNames s` (which C++ Nix already guarantees sorted and duplicate-free) or another `lib.uniqueStrings`, runs unnecessary deduplication scaffolding.

```nix
# Redundant deduplication on already-unique lists
keys = lib.uniqueStrings (builtins.attrNames attrs);
single = lib.unique [ pkg ];
```

## Fix

Remove the redundant `unique` / `uniqueStrings` wrapper:

```nix
keys = builtins.attrNames attrs;
single = [ pkg ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-98.2%` to `-99.9%`
- **Thunks**: `-99.8%`
- **Envs / Function Calls**: `-100.0%`
