# PERF056: `mapAttrsToList` over `filterAttrs` ignores keys and allocates two throwaway attrsets {#perf056}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF056` |
| **Slug** | `map-attrs-to-list-filter-attrs-unused-key` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF056]` |

## Overview

`lib.mapAttrsToList (_: v: body) (lib.filterAttrs (_: v: pred) s)` discards the attribute key in both lambdas while allocating two intermediate attribute sets in sequence.

## Why this is slow

1. `lib.filterAttrs` allocates `attrNames s`, N `{ name; value; }` attrsets, and re-sorts bindings via `builtins.listToAttrs` to build a filtered attrset.
2. `lib.mapAttrsToList` calls `builtins.mapAttrs` to allocate a second throwaway attrset and immediately discards its keys with `builtins.attrValues`.

Extracting `builtins.attrValues s` once and applying native `builtins.filter` + `builtins.map` eliminates both throwaway attribute sets and pure-Nix wrapper overhead.

**Evaluation impact:** Measured across n=5..2000: **21%–83% less GC allocation** and **34%–85% fewer thunks**.

## Bad

```nix
lib.mapAttrsToList (_: v: v.pname) (lib.filterAttrs (_: v: v.enable) pkgs)
```

## Good

```nix
builtins.map (v: v.pname) (builtins.filter (v: v.enable) (builtins.attrValues pkgs))
```

## How to fix

Replace with `builtins.map (v: body) (builtins.filter (v: pred) (builtins.attrValues s))` (or `builtins.filter (v: pred) (builtins.attrValues s)` when `body` is simply `v`). Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF030](#perf030), [PERF033](#perf033)
