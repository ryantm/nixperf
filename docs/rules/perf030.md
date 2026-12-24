# PERF030: `mapAttrsToList` / `attrValues (mapAttrs ...)` discards the key and allocates a throwaway attrset {#perf030}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF030` |
| **Slug** | `map-attrs-to-list-unused-key` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF030]` |

## Overview

`lib.mapAttrsToList (_: v: expr) s` (or `attrValues (mapAttrs (_: v: expr) s)`) constructs a brand-new intermediate attrset of size N and immediately discards it.

## Why this is slow

`lib.mapAttrsToList f s` is implemented as `builtins.attrValues (builtins.mapAttrs f s)`. When `f` ignores the attribute name, allocating an intermediate attrset of N sorted bindings just to extract its values is pure waste compared to `builtins.map (v: expr) (builtins.attrValues s)`.

**Evaluation impact:** Unnecessary O(n) attrset binding allocation and GC churn.

## Bad

```nix
lib.mapAttrsToList (_: v: v.name) pkgsSet
```

## Good

```nix
builtins.map (v: v.name) (builtins.attrValues pkgsSet)
```

## How to fix

Replace with `builtins.map (v: expr) (builtins.attrValues s)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

None — `builtins.attrValues s` yields values in the exact same sorted key order as `mapAttrsToList`.

## Related

[PERF010](#perf010), [PERF029](#perf029)
