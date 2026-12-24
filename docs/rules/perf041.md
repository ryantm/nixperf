# PERF041: `head (reverseList xs)` allocates a full reversed copy just to get the last element {#perf041}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF041` |
| **Slug** | `head-of-reverse-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF041]` |

## Overview

`builtins.head (lib.reverseList xs)` reverses the entire list in O(n) time and memory just to read its final element.

## Why this is slow

`lib.reverseList` allocates a brand-new N-element list of reversed `elemAt` thunks via `builtins.genList`. Reading the last element directly with `builtins.elemAt xs (builtins.length xs - 1)` (or `lib.last xs`) is O(1) with zero list allocation.

**Evaluation impact:** Measured across n=5..500: **63%–92% less GC allocation** and **28%–58% fewer thunks**.

## Bad

```nix
builtins.head (lib.reverseList parts)
```

## Good

```nix
builtins.elemAt parts (builtins.length parts - 1)
```

## How to fix

Replace with `builtins.elemAt xs (builtins.length xs - 1)` or `lib.last xs`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Both throw an error on empty lists (`[ ]`).

## Related

[PERF025](#perf025)
