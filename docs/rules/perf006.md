# PERF006: Testing emptiness via `filter` instead of short-circuiting `builtins.any` {#perf006}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF006` |
| **Slug** | `length-filter-check` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF006]` |

## Why it hurts

Expressions like `builtins.length (builtins.filter pred xs) > 0`, `!= 0`, `== 0`, or `builtins.filter pred xs == [ ]` force `builtins.filter` to evaluate `pred` on *every* element of `xs` and allocate a new contiguous list containing all matches before discarding it:

- **C++ Nix**: Pays `O(n)` predicate evaluations plus temporary list allocation and Boehm GC pressure, even when element `0` already satisfies `pred`.
- **`iets`**: The discarded filtered list and every unnecessary predicate thunk remain permanently allocated in the bump arena ([RT031](#rt031)) instead of short-circuiting in `O(1)` best-case time and zero list allocations via `builtins.any`.

Observed across 6 sites in `nixpkgs` (100% sampled precision; all auto-fixes parse cleanly).

## Before (slow)

```nix
# Evaluates `pred` on every element and allocates a throwaway filtered list
builtins.length (builtins.filter (x: x.enable) services) > 0

builtins.filter (x: x.enable) services == [ ]
```

## After (fast)

```nix
# Stops on the first match with zero list allocation
builtins.any (x: x.enable) services

!(builtins.any (x: x.enable) services)
```

## When to ignore / Edge cases

- **Strictness difference**: `builtins.any` is strictly lazier than `filter` — it never evaluates elements after the first `true`. If a later element would `throw` or fail a type check that `filter` previously surfaced eagerly, `any` will not trigger it once an earlier match succeeds.
- **Reused filtered list**: If you actually need the filtered elements later in the same scope, bind `let matches = builtins.filter pred xs; in ...` once rather than calling both `any` and `filter`. Suppress intentional cases with `# nixperf: ignore[PERF006]`.

## See also

[RT031](#rt031), [PERF007](#perf007), [PERF028](#perf028), [PERF036](#perf036), [PERF037](#perf037), [PERF051](#perf051)
