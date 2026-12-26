# PERF011: Checking empty attrset via `attrNames` allocates all keys {#perf011}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF011` |
| **Slug** | `empty-attrset-via-attrnames` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF011]` |

## Why it hurts

Checking whether an attribute set is empty via `builtins.length (builtins.attrNames s) == 0`, `builtins.attrNames s == [ ]`, or the `builtins.attrValues` equivalents forces the evaluator to materialize an `O(n)` list of every key or value in `s` just to test whether `n == 0`:

- **C++ Nix**: Allocates an `n`-element pointer array plus `n` string `Value` wrappers on the Boehm GC heap, whereas `s == { }` checks `s.attrs->empty()` in `O(1)` with zero allocations.
- **`iets`**: On bump-allocated worker arenas without mid-eval GC, every throwaway `attrNames`/`attrValues` list stays resident in permanent RSS until evaluation ends ([RT031](#rt031)).

Observed across 12 sites in `nixpkgs` (100% sampled precision; all 12 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates an O(n) list of every attribute name just to test emptiness
builtins.length (builtins.attrNames attrs) == 0

builtins.attrNames attrs != [ ]
```

## After (fast)

```nix
# O(1) zero-allocation emptiness check
attrs == { }

attrs != { }
```

## When to ignore / Edge cases

- **Type-checking side effect**: `builtins.attrNames x` throws a type error if `x` is not an attribute set, whereas `x == { }` evaluates to `false` for non-attrset values (like `null` or `[ ]`). Only rely on `attrNames` if you intentionally want a non-attrset to throw — or assert `builtins.isAttrs x` explicitly.
- **Suppressing**: If the type-error behavior is relied upon in a test, suppress with `# nixperf: ignore[PERF011]`.

## See also

[RT031](#rt031), [PERF009](#perf009), [PERF027](#perf027), [PERF234](#perf234)
