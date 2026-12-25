# PERF203: `generators-to-json-wrapper` {#perf203}

- **Severity**: `info`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

`lib.generators.toJSON { } x` invokes a curried pure-Nix wrapper (`_: builtins.toJSON`) that discards the `{ }` argument and delegates directly to C++ `builtins.toJSON x`.

```nix
# Unnecessary pure-Nix wrapper + attrset lookup
text = lib.generators.toJSON { } settings;
```

## Fix

Call `builtins.toJSON` directly:

```nix
text = builtins.toJSON settings;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-47.5%` to `-87.8%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-50.1%` to `-57.3%`
- **Lookups**: `-74.8%` to `-75.0%`
