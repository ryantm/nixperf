# PERF174 — `builtins.attrNames` on a plain static attrset literal {#perf174}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF174` |
| **Slug** | `static-attr-names-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF174]` |

## Why it hurts

Calling `builtins.attrNames { b = ...; a = ...; }` on a plain, non-recursive attrset literal with statically known keys allocates an entire `Bindings` attrset and thunks for every bound value, then immediately calls `builtins.attrNames` to extract a sorted list of string keys and discards the attrset and all of its values.

- **C++ Nix**: Writing the sorted key list literal `[ "a" "b" ]` directly skips attrset construction, value-thunk allocation, and primop dispatch, cutting **67%–72% of GC allocations** and **98%–100% of thunks and lookups**.
- **`iets`**: Prevents allocating a dead attrset and its discarded value thunks into bump-allocated worker arenas where they cannot be freed mid-evaluation.

## Before (slow)

```nix
builtins.attrNames {
  zebra = 1;
  alpha = 2;
}
```

## After (fast)

```nix
[ "alpha" "zebra" ]
```

## When to ignore / Edge cases

- **Laziness preserved**: `builtins.attrNames` never forces the attribute values of an attrset, so replacing `builtins.attrNames { a = throw "unused"; }` with `[ "a" ]` preserves exact Nix laziness semantics.
- **Matcher scope**: `PERF174` only fires on plain non-`rec`, non-legacy attrset literals with `<= 16` unique static top-level keys (no dynamic `${k}` keys, nested paths like `a.b = 1;`, or `inherit` clauses).
- **Empty attrset**: `builtins.attrNames { }` always simplifies directly to `[ ]`. Suppress intentional test cases with `# nixperf: ignore[PERF174]`.

## See also

[PERF011](#perf011), [PERF076](#perf076), [PERF139](#perf139), [PERF172](#perf172)
