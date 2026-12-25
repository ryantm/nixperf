# PERF196: `lib-trivial-inline-helpers` {#perf196}

- **Severity**: `warning`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling curried pure-Nix trivial wrappers (`lib.boolToYesNo b`, `lib.mapNullable f x`, or `lib.concat a b`) allocates extra `Env` frames, closures, and thunks where native Nix operators (`if ... then "yes" else "no"`, `if x == null then null else f x`, and `a ++ b`) execute directly in C++.

```nix
# Curried pure-Nix wrapper calls
opt = lib.boolToYesNo cfg.enable;
val = lib.mapNullable (x: x + 1) maybePort;
all = lib.concat listA listB;
```

## Fix

Inline with native Nix syntax:

```nix
opt = if cfg.enable then "yes" else "no";
val = if maybePort == null then null else (x: x + 1) maybePort;
all = listA ++ listB;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-60.6%` to `-99.1%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: `-50.0%` to `-76.2%`
- **Lookups**: `-98.1%` to `-100.0%`
