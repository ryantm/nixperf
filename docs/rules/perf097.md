# PERF097: `mapAttrsToList`/`foldlAttrs`/`concatMapAttrsStringSep` ignores the attribute value instead of iterating `builtins.attrNames` {#perf097}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF097` |
| **Slug** | `unused-value-attrset-traversal` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF097]` |

## Overview

Just as `PERF030`/`PERF046`/`PERF047` optimize unused-key attrset traversals with `builtins.attrValues`, calling `lib.mapAttrsToList (k: _: ...) s`, `builtins.concatLists (lib.mapAttrsToList (k: _: ...) s)`, `lib.foldlAttrs (acc: k: _: ...) init s`, or `lib.concatMapAttrsStringSep sep (k: _: ...) s` when the **value** is unused builds a throwaway intermediate attrset or performs $N$ wasted `s.${k}` lookups instead of iterating `builtins.attrNames s` directly.

## Why this is slow

Benchmarked across `n = 5..2000`:
- `mapAttrsToList (k: _: body) s` → `builtins.map (k: body) (builtins.attrNames s)`: **-8.6% to -99.9% GC Alloc, -28.3% to -99.8% Thunks, -33.5% to -94.4% Envs**.
- `foldlAttrs (acc: k: _: body) init s` → `builtins.foldl' (acc: k: body) init (builtins.attrNames s)`: **-24.0% to -100% GC Alloc, -64.8% to -99.9% Thunks, -50.2% Envs**.
- `concatMapAttrsStringSep sep (k: _: body) s` → `builtins.concatStringsSep sep (builtins.map (k: body) (builtins.attrNames s))`: **-9.2% to -100% GC Alloc, -29.7% to -99.8% Thunks, -33.6% Envs**.
- `concatLists (mapAttrsToList (k: _: body) s)` → `builtins.concatMap (k: body) (builtins.attrNames s)`: **-5.9% to -99.9% GC Alloc, -56.6% to -99.1% Thunks, -33.5% Envs**.

## Bad

```nix
lib.mapAttrsToList (k: _: "x-${k}") attrs
lib.foldlAttrs (acc: k: _: acc + builtins.stringLength k) 0 attrs
```

## Good

```nix
builtins.map (k: "x-${k}") (builtins.attrNames attrs)
builtins.foldl' (acc: k: acc + builtins.stringLength k) 0 (builtins.attrNames attrs)
```

## How to fix

Operate directly on `builtins.attrNames s`. Safe deterministic auto-fix via `nixperf lint -fix`.

## Related

[PERF030](#perf030), [PERF046](#perf046), [PERF047](#perf047)
