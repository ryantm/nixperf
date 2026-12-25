# PERF212: `trivial-natural-sort-and-sort-on` {#perf212}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.naturalSort` or `lib.sortOn f` on `[ ]` or `[ x ]` runs pure-Nix regex splitting (`builtins.split`), Schwartzian pair decoration, and sorting machinery on a list that is already trivially sorted.

```nix
# Unnecessary pure-Nix sorting on 0–1 element list
sorted = lib.naturalSort [ item ];
```

## Fix

Use the literal list directly:

```nix
sorted = [ item ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-91.6%` to `-99.1%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-75.0%` to `-84.0%`
