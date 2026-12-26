# PERF027: Checking list emptiness via `length xs == 0` instead of `xs == []` {#perf027}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF027` |
| **Slug** | `length-empty-list-check` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF027]` |

## Why it hurts

Testing `builtins.length xs == 0` (or `!= 0`, `> 0`, `>= 1`) invokes the `builtins.length` primop, allocates an integer `Value`, and then runs an integer comparison — whereas `xs == [ ]` checks the list's empty tag directly inside the `==` operator:

- **C++ Nix**: Avoids a primop dispatch, thunk application, and integer allocation on every check in hot loops or recursive functions.
- **`iets`**: Emits a direct empty-list comparison in IR without constructing a `length` call frame or intermediate integer value.

Observed across 113 sites in `nixpkgs` (100% sampled precision; advisory `info` severity).

## Before (slow)

```nix
if builtins.length xs == 0 then default else builtins.head xs

if builtins.length xs > 0 then process xs else null
```

## After (fast)

```nix
if xs == [ ] then default else builtins.head xs

if xs != [ ] then process xs else null
```

## When to ignore / Edge cases

- **Type-checking side effect (CRITICAL)**: `builtins.length x == 0` throws a type error if `x` is not a list (e.g., `null` or `{ }`), whereas `x == [ ]` silently evaluates to `false` (and `x != [ ]` silently evaluates to `true`). This is why `PERF027` is intentionally **not** auto-fixed — only rewrite when `xs` is guaranteed to be a list.
- **Suppressing**: If the strict list-type assertion is relied upon, keep `builtins.length` or add an explicit `builtins.isList` check, and suppress with `# nixperf: ignore[PERF027]`.

## See also

[PERF011](#perf011), [PERF006](#perf006)
