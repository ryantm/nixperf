# PERF040: `map f (lib.range 0 (n - 1))` allocates an intermediate integer list instead of `builtins.genList` {#perf040}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF040` |
| **Slug** | `map-of-range` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF040]` |

## Overview

`lib.range` itself allocates an integer list via `builtins.genList`, and wrapping it in `map` allocates a second list and extra thunks.

## Why this is slow

`lib.range first last` is `builtins.genList (n: first + n) (last - first + 1)`. Mapping over it creates two lists instead of passing the transform directly into `builtins.genList`.

**Evaluation impact:** Measured across n=5..500: **~35% less GC allocation** and **61%–86% fewer thunks**.

## Bad

```nix
builtins.map (i: "item-${toString i}") (lib.range 0 (builtins.length xs - 1))
```

## Good

```nix
builtins.genList (i: "item-${toString i}") (builtins.length xs)
```

## How to fix

Replace `map f (lib.range 0 (n - 1))` with `builtins.genList f n` (or `builtins.genList (i: f (a + i)) (b - a + 1)` when `b >= a`). Safe auto-fix applies via `nixperf lint -fix` when `n` is provably non-negative (integer literal or `length ...`).

## Caveats

When `last < first`, `lib.range first last` returns `[ ]`, whereas `builtins.genList` throws on negative lengths — ensure the length expression is `>= 0` when manually refactoring general `range a b` calls.

## Related

[PERF012](#perf012)
