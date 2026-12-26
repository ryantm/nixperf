# PERF094 — Eta-reducible lambda `(x: f args... x)` inside `map`/`filter`/`any`/`all`/`concatMap` re-applies invariant arguments per element {#perf094}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF094` (`eta-reducible-loop-callback`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF094]` |

## Why it hurts

Because Nix has no loop-invariant code motion, writing `builtins.filter (s: lib.hasPrefix "foo" s) items` re-evaluates the curried application `lib.hasPrefix "foo"`—allocating an outer lambda `Env`, evaluating `lib.hasPrefix`, and allocating a partial-application closure (`stringLength "foo"` thunk, etc.)—on **every single element** of `items`. Similarly, `builtins.map (x: builtins.toString x) xs` or `builtins.map (x: builtins.elemAt x 0) xs` allocates an extra wrapper `Env` frame and thunk per element instead of dispatching directly to the native primop (`builtins.toString`, `builtins.head`).

Eta-reducing to `builtins.filter (lib.hasPrefix "foo") items` evaluates the invariant partial application once before the loop, eliminating 17%–83% of GC allocations, 25%–100% of thunks, and 50%–60% of closure `Env` frames in C++ Nix—and avoiding permanent per-element closure/env retention in `iets`'s bump-allocated worker arenas.

## Before (slow)

```nix
builtins.filter (s: lib.hasPrefix "nix-" s) names
```

## After (fast)

```nix
builtins.filter (lib.hasPrefix "nix-") names
```

## When to ignore / Edge cases

- **Strictness of partial application**: Eta-reducing `(x: f arg x)` to `(f arg)` evaluates `f arg` once when the loop starts (even if `items` is empty). `PERF094` restricts auto-fixes to a curated set of pure, non-throwing functions with static/safe leading arguments (`lib.hasPrefix`, `lib.removePrefix`, `lib.hasSuffix`, `builtins.replaceStrings`, `builtins.toString`, `builtins.elemAt x 0`, etc.).
- **Non-curried / multi-argument builtins**: Do not manually eta-reduce functions whose leading arguments could throw if evaluated on an empty list.
- Suppress with `# nixperf: ignore[PERF094]`.

## See also

[PERF048](#perf048), [PERF068](#perf068), [PERF098](#perf098), [PERF101](#perf101), [PERF112](#perf112), [RT016](#rt016)
