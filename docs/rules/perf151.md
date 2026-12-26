# PERF151: `lib.mergeAttrs a b` invokes a curried pure-Nix wrapper instead of native `//` {#perf151}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF151` |
| **Slug** | `lib-merge-attrs-over-update` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF151]` |

## Why it hurts

`lib.mergeAttrs` is defined in Nixpkgs as a curried pure-Nix wrapper around Nix's built-in update operator: `a: b: a // b`. While `lib.mergeAttrs` is useful as a first-class function value passed to higher-order helpers, saturating it directly with both arguments (`lib.mergeAttrs a b`) looks up `mergeAttrs` on `lib`, allocates two curried closure `Env` frames, wraps both arguments in thunks, and dispatches two Nix calls before executing the exact same C++ `//` operator.

Using `a // b` directly executes the native C++ `ExprOpUpdate` node with zero closure overhead. In **C++ Nix**, this eliminates **49%–96% of GC allocations**, **99.9%–100% of thunks**, **67% of `Env` frames and Nix calls**, and **33% of attribute lookups** around the merge. In **`iets`**, avoiding the curried `Env` frames keeps bump-allocated worker arenas smaller and removes thunk indirections.

## Before (slow)

```nix
merged = lib.mergeAttrs base overrides;
```

## After (fast)

```nix
merged = base // overrides;
```

## When to ignore / Edge cases

- **Higher-order / partial application**: Unapplied `lib.mergeAttrs` passed to another function (e.g., `lib.zipAttrsWith ...`) is not flagged by `PERF151`. However, passing `lib.mergeAttrs` to `foldl'`/`foldr` is O(N^2) and is flagged separately by [PERF002](#perf002) (prefer `lib.mergeAttrsList`).
- **Operator precedence**: `//` has lower precedence than function application, so `f (lib.mergeAttrs a b)` becomes `f (a // b)` — `nixperf lint -fix` inserts parentheses automatically.
- **Chained literal merges**: If removing `lib.mergeAttrs` exposes `a // { x = 1; } // { y = 2; }`, see [PERF096](#perf096).
- Suppress specific cases with `# nixperf: ignore[PERF151]`.

## See also

[PERF002](#perf002), [PERF061](#perf061), [PERF096](#perf096)
