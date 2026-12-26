# PERF051 — Checking `lib.count pred xs == 0` / `> 0` instead of short-circuiting `builtins.any` {#perf051}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF051` (`count-zero-check`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF051]` |

## Why it hurts

`lib.count pred xs` is implemented in pure Nix as `builtins.foldl' (c: x: if pred x then c + 1 else c) 0 xs`. Comparing its result to zero (`> 0`, `!= 0`, `>= 1`, `== 0`, `< 1`) forces a strict traversal of the entire list even when the very first element matches `pred`.

- **C++ Nix:** Allocates a pure-Nix accumulator closure `Env` and integer boxing thunks on every list element across all `N` elements, with zero short-circuiting. Native C++ `builtins.any pred xs` evaluates `pred` directly in a loop and returns `true` immediately on the first match in O(1) best-case time.
- **`iets`:** Eliminates both the pure-Nix `foldl'` closure chain and all post-match predicate evaluations from the bump-allocated worker arena.

Measured across `n = 5..2000`: **67%–97% fewer GC allocations** and **~95% fewer thunks**. Occurs in `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  hasNested = lib.count builtins.isList versionSplit > 0;
  noNulls = lib.count builtins.isNull items == 0;
}
```

## After (fast)

```nix
{
  hasNested = builtins.any builtins.isList versionSplit;
  noNulls = !(builtins.any builtins.isNull items);
}
```

## When to ignore / Edge cases

- **Error-throwing predicates:** Because `builtins.any` short-circuits on the first `true` element, a `throw` or type error in a *later* element of `xs` will no longer be forced. In pure Nix this is almost always desired (and identical to `&&`/`||` semantics), unless you intentionally relied on forcing every element for validation.
- **Exact counts (> 1):** When checking `lib.count pred xs > 1` or `== 2`, `builtins.any` is not equivalent; consider [PERF103](#perf103) (`builtins.length (builtins.filter pred xs)`) instead.
- Suppress exceptions with `# nixperf: ignore[PERF051]`.

## See also

[PERF006](#perf006), [PERF028](#perf028), [PERF073](#perf073), [PERF103](#perf103), [RT016](#rt016)
