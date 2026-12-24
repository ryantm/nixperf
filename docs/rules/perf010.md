# PERF010: Rebuilding an attrset via `listToAttrs (map ... (attrNames s))` instead of `builtins.mapAttrs` {#perf010}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF010` |
| **Slug** | `map-attrs-via-list-to-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF010]` |

## Overview

Mapping over `builtins.attrNames` into `{ name; value; }` records and calling `builtins.listToAttrs` allocates keys, N temporary attrsets, and re-sorts bindings.

## Why this is slow

Because keys are unchanged and already sorted in `set`, `builtins.mapAttrs` allocates the result attrset directly in O(n) without creating an `attrNames` list, N `{ name; value; }` attrsets, or re-sorting in `listToAttrs`.

**Evaluation impact:** 3x–5x extra memory allocations and O(n log n) re-sorting vs native O(n) `builtins.mapAttrs`.

## Bad

```nix
builtins.listToAttrs (
  builtins.map (k: { name = k; value = f set.${k}; }) (builtins.attrNames set)
)
```

## Good

```nix
builtins.mapAttrs (k: v: f v) set
```

## How to fix

Replace with `builtins.mapAttrs (k: v: ...) set`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Only applies when the output attribute names equal the input attribute names (`name = k`). If keys are renamed, `lib.mapAttrs'` or `listToAttrs` is still needed.

## Related

[PERF029](#perf029), [PERF030](#perf030)
