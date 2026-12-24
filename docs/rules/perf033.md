# PERF033: `attrValues`/`attrNames` over `filterAttrs` allocates a throwaway intermediate attrset {#perf033}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF033` |
| **Slug** | `attr-values-or-names-of-filter-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF033]` |

## Overview

`attrValues (filterAttrs (_: v: pred) s)` and `attrNames (filterAttrs (k: _: pred) s)` build a brand-new attrset in pure Nix and immediately discard it.

## Why this is slow

`lib.filterAttrs` builds an entire intermediate attrset via `listToAttrs (concatMap ... (attrNames s))`. Calling `attrValues` or `attrNames` on the result immediately discards that attrset, whereas `builtins.filter` over `builtins.attrValues s` or `builtins.attrNames s` runs in native C++ with zero intermediate attrsets.

**Evaluation impact:** Measured across n=5..500: **46%–59% less GC allocation** and **50%–96% fewer thunks**.

## Bad

```nix
builtins.attrValues (lib.filterAttrs (_: v: lib.isDerivation v) pkgs)
builtins.attrNames (lib.filterAttrs (k: _: k != "default") sets)
```

## Good

```nix
builtins.filter (v: lib.isDerivation v) (builtins.attrValues pkgs)
builtins.filter (k: k != "default") (builtins.attrNames sets)
```

## How to fix

Replace with `builtins.filter (v: pred) (builtins.attrValues s)` or `builtins.filter (k: pred) (builtins.attrNames s)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Exact same element order (lexicographical key order) and value laziness.

## Related

[PERF030](#perf030), [PERF031](#perf031)
