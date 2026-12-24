# PERF054: Redundant O(n^2) `lib.unique` on an already-unique list (`attrNames` or nested `unique`) {#perf054}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF054` |
| **Slug** | `redundant-unique` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF054]` |

## Overview

Wrapping `builtins.attrNames s` or another `lib.unique` call in `lib.unique` performs a quadratic no-op over elements that are already guaranteed duplicate-free.

## Why this is slow

`lib.unique` is implemented in pure Nix as `builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) [ ]`, which runs in O(n^2) time and O(n^2) list-concat allocations. Because Nix attribute sets cannot hold duplicate keys, `builtins.attrNames s` is already sorted and strictly unique; likewise `lib.unique` is idempotent.

**Evaluation impact:** Measured across n=5..500: **63%–87% less GC allocation** (7.6x less memory at n=500) and **up to 82% fewer thunks**.

## Bad

```nix
lib.unique (builtins.attrNames cfg.datasets)
lib.unique (lib.unique items)
```

## Good

```nix
builtins.attrNames cfg.datasets
lib.unique items
```

## How to fix

Remove the redundant outer `lib.unique` call. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF055](#perf055)
