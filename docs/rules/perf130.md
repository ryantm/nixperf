# PERF130: `lib.compareLists lib.compare` runs O(n^2) pure-Nix `tail` recursion instead of native list comparison {#perf130}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF130` |
| **Slug** | `compare-lists-with-compare` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF130]` |

## Overview

`lib.compareLists lib.compare a b` compares two lists element-by-element in pure Nix by recursively calling `builtins.tail` on both lists.

## Why this is slow

Because Nix lists are contiguous pointer arrays, `builtins.tail` copies all remaining $n - 1$ pointers on every recursive step — making `lib.compareLists` $O(n^2)$ in both time and memory. Meanwhile, Nix's built-in C++ comparison operators (`<`, `>`, `<=`, `>=`, `==`, `!=`) already compare lists lexicographically in $O(n)$ with zero allocations. Replacing `lib.compareLists lib.compare a b < 0` with `a < b` eliminates **99.5%–100% of GC allocations**, **97%–99.8% of thunks**, and **100% of Nix function calls**.

## Bad

```nix
lib.compareLists lib.compare verA verB < 0
```

## Good

```nix
verA < verB
```

## How to fix

Run `nixperf lint -fix` or compare lists directly with `<`, `>`, `<=`, `>=`, `==`, or `!=`.

## Related

[PERF025](#perf025), [PERF101](#perf101), [RT019](#rt019)
