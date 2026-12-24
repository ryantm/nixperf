# PERF118: `lib.foldAttrs` uses lazy pure-Nix `lib.foldr` per key instead of `builtins.zipAttrsWith` {#perf118}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF118` |
| **Slug** | `lib-fold-attrs-lazy-foldr` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF118]` |

## Overview

`lib.foldAttrs op nul sets` is implemented as `builtins.mapAttrs (name: lib.foldr op nul) (lib.zipAttrs sets)`. For every attribute key, it allocates a lazy pure-Nix `foldr` recursion chain (which builds O(k) thunks and can overflow Nix's call stack on large lists).

## Why this is slow

For strict reductions or list concatenation, native `builtins.zipAttrsWith` avoids `foldr` completely:
- `lib.foldAttrs (x: acc: x ++ acc) [ ] sets` → `builtins.zipAttrsWith (_: builtins.concatLists) sets`: **88%–99% fewer GC allocations**, **98%–99.9% fewer thunks**, and **99.9% fewer `Env` frames**.
- `lib.foldAttrs (x: acc: x + acc) 0 sets` → `builtins.zipAttrsWith (_: builtins.foldl' builtins.add 0) sets`: **77%–97% fewer GC allocations** and **99.9% fewer `Env` frames**.

## Bad

```nix
lib.foldAttrs (item: acc: item ++ acc) [ ] listOfSets
```

## Good

```nix
builtins.zipAttrsWith (_: builtins.concatLists) listOfSets
```

## How to fix

Replace `lib.foldAttrs` with `builtins.zipAttrsWith (_: builtins.concatLists)` (for `x ++ acc`) or `builtins.zipAttrsWith (_: builtins.foldl' op nul)` (for strict reductions). `nixperf lint -fix` automatically rewrites forward `++`, numeric `+`, and `*` cases.

## Related

[PERF001](#perf001), [PERF013](#perf013), [PERF026](#perf026)
