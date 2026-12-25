# PERF190: `constant-predicate-list-quantifier` {#perf190}

- **Severity**: `info`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Passing a constant `true` or `false` predicate to `builtins.all`, `builtins.any`, or `lib.count` executes a closure across list elements to compute a trivial result (`true`, `false`, `xs == [ ]`, `xs != [ ]`, `builtins.length xs`, or `0`). Similarly, `lib.sublist start 0 xs` invokes pure-Nix `genList` scaffolding only to always return `[ ]`.

```nix
# Unnecessary traversal and closure allocation
n = lib.count (_: true) items;
ok = builtins.all (_: true) checks;
empty = lib.sublist 2 0 items;
```

## Fix

Replace with the equivalent constant, empty-list check, or `builtins.length`:

```nix
n = builtins.length items;
ok = true;
empty = [ ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-98.4%` to `-100.0%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: `-76.2%` to `-100.0%`
