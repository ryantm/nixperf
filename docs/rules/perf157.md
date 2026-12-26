# PERF157: `lib.min` / `lib.max` inside a traversal loop allocates curried closures per element {#perf157}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF157` |
| **Slug** | `lib-min-max-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF157]` |

## Why it hurts

`lib.min` (`x: y: if x < y then x else y`) and `lib.max` (`x: y: if x > y then x else y`) are curried two-argument pure-Nix functions. Calling them inside a traversal loop (`foldl'`, `map`, `filter`, `genList`, etc.) looks up `min`/`max` on `lib`, allocates two curried closure `Env` frames, builds argument thunks, and dispatches two Nix calls on **every single element** just to run one native comparison.

Inlining `if a > b then a else b` (or `<` for `min`) inside the loop callback eliminates **21%–96% of GC allocations**, **12%–85% of thunks**, and **67% of `Env` frames and Nix function calls** in **C++ Nix**. In **`iets`**, eliminating the two per-element `Env` frames avoids permanent bump-arena growth proportional to list length.

## Before (slow)

```nix
highest = builtins.foldl' (acc: x: lib.max acc x) 0 xs;
```

## After (fast)

```nix
highest = builtins.foldl' (acc: x: if acc > x then acc else x) 0 xs;
```

## When to ignore / Edge cases

- **Never duplicate expensive operands**: `nixperf` only flags `lib.min`/`lib.max` when both operands are cheap atomic variables or simple static selections (such as `acc` and `x.priority`). If either operand is a complex expression (e.g., `lib.max (compute x) acc`), bind it in a `let` first rather than repeating it in `if ... then ... else ...`.
- **Outside loops & higher-order usage**: One-off calls outside traversal loops and unapplied `builtins.foldl' lib.max 0 xs` are not flagged by `PERF157`.
- **Readability in cold loops**: As an `info` rule, suppress with `# nixperf: ignore[PERF157]` in tiny or non-hot loops if you prefer the named helper.

## See also

[PERF068](#perf068), [PERF115](#perf115), [PERF127](#perf127)
