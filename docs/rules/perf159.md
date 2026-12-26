# PERF159: `lib.hasPrefix "lit" s` inside a traversal loop allocates curried closures per element {#perf159}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF159` |
| **Slug** | `lib-has-prefix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF159]` |

## Why it hurts

`lib.hasPrefix pref str` is a curried pure-Nix function that checks `builtins.isPath`, evaluates `builtins.stringLength pref`, and slices via `builtins.substring 0 (stringLength pref) str == pref`. When `pref` is a static string literal inside a traversal loop (`map`, `filter`, `foldl'`, `mapAttrs`, etc. — 22 hits across `nixpkgs`), every single element pays a `lib` attribute lookup, two curried closure `Env` frames, redundant `stringLength` computation on the constant prefix, and pure-Nix thunk allocations.

Replacing it with native C++ `builtins.substring 0 <len> s == "lit"` computes the prefix slice and equality check directly in C++ with zero pure-Nix closures or `Env` frames. In **C++ Nix**, this eliminates **68%–94% of GC allocations**, **99.9%–100% of thunks**, **75% of `Env` frames**, and **67% of Nix function calls**. In **`iets`**, removing per-element curried `Env` frames keeps bump-allocated worker arenas compact over large package or module lists.

## Before (slow)

```nix
builtins.map (s: if lib.hasPrefix "foo" s then s else "") xs
```

## After (fast)

```nix
builtins.map (s: if builtins.substring 0 3 s == "foo" then s else "") xs
```

## When to ignore / Edge cases

- **Non-string inputs (paths / derivations)**: `lib.hasPrefix` coerces path/derivation-like inputs in some Nixpkgs versions, whereas `builtins.substring` strictly requires a string and throws a type error on a raw path or attrset. If `s` may be a path or derivation, coerce it with `"${s}"` (`builtins.substring 0 3 "${s}" == "foo"`).
- **Escaped characters & byte length**: `<len>` MUST be the evaluated **byte length** of the prefix, not its raw source length (for example, `"\""` has byte length `1`, and multi-byte UTF-8 characters count by UTF-8 bytes).
- **Short strings**: `builtins.substring 0 N s` safely returns the entire string when `stringLength s < N` (never throws out-of-bounds), so `== "foo"` cleanly returns `false`.
- **Point-free callbacks**: `builtins.filter (s: lib.hasPrefix "foo" s) xs` is eta-reduced to `builtins.filter (lib.hasPrefix "foo") xs` by [PERF094](#perf094) without triggering `PERF159`.
- Suppress specific cases with `# nixperf: ignore[PERF159]`.

## See also

[PERF094](#perf094), [PERF111](#perf111), [PERF141](#perf141), [PERF164](#perf164)
