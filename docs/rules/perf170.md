# PERF170 — Nested inline-lambda `map` allocates an intermediate list {#perf170}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF170` |
| **Slug** | `nested-inline-map` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF170]` |

## Why it hurts

By functor composition (`map f (map g xs) ≡ map (x: f (g x)) xs`), nesting two `builtins.map` calls builds an entire intermediate `Value*` array of length $n$, allocates $n$ inner thunks, and then traverses that throwaway list a second time to allocate a second list of length $n$ and dispatch $n$ more outer closures.

- **C++ Nix**: Fusing two inline-lambda `builtins.map` calls into a single pass eliminates the intermediate list array and half the closure dispatches, saving **50%–90% of GC allocations** and **50% of thunks, `Env` frames, Nix function calls, and lookups**.
- **`iets` (amplified)**: Because `iets` bump-allocates into worker arenas without mid-eval GC, the intermediate list array and all $n$ intermediate element thunks remain permanently allocated in memory until evaluation finishes ([RT031](#rt031)).

## Before (slow)

```nix
builtins.map (y: y + 1) (builtins.map (x: x * 2) xs)
```

## After (fast)

```nix
builtins.map (x: (x * 2) + 1) xs
```

## When to ignore / Edge cases

- **Multiple uses of the outer parameter**: If `y` appears more than once in the outer body (e.g., `y: y + y`), naively substituting `body2` would evaluate `body2` twice per element; `nixperf` checks usage cardinality and only flags/auto-fixes when `y` is referenced at most once (use `let y = ...; in ...` inside a single `map` if `y` is used multiple times).
- **Named function identifiers (`map f (map g xs)`)**: `PERF170` intentionally skips non-inline function identifiers because introducing a fresh wrapper lambda `(x: f (g x))` can add closure overhead when `f` or `g` is a native C++ primop like `builtins.toString`.
- **Variable capture**: Shadowing or free-variable capture is checked automatically before emitting a fix. Suppress with `# nixperf: ignore[PERF170]`.

## See also

[PERF008](#perf008), [PERF136](#perf136), [PERF171](#perf171), [PERF234](#perf234), [PERF239](#perf239), [RT031](#rt031)
