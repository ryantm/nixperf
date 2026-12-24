# PERF063: `any (k: elem k list) (attrNames s)` allocates keys and scans in O(n * m) instead of O(m log n) `hasAttr` {#perf063}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF063` |
| **Slug** | `any-elem-over-attr-names` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF063]` |

## Overview

Testing whether any key of attribute set `s` appears in `list` via `builtins.any (k: builtins.elem k list) (builtins.attrNames s)` allocates a list of every key in `s` and performs an O(m) linear `elem` scan per key.

## Why this is slow

Allocating `builtins.attrNames s` costs O(n) memory, and calling `builtins.elem` for each key takes O(n * m) comparisons. Inverting the loop to iterate `list` and probe `s` with `builtins.hasAttr` avoids allocating `attrNames s` entirely and runs O(log n) binary search on `s`'s sorted bindings for O(m log n) total time.

## Bad

```nix
builtins.any (k: builtins.elem k illegalBackendNames) (builtins.attrNames cfg.backends)
```

## Good

```nix
builtins.any (k: builtins.isString k && builtins.hasAttr k cfg.backends) illegalBackendNames
```

## How to fix

Iterate `list` and probe `s` with `builtins.hasAttr` (guarded with `builtins.isString k` unless `list` is a static list of string literals). Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF005](#perf005), [PERF009](#perf009), [PERF039](#perf039)
