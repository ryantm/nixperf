# PERF192: `fileset-unions-trivial` {#perf192}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.fileset.unions [ ]` or `lib.fileset.unions [ a b ]` allocates a temporary list and runs `foldl'` fileset wrapper machinery when `lib.fileset.empty` or binary `lib.fileset.union a b` produces the exact same fileset directly.

```nix
# Extra list and foldl' wrapper overhead
src = lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.unions [ ./src ./Cargo.toml ];
};
```

## Fix

Use `lib.fileset.empty` for `[ ]` and `lib.fileset.union a b` for 2-element unions:

```nix
src = lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.union ./src ./Cargo.toml;
};
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-22.5%` to `-34.9%`
- **Thunks**: `-11.7%` to `-17.0%`
- **Envs / Function Calls**: `-26.2%` to `-29.5%`
