# PERF185: `attr-path-dynamic-literal-list` {#perf185}

- **Severity**: `warning`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Passing a literal list containing dynamic segments—such as `lib.attrByPath [ host.desktop ] null configs` or `lib.hasAttrByPath [ k "sub" ] attrs`—to `lib.attrByPath`, `lib.hasAttrByPath`, `lib.getAttrFromPath`, or `lib.setAttrByPath` executes recursive pure-Nix list traversal and closure allocations on every lookup instead of native Nix `${...}` attribute syntax.

```nix
# Slow: pure-Nix recursive path traversal
desktop = lib.attrByPath [ host.desktop ] null compositors;
hasSub  = lib.hasAttrByPath [ key "enable" ] config;
```

## Fix

Use native Nix dynamic attribute selection, `?`, or nested attrset syntax directly:

```nix
# Fast: native C++ attribute operations with zero pure-Nix recursion
desktop = compositors.${host.desktop} or null;
hasSub  = config ? ${key}.enable;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-29.7%` to `-99.0%`
- **Thunks**: `-84.1%` to `-100.0%`
- **Envs / Function Calls**: `-80.0%` to `-93.0%`
