# PERF213: `empty-zip-attrs-and-shell-vars` {#perf213}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.zipAttrs [ ]`, `lib.zipAttrsWith f [ ]`, or `lib.toShellVars { }` invokes pure-Nix attrset/string scaffolding only to return `{ }` or `""`.

```nix
# Unnecessary pure-Nix helper calls on empty literals
zipped = lib.zipAttrs [ ];
env = lib.toShellVars { };
```

## Fix

Replace with `{ }` or `""` directly:

```nix
zipped = { };
env = "";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-46.8%` to `-99.1%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: up to `-77.1%`
