# PERF195: `match-attrs-shallow-literal` {#perf195}

- **Severity**: `warning`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.matchAttrs { k1 = v1; k2 = v2; } s` on a shallow literal pattern with constant non-attrset values runs pure-Nix `attrNames`, `all`, and recursive attribute checks on every call instead of native Nix `?` and `==` operators.

```nix
# Slow: allocates pattern attrset + attrNames list + pure-Nix closures per check
builtins.filter (s: lib.matchAttrs { system = "x86_64-linux"; broken = false; } s) items
```

## Fix

Replace shallow literal `lib.matchAttrs` calls with native `?` and `==` checks:

```nix
# Fast: zero pure-Nix recursion and short-circuiting C++ checks
builtins.filter (s: s ? system && s.system == "x86_64-linux" && s ? broken && s.broken == false) items
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-91.7%` to `-99.5%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-80.0%` to `-84.4%`
- **Lookups**: `-66.7%` to `-67.5%`
