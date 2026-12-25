# PERF176: `foldl' (acc: _: acc + 1) 0 xs` counts list elements in O(n) instead of O(1) `builtins.length` {#perf176}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF176` |
| **Slug** | `foldl-count-length` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF176]` |

## Overview

Counting all elements of a list with `builtins.foldl' (acc: _: acc + 1) 0 xs` runs an O(n) loop of Nix closures and `Env` allocations instead of calling the O(1) C++ `builtins.length` primop.

## Why this is slow

`builtins.length xs` reads the list's stored size in O(1) time with zero Nix closures or `Env` allocations.

## Bad

```nix
builtins.foldl' (acc: _: acc + 1) 0 xs
```

## Good

```nix
builtins.length xs
```

## How to fix

Run `nixperf lint -fix` or replace the counting fold with `builtins.length xs`.

## Related

[PERF103](#perf103), [PERF115](#perf115)
