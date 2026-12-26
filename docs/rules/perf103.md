# PERF103 — `lib.count pred xs` runs pure-Nix `foldl'` instead of `builtins.length (builtins.filter pred xs)` {#perf103}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF103` (`lib-count-over-length-filter`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF103]` |

## Why it hurts

In Nixpkgs `lib/lists.nix`, `lib.count` is defined in pure Nix as `pred: foldl' (c: x: if pred x then c + 1 else c) 0`. Even though `builtins.foldl'` itself is a native primop, its step function is a two-argument pure-Nix lambda: on every element of `xs`, the evaluator allocates two closure `Env` frames (`c` and `x`), dispatches a Nix lambda call, evaluates `if`, and allocates a boxed integer for `c + 1`.

By contrast, `builtins.filter pred xs` loops in C++ / Rust calling `pred` directly with zero accumulator closures, and `builtins.length` reads the array size in O(1). Across benchmarks, `builtins.length (builtins.filter pred xs)` cuts GC allocations by 51%–77%, thunks by 92%, and closure `Env` frames and function calls by 67% in both C++ Nix and `iets`.

## Before (slow)

```nix
lib.count (x: x.enable) services
```

## After (fast)

```nix
builtins.length (builtins.filter (x: x.enable) services)
```

## When to ignore / Edge cases

- **Only testing `> 0` or `== 0`**: Never count the whole list just to test emptiness—use short-circuiting `builtins.any pred xs` or `!(builtins.any pred xs)` instead (handled by [PERF051](#perf051); `PERF103` skips zero comparisons so [PERF051](#perf051) fires cleanly).
- **Huge lists with very high match ratio on bump-arena evaluators**: `builtins.filter` allocates one temporary pointer array proportional to the number of matches; on millions of matches in `iets`, that filtered array sits in the bump arena, though it is still dramatically smaller than N closure `Env` frames + boxed ints from `lib.count`.
- Suppress with `# nixperf: ignore[PERF103]`.

## See also

[PERF006](#perf006), [PERF051](#perf051), [RT009](#rt009), [RT016](#rt016)
