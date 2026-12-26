# PERF136: Nested `filter (x: p) (filter (x: q) xs)` allocates an intermediate list instead of fusing with `&&` {#perf136}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF136` |
| **Slug** | `nested-filter-over-and` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF136]` |

## Why it hurts

Chaining `builtins.filter (x: p) (builtins.filter (x: q) xs)` executes two separate C++ filter passes: the inner `filter` allocates an intermediate list of surviving pointers, and then the outer `filter` traverses that list, allocating a second `Env` frame and dispatching a second Nix closure for every surviving element before allocating the final list.

Fusing both predicates into a single `builtins.filter (x: (q) && (p)) xs` eliminates the intermediate list and collapses two closure dispatches per surviving element into one. In **C++ Nix**, this cuts **33%–52% of GC allocations**, **33% of thunks**, and **44%–50% of `Env` frames and Nix function calls**. In **`iets`**, the savings are amplified because bump-allocated worker arenas keep the dead intermediate filtered list alive in RSS for the rest of evaluation.

## Before (slow)

```nix
builtins.filter (x: x < 100) (builtins.filter (x: x > 0) xs)
```

## After (fast)

```nix
builtins.filter (x: (x > 0) && (x < 100)) xs
```

## When to ignore / Edge cases

- **Short-circuit predicate order**: The inner predicate `q` MUST come **first** (`(q) && (p)`), because `p` may rely on invariants established by `q` (for instance, `builtins.filter (x: x.enable) (builtins.filter builtins.isAttrs xs)` would throw if `x.enable` ran before `isAttrs`). `nixperf lint -fix` always preserves inner-to-outer order.
- **Function-identifier predicates**: `nixperf` intentionally does not rewrite `builtins.filter predA (builtins.filter predB xs)` when predicates are already named functions (not inline lambdas), because wrapping them in `(x: predB x && predA x)` can add closure-call overhead if the inner filter rejects most elements.
- **Parameter name mismatches**: When outer and inner inline lambdas use different parameter names, `nixperf` avoids unsafe automatic renaming; you can fuse them manually by unifying the parameter name.
- Suppress specific cases with `# nixperf: ignore[PERF136]`.

## See also

[PERF043](#perf043), [PERF067](#perf067), [PERF069](#perf069), [PERF075](#perf075)
