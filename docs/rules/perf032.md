# PERF032: `filterAttrs` selecting keys present in another set/list instead of `builtins.intersectAttrs` {#perf032}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF032` |
| **Slug** | `filter-attrs-intersect-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF032]` |

## Overview

Using pure-Nix `lib.filterAttrs` to keep only keys present in `other` (`other ? ${k}` / `hasAttr k other`) or `keys` (`elem k keys`) rebuilds the attrset in pure Nix instead of using native C++ `builtins.intersectAttrs`.

## Why this is slow

`builtins.intersectAttrs other s` computes the key intersection natively in C++ in `O(min(|other|, |s|) * log max)` while keeping values from the second argument (`s`), avoiding `lib.filterAttrs`'s pure-Nix `attrNames` + `concatMap` + `listToAttrs` pipeline (and avoiding O(n * m) `elem` scans).

**Evaluation impact:** Measured across n=5..500: **64%–71% less GC allocation**, **79%–95% fewer thunks**, and **13%–44% less CPU** for `other ? ${k}` -> `builtins.intersectAttrs other s` (and up to **-57% CPU / -92% thunks** vs `elem k keys`).

## Bad

```nix
# Selecting keys present in another set
lib.filterAttrs (k: _: allowed ? ${k}) attrs

# Selecting keys present in a list
lib.filterAttrs (k: _: builtins.elem k [ "a" "b" ]) attrs
```

## Good

```nix
builtins.intersectAttrs allowed attrs

builtins.intersectAttrs (
  builtins.listToAttrs (builtins.map (name: { inherit name; value = null; }) [ "a" "b" ])
) attrs
```

## How to fix

Use `builtins.intersectAttrs other s` (note argument order: `intersectAttrs` takes values from the **second** argument `s`). Safe auto-fix applies via `nixperf lint -fix` for `other ? ${k}`, `hasAttr k other`, and string-literal key lists.

## Caveats

Double-check argument order: `builtins.intersectAttrs other s` preserves the values from `s`, not `other`. When replacing `elem k keys`, ensure `keys` contains only strings without string context.

## Related

[PERF031](#perf031), [PERF005](#perf005), [PERF039](#perf039)
