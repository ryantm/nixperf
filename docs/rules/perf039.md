# PERF039: `subtractLists`/`intersectLists` with `attrNames s` scans linearly in O(n * m) instead of O(n log m) `hasAttr` {#perf039}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF039` |
| **Slug** | `subtract-or-intersect-lists-attr-names` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF039]` |

## Overview

`lib.subtractLists (attrNames s) xs` and `lib.intersectLists (attrNames s) xs` allocate a key list and run an O(m) linear `elem` scan for every element of `xs`.

## Why this is slow

`lib.subtractLists e xs` is `builtins.filter (x: !(builtins.elem x e)) xs` and `lib.intersectLists e xs` is `builtins.filter (x: builtins.elem x e) xs`. Passing `attrNames s` allocates all keys of `s` and linearly scans them for every item in `xs` instead of doing O(log |s|) `builtins.hasAttr x s` lookups directly on `s`.

**Evaluation impact:** Measured across n=5..500: **51%–73% fewer thunks**, **8%–20% less GC allocation**, and **13%–31% less CPU** (scaling from O(n * m) down to O(n log m)).

## Bad

```nix
lib.subtractLists (builtins.attrNames allowed) items
lib.intersectLists (builtins.attrNames allowed) items
```

## Good

```nix
builtins.filter (x: !(builtins.isString x && builtins.hasAttr x allowed)) items
builtins.filter (x: builtins.isString x && builtins.hasAttr x allowed) items
```

## How to fix

Replace with `builtins.filter` + `builtins.hasAttr` (guarded with `builtins.isString` for full polymorphic equivalence when `xs` may contain non-strings). Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Preserves exact polymorphic behavior even if `xs` contains integers, attrsets, or nulls.

## Related

[PERF005](#perf005), [PERF009](#perf009), [PERF032](#perf032)
