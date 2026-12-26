# PERF095 — Single-attribute `inherit (expr) a;` inside a loop allocates an extra `Env` frame and thunk {#perf095}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF095` (`single-attr-inherit-from-in-loop`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF095]` |

## Why it hurts

In C++ Nix (`ExprAttrs::eval`), `inherit (expr) a b c;` shares the evaluation of `expr` across all inherited attributes by allocating a dedicated `Env` frame containing `expr` and binding each attribute to a `vInheritedFrom` thunk referencing that frame. That sharing pays off when inheriting two or more attributes from a computed expression, but when only a **single** attribute is inherited (`inherit (expr) a;`), there is nothing to share: Nix still allocates the extra `Env` frame and indirection thunk on every loop iteration.

Replacing single-attribute `inherit (expr) a;` inside loops with direct `a = expr.a;` avoids the extra `Env` frame—saving 6%–11% GC allocations, up to 53% thunks (when `expr` is computed), and 33%–36% `Env` allocations in C++ Nix, and reducing permanent arena allocations in `iets`.

## Before (slow)

```nix
builtins.map (x: {
  inherit (x.meta) homepage;
  name = x.pname;
}) packages
```

## After (fast)

```nix
builtins.map (x: {
  homepage = x.meta.homepage;
  name = x.pname;
}) packages
```

## When to ignore / Edge cases

- **Two or more inherited attributes**: `inherit (expr) a b;` is *faster* than `a = expr.a; b = expr.b;` when `expr` is non-trivial because it evaluates `expr` only once. `PERF095` strictly flags single-attribute `inherit (expr) a;` inside loops.
- **Outside loops**: Single-attribute `inherit (expr) a;` at top level has negligible cost and is not flagged.
- **Readability / formatter preferences**: Because `PERF095` is `info` severity, suppress with `# nixperf: ignore[PERF095]` where `inherit` style is preferred on tiny lists.

## See also

[PERF019](#perf019), [PERF057](#perf057), [PERF106](#perf106), [RT009](#rt009), [RT016](#rt016)
