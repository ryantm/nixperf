# PERF106 — Empty `let in expr` allocates an unused zero-slot `Env` frame {#perf106}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF106` (`empty-let-in`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF106]` |

## Why it hurts

Even when a `let ... in expr` block defines zero bindings (often left behind after refactoring or removing dead helpers), C++ Nix (`ExprLet::eval`) still executes `allocEnv(0)`, allocating a heap `Env` frame with `size = 0` linked to the enclosing environment. Worse, a zero-slot `Env` misses C++ Nix's size-1 `env1AllocCache` fast path and incurs a full Boehm GC allocation on every evaluation.

Inside functions or loops, removing empty `let in` wrappers saves 18%–49% of micro-kernel GC allocations and ~33% of `Env` frames in C++ Nix, and eliminates pointless scope frames in `iets`.

## Before (slow)

```nix
builtins.map (x: let in x + 1) items
```

## After (fast)

```nix
builtins.map (x: x + 1) items
```

## When to ignore / Edge cases

- **Comments inside empty `let ... in`**: If an empty `let # TODO ... in expr` contains comments between `let` and `in`, `nixperf lint -fix` leaves it for manual cleanup so comments are never dropped.
- **Operator precedence**: When an empty `let in` appears directly inside a function application or binary operator, wrapping the unwrapped body in parentheses (handled automatically by `-fix`) preserves exact precedence.
- Suppress with `# nixperf: ignore[PERF106]`.

## See also

[PERF019](#perf019), [PERF095](#perf095), [RT016](#rt016)
