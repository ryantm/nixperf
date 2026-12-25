# PERF181: `map-attrs-to-list-filter-attrs-unused-value` {#perf181}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Chaining `lib.mapAttrsToList (k: _: expr) (lib.filterAttrs (k: _: pred) s)` when neither lambda uses the attribute value builds an intermediate filtered attrset (`filterAttrs`) and then traverses its entries again to construct the output list (`mapAttrsToList`), allocating throwaway attrset slots and value thunks that are never inspected.

```nix
# Slow: allocates intermediate filtered attrset even though values are ignored
lib.mapAttrsToList (k: _: "item-${k}") (lib.filterAttrs (k: _: k != "default") attrs)
```

## Fix

Operate directly on `builtins.attrNames s` using `builtins.filter` and (when `expr` is not just `k`) `builtins.map`:

```nix
# Fast: filters key names directly with zero intermediate attrset allocations
builtins.map (k: "item-${k}") (builtins.filter (k: k != "default") (builtins.attrNames attrs))
```

When the outer lambda simply returns the key (`k: _: k`), `nixperf` emits `builtins.filter (k: pred) (builtins.attrNames s)` directly without a redundant `builtins.map`.

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-53.7%` to `-82.3%`
- **Thunks**: `-99.5%` to `-99.9%`
- **Envs / Function Calls**: `-60.0%` to `-63.0%`
- **Lookups**: `-75.0%`
