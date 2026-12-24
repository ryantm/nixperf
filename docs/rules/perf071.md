# PERF071: Checking list uniqueness via `length (lib.unique xs) == length xs` runs in O(n^2) {#perf071}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF071` |
| **Slug** | `length-unique-duplicate-check` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF071]` |

## Overview

Testing whether a list contains duplicate elements via `builtins.length (lib.unique xs) == builtins.length xs` (often inside NixOS `assertions`) invokes pure-Nix O(n^2) `lib.unique`.

## Why this is slow

`lib.unique` folds over the list with `builtins.elem` and `++`, taking O(n^2) comparisons and O(n^2) list copies. When elements are strings (or convertible to unique string keys via `toString`), `builtins.groupBy (x: x) xs` partitions keys in O(n log n) inside C++ without quadratic list copying.

**Evaluation impact:** Measured across n=5..500 string elements: **77%–90% less GC allocation** (9.5x less memory at n=500) and **~90% fewer thunks**.

## Bad

```nix
builtins.length (lib.unique names) == builtins.length names
```

## Good

```nix
builtins.length (builtins.attrNames (builtins.groupBy (x: x) names)) == builtins.length names
```

## Caveats

`builtins.groupBy` requires its key function to return strings; for non-string primitives (such as integers), pass `toString` as the key function (`builtins.groupBy toString ports`).

## Related

[PERF054](#perf054), [PERF055](#perf055), [PERF060](#perf060)
