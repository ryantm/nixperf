# PERF115: `builtins.foldl'` with `(a: b: a + b)` / `(a: b: a * b)` misses C++ primop fast path {#perf115}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF115` |
| **Slug** | `foldl-lambda-arith-over-builtin` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF115]` |

## Overview

In C++ Nix (`src/libexpr/eval.cc:callFunction`), passing a saturated 2-argument primop (`builtins.add` or `builtins.mul`) directly to `builtins.foldl'` invokes the C++ primop function pointer directly with **zero** closure `Env` allocations.

## Why this is slow

Wrapping `+` or `*` in `(a: b: a + b)` allocates two closure `Env` frames and constructs `ExprConcatStrings` stack locals on every single list element. Replacing with `builtins.add` (when the initial accumulator is numeric) or `builtins.mul` eliminates **100% of per-element `Env` frames, Nix function calls, and per-step GC allocations**.

## Bad

```nix
builtins.foldl' (a: b: a + b) 0 counts
builtins.foldl' (a: b: a * b) 1 factors
```

## Good

```nix
builtins.foldl' builtins.add 0 counts
builtins.foldl' builtins.mul 1 factors
```

## How to fix

Pass `builtins.add` or `builtins.mul` directly to `builtins.foldl'`. Run `nixperf lint -fix` to apply automatically.

## Related

[PERF013](#perf013), [PERF101](#perf101)
