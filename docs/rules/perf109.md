# PERF109 — `builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers {#perf109}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF109` (`try-eval-in-loop`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF109]` |

## Why it hurts

In C++ Nix, `builtins.tryEval` catches `throw` and `assert` failures using real C++ stack unwinding (`try`/`catch`). Every caught failure unwinds across C++ stack frames (microseconds per throw—orders of magnitude slower than normal Nix expressions) and caches the failure by allocating an `ExceptionRef : gc_cleanup` object that registers a Boehm GC finalizer, adding pause overhead to every subsequent GC cycle.

Inside `map`, `filter`, `foldl'`, or attrset traversals, using `tryEval` for routine presence/type checks drives 58%–89% extra GC allocations, ~66% more thunks, and severe CPU spikes in C++ Nix; in `iets`, trapping and propagating evaluation errors across the parallel thunk graph similarly stalls workers and allocates error state per item.

## Before (slow)

```nix
builtins.filter (x: (builtins.tryEval x.meta.broken).value == false) packages
```

## After (fast)

```nix
builtins.filter (x: !(x.meta.broken or false)) packages
```

## When to ignore / Edge cases

- **Only catches `throw` / `assert`**: Remember that `builtins.tryEval` does *not* catch type errors or missing-attribute errors (`x.missing`)—only explicit `throw` and `assert`—so replacing `tryEval` with `?` / `or` / `builtins.isAttrs` / `builtins.isNull` is both faster and safer where structural checks suffice.
- **Scanning Nixpkgs `aliases.nix` or `broken`/`insecure` derivations**: When intentionally inspecting arbitrary Nixpkgs attributes that may evaluate `throw "removed alias..."` (such as package-set audits or Hydra release jobs), `builtins.tryEval` is genuinely required.
- Suppress unavoidable exception-catching loops with `# nixperf: ignore[PERF109]`.

## See also

[PERF021](#perf021), [PERF081](#perf081), [RT012](#rt012)
