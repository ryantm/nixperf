# PERF103: `lib.count pred xs` runs pure-Nix `foldl'` instead of `builtins.length (builtins.filter pred xs)` {#perf103}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF103` |
| **Slug** | `lib-count-over-length-filter` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF103]` |

## Overview

`lib.count` in Nixpkgs is implemented in pure Nix as `pred: builtins.foldl' (c: x: if pred x then c + 1 else c) 0`. Even though `builtins.filter` allocates a filtered list, its tight C++ loop followed by $O(1)$ `builtins.length` is significantly cheaper than invoking two nested Nix closures on every element.

## Why this is slow

Pre-forced multi-size benchmarks (`n = 50..2000`) show `builtins.length (builtins.filter pred xs)` reduces GC allocations by **51%–77%**, thunks by **92%**, and closure `Env` frames and function calls by **67%**.

## Bad

```nix
lib.count (x: x != null) items
```

## Good

```nix
builtins.length (builtins.filter (x: x != null) items)
```

## How to fix

Replace `lib.count pred xs` with `builtins.length (builtins.filter pred xs)` (or `builtins.any pred xs` when only testing `> 0` / `== 0`, see [PERF051](#perf051)). Run `nixperf lint -fix` to apply automatically.

## Related

[PERF051](#perf051), [PERF006](#perf006)
