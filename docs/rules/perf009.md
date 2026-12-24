# PERF009: `elem k (attrNames s)` allocates all keys and scans linearly {#perf009}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF009` |
| **Slug** | `attr-names-elem-lookup` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF009]` |

## Overview

Checking whether an attribute exists via `builtins.elem k (builtins.attrNames s)` allocates an O(n) list of all keys and scans it linearly.

## Why this is slow

Nix attrsets store bindings sorted by symbol pointer, so `builtins.hasAttr k s` (or `s ? ${k}`) performs a zero-allocation O(log n) binary search directly on the attrset. `attrNames` allocates a fresh list of every key string and `elem` scans it linearly.

**Evaluation impact:** O(n) time and O(n) allocations vs O(log n) zero-allocation lookup.

## Bad

```nix
builtins.elem key (builtins.attrNames set)
```

## Good

```nix
builtins.hasAttr key set
```

## How to fix

Replace with `builtins.hasAttr key set` (or `set ? ${key}`). Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

`builtins.hasAttr` requires `key` to be a string; if `key` may be a non-string where `elem` would simply return `false`, guard with `builtins.isString key && builtins.hasAttr key set`.

## Related

[PERF005](#perf005), [PERF011](#perf011)
