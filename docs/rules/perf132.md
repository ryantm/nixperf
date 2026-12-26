# PERF132: `lib.drop 1 xs` runs pure-Nix `genList` + `elemAt` instead of C++ `builtins.tail` {#perf132}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF132` |
| **Slug** | `lib-drop-one-over-tail` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF132]` |

## Why it hurts

`lib.drop count list` is implemented in pure Nix as `builtins.genList (i: builtins.elemAt list (i + count)) (len - count)` (after clamping `count` with `lib.max`). Calling `lib.drop 1 xs` therefore allocates a pure-Nix closure, an `Env` frame, and N - 1 lazy `builtins.elemAt` thunks (each retaining a pointer to `xs` and an integer offset) instead of copying the tail pointer slice directly in C++.

In **C++ Nix**, native `builtins.tail xs` copies the `Value*` sub-slice in a single C++ `memcpy`, eliminating **65%–89% of GC allocations** and **100% of thunks, `Env` frames, and Nix function calls**. In **`iets`**, avoiding the N - 1 per-element `elemAt` thunks shrinks both bump-arena memory and thunk-forcing overhead when the resulting list is later traversed.

## Before (slow)

```nix
rest = lib.drop 1 parts;
```

## After (fast)

```nix
# When `parts` is known to be non-empty:
rest = builtins.tail parts;

# When `parts` may be empty:
rest = if parts == [ ] then [ ] else builtins.tail parts;
```

## When to ignore / Edge cases

- **Empty-list behavior (why this rule is NOT auto-fixable)**: `lib.drop 1 [ ]` returns `[ ]`, whereas `builtins.tail [ ]` throws an evaluation error (`'tail' called on an empty list`). Only switch to bare `builtins.tail xs` when `xs` is guaranteed non-empty (e.g., the output of `lib.splitString`, which always has at least one element, or inside an `if xs != [ ]` branch); otherwise add an explicit `if xs == [ ]` guard.
- **Avoid recursive `builtins.tail` loops**: Using `builtins.tail` inside a recursive function still copies O(N^2) pointers across iterations — see [PERF025](#perf025).
- **Indexing element 1**: `builtins.head (lib.drop 1 xs)` is better written as `builtins.elemAt xs 1` (see [PERF059](#perf059), which takes precedence over `PERF132`).
- Suppress specific cases with `# nixperf: ignore[PERF132]`.

## See also

[PERF025](#perf025), [PERF059](#perf059), [PERF076](#perf076)
