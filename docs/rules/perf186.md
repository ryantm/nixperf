# PERF186: `filter-attr-names-over-intersect` {#perf186}

- **Severity**: `warning`
- **Category**: `complexity`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Filtering `builtins.attrNames s` to keep keys present in another attrset `o` via `builtins.filter (k: builtins.hasAttr k o) (builtins.attrNames s)`, `o ? ${k}`, or `builtins.elem k (builtins.attrNames o)` invokes a Nix closure per key (and $O(n \cdot m)$ linear `elem` scans in the `attrNames o` variant) instead of performing the intersection natively in C++.

```nix
# Slow: runs N Nix closures (or O(n*m) elem scans) over key names
commonKeys = builtins.filter (k: builtins.hasAttr k other) (builtins.attrNames attrs);
```

## Fix

Compute the intersection natively with C++ `builtins.intersectAttrs` and take its `attrNames`:

```nix
# Fast: zero Nix closures, native C++ sorted-attrset intersection
commonKeys = builtins.attrNames (builtins.intersectAttrs attrs other);
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-65.8%` to `-100.0%`
- **Envs / Function Calls**: `-100.0%`
- **Lookups**: `-96.2%` to `-100.0%`
