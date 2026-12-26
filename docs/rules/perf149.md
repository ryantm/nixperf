# PERF149: Adjacent `lib.optionalAttrs` updates with the same condition allocate extra attrsets {#perf149}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF149` |
| **Slug** | `chained-same-cond-optional-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF149]` |

## Why it hurts

Chaining `base // lib.optionalAttrs cond { a = 1; } // lib.optionalAttrs cond { b = 2; }` with the same condition `cond` evaluates `cond` multiple times, dispatches pure-Nix `lib.optionalAttrs` (allocating curried closures and `Env` frames) for every chunk, and executes an extra `//` attrset merge that copies the entire accumulated binding array on each step.

Merging adjacent disjoint attribute sets under a single `lib.optionalAttrs cond { a = 1; b = 2; }` checks `cond` once, invokes `optionalAttrs` once, and performs a single `//` copy. In **C++ Nix**, this eliminates **up to 100% of extra GC allocations**, **25% of thunks**, and **50% of `Env` frames and Nix function calls** around the merge. In **`iets`**, the savings are amplified because bump-allocated worker arenas retain every discarded intermediate `//` attrset copy in RSS until evaluation completes.

## Before (slow)

```nix
base
  // lib.optionalAttrs cfg.enable { a = 1; }
  // lib.optionalAttrs cfg.enable { b = 2; }
```

## After (fast)

```nix
base // lib.optionalAttrs cfg.enable { a = 1; b = 2; }
```

## When to ignore / Edge cases

- **Overlapping keys**: Merging `{ a = 1; } // { a = 2; }` into `{ a = 1; a = 2; }` would be a Nix duplicate-attribute error. `nixperf` only merges adjacent blocks whose top-level static attribute keys are provably disjoint.
- **Constant `true`/`false` conditions**: `lib.optionalAttrs true ...` and `lib.optionalAttrs false ...` are folded directly by [PERF145](#perf145) instead of `PERF149`.
- **Non-adjacent blocks or dynamic keys**: Blocks separated by other `//` operands or containing dynamic `${...}` keys are left untouched to preserve precedence and shadowing order.
- Suppress specific cases (e.g., intentionally grouped sections with distinct comments) with `# nixperf: ignore[PERF149]`.

## See also

[PERF096](#perf096), [PERF114](#perf114), [PERF145](#perf145), [PERF155](#perf155)
