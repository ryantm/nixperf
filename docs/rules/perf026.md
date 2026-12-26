# PERF026: Pure-Nix lazy `foldl` allocates an O(n) thunk chain {#perf026}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF026` |
| **Slug** | `lazy-foldl` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF026]` |

## Why it hurts

Unlike native `builtins.foldl'`, `lib.foldl` (and legacy `lib.fold`, an alias for `lib.foldr`) is implemented in pure Nix using recursive indexing and never forces the accumulator between steps. Evaluating `lib.foldl op init xs` constructs `n` nested application thunks `op (op (... (op init x_0) ...) x_{n-2}) x_{n-1}` before forcing from the outside in:

- **C++ Nix**: Allocates `O(n)` closure environments and thunks on the Boehm GC heap ([RT009](#rt009)) and unwinds `O(n)` stack frames on force ([RT019](#rt019)), risking stack overflow on large lists while paying pure-Nix function dispatch on every element.
- **`iets`**: Builds a deep serial chain of `n` dependent thunks in worker bump arenas instead of executing a tight native strict loop in `O(1)` stack.

Observed across 12 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Pure-Nix lazy left fold: builds an O(n) thunk chain before forcing
lib.foldl (acc: x: acc + x) 0 xs
```

## After (fast)

```nix
# Native strict left fold: evaluates `acc` eagerly at each step in O(1) stack
builtins.foldl' (acc: x: acc + x) 0 xs
```

## When to ignore / Edge cases

- **Intentional lazy accumulator discarding**: Certain functions — such as `lib.attrsets.updateManyAttrsByPath` — deliberately use lazy `lib.foldl` so an earlier update thunk is never forced if a later update overwrites that path without reading `old`. Switching to `builtins.foldl'` would force those intermediate thunks (potentially breaking laziness or triggering infinite recursion on self-referential attrsets).
- **Non-strict / infinite-like attrset thunks**: Keep `lib.foldl` (and suppress with `# nixperf: ignore[PERF026]`) when `op` intentionally avoids forcing `acc` on some branches.

## See also

[RT009](#rt009), [RT019](#rt019), [PERF013](#perf013), [PERF028](#perf028)
