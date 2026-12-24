# PERF013: Lazy `foldr` used for strict numeric reduction {#perf013}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF013` |
| **Slug** | `lazy-foldr-accumulator` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF013]` |

## Overview

Using `lib.foldr` for numeric reduction (`+`, `*`) constructs an O(n) chain of nested thunks before forcing.

## Why this is slow

`lib.foldr` is implemented in pure Nix recursion and builds `x_0 + (x_1 + (x_2 + ... + 0))` in memory before evaluating the innermost addition. On large lists this allocates O(n) thunks and can overflow the Nix evaluator stack.

**Evaluation impact:** O(n) thunk memory and potential stack overflow; contributes to [RT009](#rt009).

## Bad

```nix
lib.foldr (x: acc: x + acc) 0 nums
```

## Good

```nix
builtins.foldl' (acc: x: acc + x) 0 nums
```

## How to fix

Use strict native `builtins.foldl'` which evaluates the accumulator eagerly in C++ with O(1) stack. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Safe for commutative/associative numeric reductions (`+`, `*`). Keep `foldr` when you genuinely rely on right-associative lazy short-circuiting.

## Related

[PERF026](#perf026), [RT009](#rt009)
