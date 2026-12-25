# PERF211: `static-literal-list-slice` {#perf211}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.take N [ ... ]`, `lib.drop N [ ... ]`, or `lib.init [ ... ]` on a literal list allocates the full source list and runs pure-Nix `genList` + `elemAt` slicing on every evaluation to construct a statically known sublist.

```nix
# Unnecessary pure-Nix list slicing on a literal list
firstTwo = lib.take 2 [ a b c d ];
withoutLast = lib.init [ a b c ];
```

## Fix

Write the sliced literal list directly:

```nix
firstTwo = [ a b ];
withoutLast = [ a b ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-72.7%` to `-99.1%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-50.0%` to `-84.0%`
