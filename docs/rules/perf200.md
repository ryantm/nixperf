# PERF200: `empty-collection-combinator` {#perf200}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Passing a literal empty list `[ ]` or empty attrset `{ }` to traversal combinators (`lib.genAttrs`, `lib.filterAttrs`, `lib.mapAttrsToList`, `lib.mapAttrs'`, `lib.concatMapAttrs`, `lib.concatMapStrings`, `lib.concatMapStringsSep`, `builtins.foldl'`, `lib.foldr`, `builtins.concatMap`, `builtins.filter`, `builtins.any`, `builtins.all`) allocates closures, thunks, and pure-Nix scaffolding for a compile-time constant result.

```nix
# Unnecessary pure-Nix combinator calls on empty literals
emptySet = lib.filterAttrs (k: v: v != null) { };
emptyList = lib.mapAttrsToList (k: v: k) { };
```

## Fix

Replace with the constant result directly:

```nix
emptySet = { };
emptyList = [ ];
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-80.9%` to `-96.7%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: `-66.7%` to `-100.0%`
