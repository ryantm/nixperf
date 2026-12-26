# PERF115 — `builtins.foldl'` with `(a: b: a + b)` / `(a: b: a * b)` misses C++ primop fast path {#perf115}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF115` (`foldl-lambda-arith-over-builtin`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF115]` |

## Why it hurts

In C++ Nix (`EvalState::callFunction`), passing a native 2-argument primop (`builtins.add` or `builtins.mul`) directly to `builtins.foldl'` dispatches through the saturated `vPrimOpApp` fast path directly into C++ `prim_add`/`prim_mul` with **zero closure `Env` frame allocations**.

Wrapping `+` or `*` in an inline lambda `(a: b: a + b)` forces C++ Nix to allocate two closure `Env` frames (`a` and `b`), create an intermediate closure value, and evaluate an AST binary expression on every single list element—up to 100% avoidable `Env` allocations, function-call dispatch overhead, and Boehm GC churn in C++ Nix, and permanent per-step closure retention in `iets`'s bump arenas.

## Before (slow)

```nix
builtins.foldl' (acc: x: acc + x) 0 counts
```

## After (fast)

```nix
builtins.foldl' builtins.add 0 counts
```

## When to ignore / Edge cases

- **Overloaded `+` on strings and paths**: In Nix, `+` works on numbers, strings, and paths, whereas `builtins.add` **only** accepts integers and floats (it throws on strings/paths). `PERF115` only flags `+` when the initial accumulator is a numeric literal (`0`, `0.0`, etc.); for string concatenation inside a fold, see [PERF003](#perf003) (`builtins.concatStringsSep`).
- **Unit tests**: Tests specifically verifying `foldl'` with user lambdas (such as `lib/tests/misc.nix` in Nixpkgs) can suppress with `# nixperf: ignore[PERF115]`.

## See also

[PERF003](#perf003), [PERF013](#perf013), [PERF101](#perf101), [PERF118](#perf118), [RT016](#rt016)
