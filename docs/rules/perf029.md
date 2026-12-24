# PERF029: `map (k: s.${k}) (attrNames s)` allocates keys and looks up every attribute instead of `builtins.attrValues` {#perf029}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF029` |
| **Slug** | `redundant-map-attr-names-get-attr` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF029]` |

## Overview

Mapping `k: s.${k}` (or `builtins.getAttr k s`) over `builtins.attrNames s` allocates a key list and performs N binary searches instead of calling native `builtins.attrValues s`.

## Why this is slow

`builtins.attrValues s` copies value pointers directly from `s`'s sorted binding array in O(n) C++ without allocating a key list or performing N O(log n) attribute lookups.

**Evaluation impact:** O(n log n) lookups plus key-list allocation vs single-pass O(n) C++ `builtins.attrValues`.

## Bad

```nix
builtins.map (k: s.${k}) (builtins.attrNames s)
```

## Good

```nix
builtins.attrValues s
```

## How to fix

Replace with `builtins.attrValues s` (which returns values in the exact same lexicographical key order as `attrNames`). Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

None — `builtins.attrValues` preserves exact key order and value laziness.

## Related

[PERF010](#perf010), [PERF030](#perf030)
