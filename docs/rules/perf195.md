# PERF195 — `lib.matchAttrs` with a shallow literal pattern {#perf195}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF195` |
| **Slug** | `match-attrs-shallow-literal` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF195]` |

## Why it hurts

In Nixpkgs, `lib.matchAttrs pattern attrs` recursively checks every key in `pattern` using pure-Nix `builtins.attrNames`, `builtins.all`, dynamic attribute lookups, and `builtins.isAttrs` checks on each key. When `pattern` is a small shallow literal attrset of 1–6 constant non-attrset values (strings, booleans, ints, `null`), calling `lib.matchAttrs` allocates the pattern attrset, materializes its `attrNames` list, and dispatches pure-Nix recursive closures on every call — especially expensive inside `builtins.filter` or `builtins.any`.

- **C++ Nix**: Native short-circuiting `s ? k1 && s.k1 == v1 && s ? k2 && s.k2 == v2` runs directly in C++ with zero pattern attrset allocation, zero `attrNames` list, and zero pure-Nix recursion, cutting **92%–99.5% of GC allocations**, **99.9%–100% of thunks**, **80%–84% of `Env` frames and Nix calls**, and **67%–68% of lookups**.
- **`iets`**: Compiles directly to flat has-attr/select/compare IR operations with no dead pattern attrsets or closure frames left in bump-allocated worker arenas.

## Before (slow)

```nix
builtins.filter
  (s: lib.matchAttrs { system = "x86_64-linux"; broken = false; } s)
  items
```

## After (fast)

```nix
builtins.filter
  (s: s ? system && s.system == "x86_64-linux" && s ? broken && s.broken == false)
  items
```

## When to ignore / Edge cases

- **Complex target expression**: `PERF195` only flags when `s` is a pure identifier or simple attribute selection so repeating `s` across `&&` clauses never recomputes a function call. If the target is an expensive expression `f x`, bind `let s = f x; in s ? a && s.a == 1`.
- **Deep/nested patterns**: When `pattern` contains nested attrsets (e.g., `{ meta = { broken = false; }; }`), `lib.matchAttrs` performs recursive structural matching rather than exact `==` on the nested attrset; `PERF195` intentionally skips nested attrset patterns.
- **Non-attrset targets**: Both `s ? k` and `lib.matchAttrs { k = v; } s` return `false` if `s` is not an attrset (note: `lib.matchAttrs { } nonAttrset` returns `true`, whereas `PERF195` requires 1..6 keys). Suppress with `# nixperf: ignore[PERF195]`.

## See also

[PERF045](#perf045), [PERF185](#perf185), [RT008](#rt008), [RT016](#rt016)
