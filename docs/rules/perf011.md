# PERF011: Checking empty attrset via `attrNames` allocates all keys {#perf011}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF011` |
| **Slug** | `empty-attrset-via-attrnames` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF011]` |

## Overview

`builtins.length (builtins.attrNames s) == 0`, `builtins.attrNames s == []`, `builtins.length (builtins.attrValues s) == 0`, or `builtins.attrValues s == []` allocates a list of every attribute in `s` just to test emptiness.

## Why this is slow

Comparing `s == { }` checks `s.attrs->empty()` in O(1) with zero allocations, whereas `builtins.attrNames s` allocates an N-element list of key strings.

**Evaluation impact:** O(n) key-list allocation vs O(1) zero-allocation check.

## Bad

```nix
builtins.length (builtins.attrNames attrs) == 0
```

## Good

```nix
attrs == { }
```

## How to fix

Replace with `attrs == { }` or `attrs != { }`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Assumes `attrs` is an attribute set (which `attrNames` also requires).

## Related

[PERF009](#perf009), [PERF027](#perf027)
