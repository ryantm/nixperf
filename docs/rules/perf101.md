# PERF101: `builtins.sort (a: b: a < b)` bypasses C++ Nix's `prim_lessThan` fast path {#perf101}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF101` |
| **Slug** | `sort-lambda-less-than` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF101]` |

## Overview

In both C++ Nix (`src/libexpr/primops.cc:prim_sort`) and Lix (`lix/libexpr/primops.cc`), `builtins.sort` checks whether its comparator is pointer-identical to `builtins.lessThan` (`target == &prim_lessThan`). When it matches, `peeksort` invokes C++ `CompareValues` directly with **zero** Nix function calls and **zero** `Env` allocations.

## Why this is slow

Writing `builtins.sort (a: b: a < b) xs` or `builtins.sort (a: b: builtins.lessThan a b) xs` passes an `ExprLambda` instead of the primop pointer. On every $O(n \log n)$ comparison, the evaluator allocates two closure `Env` frames, evaluates an `ExprCall`, and dispatches `prim_lessThan` indirectly — increasing function calls and `Env` frames by **3×** and GC allocations by **~29%** at `n = 2000`.

## Bad

```nix
builtins.sort (a: b: a < b) items
```

## Good

```nix
builtins.sort builtins.lessThan items
```

## How to fix

Pass `builtins.lessThan` directly to `builtins.sort` (or `lib.sort`). Run `nixperf lint -fix` to apply this rewrite automatically.

## Related

[PERF052](#perf052), [PERF088](#perf088), [PERF094](#perf094)
