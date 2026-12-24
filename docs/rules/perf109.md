# PERF109: `builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers {#perf109}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF109` |
| **Slug** | `try-eval-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF109]` |

## Overview

In C++ Nix (`src/libexpr/primops.cc:prim_tryEval`, `eval.cc:handleEvalExceptionForThunk`), every caught `throw` or `assert` failure inside `builtins.tryEval` unwinds C++ exceptions across every intermediate thunk frame and allocates an `ExceptionRef : gc_cleanup` object that registers a Boehm GC finalizer.

## Why this is slow

Using `builtins.tryEval` as control flow inside `map`, `filter`, `concatMap`, `mapAttrs`, or folds incurs **58%–89% extra GC allocations**, **~66% more thunks**, **~71% more lookups**, and heavy C++ exception unwinding overhead whenever elements throw.

## Bad

```nix
builtins.map (x: (builtins.tryEval x.val).success) items
```

## Good

```nix
builtins.map (x: x ? val && !(x.broken or false)) items
```

## How to fix

Check structure or flags explicitly (`?`, `or`, `builtins.isAttrs`, `builtins.isNull`, `meta.broken`) instead of using `builtins.tryEval` for per-element control flow.

## Related

[PERF021](#perf021), [PERF081](#perf081)
