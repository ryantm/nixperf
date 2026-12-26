# PERF040: `map f (lib.range 0 (n - 1))` allocates an intermediate integer list instead of `builtins.genList` {#perf040}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF040` |
| **Slug** | `map-of-range` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF040]` |

## Why it hurts

`lib.range first last` is itself implemented in Nixpkgs as `builtins.genList (n: first + n) (last - first + 1)` (returning `[ ]` if `first > last`). Wrapping `lib.range` in `builtins.map f` allocates a full `n`-element integer list of `first + n` thunks only to immediately wrap each element in a second `map` list of `f` thunks:

- **C++ Nix**: Measured across `n = 5..500`, fusing directly into `builtins.genList` cuts **~35% GC allocations** and **61%–86% thunks** ([RT009](#rt009), [RT027](#rt027)).
- **`iets`**: Avoids permanently retaining the throwaway `lib.range` integer list and its addition thunks inside bump-allocated worker arenas ([RT031](#rt031)).

Observed across 15 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Allocates a range list of integers via genList, then allocates a second mapped list
builtins.map (i: "worker-${toString i}") (lib.range 0 (n - 1))

builtins.map (i: "port-${toString i}") (lib.range 8000 8015)
```

## After (fast)

```nix
# Single-pass native genList: zero intermediate integer list
builtins.genList (i: "worker-${toString i}") n

builtins.genList (i: "port-${toString (8000 + i)}") 16
```

## When to ignore / Edge cases

- **Negative lengths (CRITICAL)**: When `last < first`, `lib.range first last` safely returns `[ ]`, whereas `builtins.genList f count` **throws an error** when `count < 0` (e.g., `lib.range 0 (n - 1)` when `n < 0`). `nixperf lint -fix` only emits an auto-fix when `count` is provably non-negative (such as a non-negative literal or `builtins.length xs`). When refactoring general `lib.range a b` manually, clamp with `lib.max 0 (b - a + 1)` if `b < a` is possible.
- **Suppressing**: Suppress intentional range expressions with `# nixperf: ignore[PERF040]`.

## See also

[RT009](#rt009), [RT027](#rt027), [RT031](#rt031), [PERF012](#perf012)
