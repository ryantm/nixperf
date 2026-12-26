# PERF127: `lib.defaultTo` wraps a null check in a curried pure-Nix closure {#perf127}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF127` |
| **Slug** | `lib-default-to-over-if` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF127]` |

## Why it hurts

`lib.defaultTo` is defined in Nixpkgs as a curried two-argument pure-Nix function: `d: e: if e == null then d else e`. Because Nix represents curried multi-argument functions as nested closures, every saturated call `lib.defaultTo d x` performs a `lib` attribute lookup, allocates an intermediate closure + `Env` frame for `d`, allocates a second `Env` frame for `e`, and creates thunks for both arguments before running a single null comparison.

In **C++ Nix**, inlining `if x == null then d else x` cuts **up to 45% of GC allocations** and **67% of `Env` frames and function calls** for the check. In **`iets`**, eliminating the two intermediate `Env` frames avoids permanent arena waste and trims thunk indirections in parallel evaluation.

## Before (slow)

```nix
lib.defaultTo "localhost" cfg.host
```

## After (fast)

```nix
if cfg.host == null then "localhost" else cfg.host
```

## When to ignore / Edge cases

- **Duplicating expensive expressions**: `nixperf` only flags `lib.defaultTo d x` when `x` is a cheap atomic variable or simple static attribute selection (like `cfg.host`). Never manually inline `if (expensiveExpr) == null then d else (expensiveExpr)` without binding `let x = expensiveExpr; in ...`, or Nix will evaluate `expensiveExpr` twice!
- **Partial application**: Curried uses such as `builtins.map (lib.defaultTo "default") xs` are not flagged.
- **Readability in cold paths**: As an `info` rule, the win matters most inside loops or frequently evaluated modules. Suppress individual call sites with `# nixperf: ignore[PERF127]`.

## See also

[PERF068](#perf068), [PERF126](#perf126), [PERF131](#perf131)
