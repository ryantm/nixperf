# PERF228 — Loop-invariant expensive computation inside a traversal callback is recomputed on every element {#perf228}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF228` (`loop-invariant-expensive-computation`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Neither C++ Nix nor `iets` performs automatic loop-invariant code motion (LICM) or full laziness lifting out of lambdas. When a traversal callback (`map`, `filter`, `concatMap`, `mapAttrs`, `foldl'`, etc.) calls an expensive pure operation—such as `filterAttrs`, `mapAttrs`, `mapAttrsToList`, `sort`, `unique`, `flatten`, `splitString`, `split`, `recursiveUpdate`, `mergeAttrsList`, `listToAttrs`, or `toJSON`—using arguments that do **not** depend on any loop parameter, the evaluator creates a fresh thunk and recomputes the exact same result on every single iteration (`O(n * cost)` instead of `O(cost)`).

- **C++ Nix**: Multiplies GC allocations by **12%–71%**, thunks by **49%–92%**, and function calls by **82%–95%**.
- **`iets`**: Every redundant recomputation permanently consumes worker bump-arena memory across all `n` iterations, multiplying peak RSS.

## Before (slow)

```nix
# `lib.splitString ":" envPath` does not depend on `x`, yet runs once per item
builtins.map (x: lib.splitString ":" envPath ++ [ x ]) items
```

## After (fast)

```nix
let
  parts = lib.splitString ":" envPath;
in
builtins.map (x: parts ++ [ x ]) items
```

## When to ignore / Edge cases

- **Conditional / short-circuited branches**: If the loop-invariant expression sits inside an `if cond x then ... else ...` branch that is `false` for all elements of `items`, hoisting it to a `let` binding outside the loop is still lazy in Nix! Nix will only force the `let` thunk the first time the `true` branch is actually taken (and zero times if never taken), so hoisting into a `let` binding preserves laziness while sharing the result across all `true` hits.
- **Closure retention caveat on C++ Nix**: Avoid hoisting a massive parsed structure into an outer `let` that also returns a long-lived escaping closure that doesn't use it (see [PERF235](#perf235)).
- **Tiny loops**: If `items` has at most 1–2 elements, the savings are small; suppress with `# nixperf: ignore[PERF228]`.

## See also

[PERF021](#perf021), [PERF088](#perf088), [PERF112](#perf112), [PERF235](#perf235), [RT016](#rt016)
