# PERF222: `lib.filterAttrs (k: _: k == "key") s` scans all keys in O(n) instead of O(log n) lookup {#perf222}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF222` |
| **Slug** | `filter-attrs-single-key-eq` |
| **Severity** | `warning` |
| **Category** | `algorithmic` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF222]` |

## Overview

Filtering an attrset for a single static key with `lib.filterAttrs (k: _: k == "key") s` walks every attribute in `s` and rebuilds the attrset with `builtins.listToAttrs` instead of performing a single O(log n) lookup.

## Why this is slow

`lib.filterAttrs` calls `builtins.attrNames s`, allocates thunks for every key, runs the predicate closure on all N entries, and calls `builtins.listToAttrs`. Replacing it with `if s ? key then { inherit (s) key; } else { }` cuts **73%–86% of GC allocations**, **90%–96% of thunks**, and **89%–98% of function calls**.

## Bad

```nix
lib.filterAttrs (k: _: k == "default") cfg.profiles
```

## Good

```nix
if cfg.profiles ? default then { inherit (cfg.profiles) default; } else { }
```

## How to fix

Run `nixperf lint -fix` or replace with `if s ? key then { inherit (s) key; } else { }` (or `builtins.hasAttr` for non-identifier keys).

## Related

[PERF031](#perf031), [PERF032](#perf032), [PERF117](#perf117)
