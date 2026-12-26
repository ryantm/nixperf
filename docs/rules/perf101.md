# PERF101 — `builtins.sort (a: b: a < b)` bypasses C++ Nix's `prim_lessThan` fast path {#perf101}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF101` (`sort-lambda-less-than`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF101]` |

## Why it hurts

In C++ Nix (`src/libexpr/primops.cc:prim_sort`) and Lix, `builtins.sort` explicitly checks whether its comparator is the `prim_lessThan` primop pointer (`target == &prim_lessThan`). When it is, the sort comparator invokes C++ `CompareValues` directly in a tight loop with **zero closure applications and zero `Env` allocations**.

Wrapping `<` in a user lambda `(a: b: a < b)` (or `(a: b: builtins.lessThan a b)`) defeats that pointer check: every one of the O(n log n) comparisons allocates two closure `Env` frames (`a` and `b`), constructs an intermediate partial-application closure, and forces an `ExprOpLt` evaluation—producing ~29% extra Boehm GC allocations and 3x as many function calls and `Env` frames in C++ Nix, while permanently bloating bump arenas in `iets`.

## Before (slow)

```nix
builtins.sort (a: b: a < b) packageNames
```

## After (fast)

```nix
builtins.sort builtins.lessThan packageNames
```

## When to ignore / Edge cases

- **Semantic equivalence**: `builtins.lessThan a b` and `a < b` invoke the exact same underlying Nix comparison operator (`CompareValues`) for integers, floats, strings, and lists.
- **Descending sort**: If you are reversing an ascending sort (`lib.reverseList (builtins.sort (a: b: a < b) xs)`), use `builtins.sort (a: b: b < a) xs` directly instead of allocating a reversed copy (see [PERF052](#perf052)).
- **Small lists**: On tiny lists (< 10 items) the absolute overhead is negligible, though `builtins.lessThan` is shorter and cleaner. Suppress with `# nixperf: ignore[PERF101]`.

## See also

[PERF052](#perf052), [PERF088](#perf088), [PERF094](#perf094), [PERF115](#perf115), [RT016](#rt016), [RT022](#rt022)
