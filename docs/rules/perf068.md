# PERF068 — `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` inside traversal loop adds curried closure churn {#perf068}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF068` (`optional-helper-in-loop`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF068]` |

## Why it hurts

`lib.optional`, `lib.optionals`, `lib.optionalAttrs`, and `lib.optionalString` are 2-argument curried pure-Nix wrappers around `if cond then val else empty`. In real `nixperf profile` traces of NixOS and Home Manager evaluations, `lib.optionalAttrs` and `lib.optionals` routinely rank among the top most-invoked functions in the entire evaluator (tens of thousands of calls per eval).

- **C++ Nix:** Inside `map`, `filter`, `concatMap`, `foldl'`, `mapAttrs`, `mapAttrsToList`, `genList`, or `genAttrs`, each call resolves `lib.optional*`, allocates two curried application thunks and closure `Env` frames on the Boehm GC heap, and forces `cond` through a function boundary. Native `if cond then ... else ...` compiles to a single `ExprIf` AST node with zero function calls or `Env` allocations.
- **`iets`:** Eliminates `2N` curried closure frames and dispatch thunks per loop from bump-allocated worker arenas, reducing both IR call overhead and permanent RSS.

Measured across `n = 5..2000`: **30%–95% fewer GC allocations** and **50%–93% fewer thunks**. Very widespread — appears **210 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  attrs = builtins.map (x: lib.optionalAttrs x.enable { name = x.name; }) items;
  pkgs = builtins.concatMap (x: lib.optionals x.enable [ x.pkg ]) items;
}
```

## After (fast)

```nix
{
  attrs = builtins.map (x: if x.enable then { name = x.name; } else { }) items;
  pkgs = builtins.concatMap (x: if x.enable then [ x.pkg ] else [ ]) items;
}
```

## When to ignore / Edge cases

- **Semantic equivalence:** Because Nix is lazy, both `lib.optionalAttrs cond expr` and `if cond then expr else { }` evaluate `expr` only when `cond` is `true` — identical laziness and error behavior.
- **Outer / cold call sites:** Outside traversal loops (e.g., top-level `buildInputs = [ a ] ++ lib.optionals stdenv.hostPlatform.isLinux [ b ];`), this rule intentionally does **not** fire because one-shot calls are negligible and idiomatic.
- **Readability in cold loops:** Marked `info`; if a loop always runs over 2–3 elements and you prefer `lib.optional*` for readability, suppress with `# nixperf: ignore[PERF068]`.

## See also

[PERF048](#perf048), [PERF057](#perf057), [PERF112](#perf112), [RT016](#rt016)
