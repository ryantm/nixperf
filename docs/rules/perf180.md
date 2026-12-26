# PERF180 — `builtins.elem` on a 2–3 element literal list inside a loop {#perf180}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF180` |
| **Slug** | `elem-tiny-literal-list-in-loop` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF180]` |

## Why it hurts

Calling `builtins.elem x [ "a" "b" ]` or `builtins.elem x [ "a" "b" "c" ]` inside a traversal loop (`map`, `filter`, `foldl'`, `mapAttrs`, `filterAttrs`, `genAttrs`) does not hoist the literal list in Nix: on every single loop iteration, the evaluator allocates a fresh 2- or 3-element `Value*` list array, wraps elements as thunks where needed, looks up `builtins.elem`, and dispatches the primop.

- **C++ Nix**: Replacing `builtins.elem x [ a b ]` with short-circuiting native equality `x == a || x == b` eliminates per-iteration list allocations, element thunks, and primop lookups, cutting **36%–86% of GC allocations** and **98%–100% of thunks and lookups**.
- **`iets`**: Eliminates $O(n)$ throwaway 2–3 element list allocations that would otherwise stay permanently resident in bump-allocated worker arenas across the entire loop.

## Before (slow)

```nix
builtins.filter (s: builtins.elem s [ "x86_64-linux" "aarch64-linux" ]) systems
```

## After (fast)

```nix
builtins.filter (s: s == "x86_64-linux" || s == "aarch64-linux") systems
```

## When to ignore / Edge cases

- **Complex needle expressions**: `PERF180` only flags pure identifiers or simple attribute selections (`x`, `pkg.meta.license`) so repeating the needle in `||` clauses never duplicates expensive computation. For an expensive needle `f x`, bind `let y = f x; in y == "a" || y == "b"`.
- **Larger sets (4+ elements)**: For 4 or more constant string keys checked in a loop, hoist a lookup attrset (`let allowed = { a = true; b = true; c = true; d = true; }; in ... allowed ? ${s}`) outside the loop instead ([PERF005](#perf005)).
- **Outside loops**: Outside a loop, a single `builtins.elem` on a tiny literal list is negligible and is not flagged. Suppress with `# nixperf: ignore[PERF180]`.

## See also

[PERF005](#perf005), [PERF036](#perf036), [PERF178](#perf178), [RT014](#rt014)
