# PERF164: `lib.hasSuffix "lit" s` inside a traversal loop allocates curried closures per element {#perf164}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF164` |
| **Slug** | `lib-has-suffix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF164]` |

## Why it hurts

`lib.hasSuffix suffix str` is a curried pure-Nix function that computes `builtins.stringLength` on both `suffix` and `str`, subtracts lengths, and slices `str` with `builtins.substring` on every invocation. Inside a traversal loop (`map`, `filter`, `foldl'`, `mapAttrs`, etc. — 19 hits across `nixpkgs`) with a static ASCII suffix literal, every single element pays a `lib` attribute lookup, two curried `Env` frames, repeated `stringLength` calls on the constant suffix, and pure-Nix thunk allocations.

Replacing it with native C++ `builtins.match ".*<escaped>" s != null` executes the entire suffix check in C++ with zero pure-Nix closures. In **C++ Nix**, this eliminates **69%–97% of GC allocations**, **99.9%–100% of thunks**, **80% of `Env` frames**, and **67% of Nix function calls**. In **`iets`**, eliminating per-element curried closures keeps bump-allocated worker arenas compact across large directory or package traversals.

## Before (slow)

```nix
builtins.map (s: if lib.hasSuffix ".nix" s then s else "") xs
```

## After (fast)

```nix
builtins.map (s: if builtins.match ".*\\.nix" s != null then s else "") xs
```

## When to ignore / Edge cases

- **Newlines in `s`**: Nix's `builtins.match` compiles POSIX Extended Regular Expressions **without `REG_NEWLINE`**, so `.` matches `\n` as well — `builtins.match ".*\\.nix" s != null` therefore matches multi-line strings identically to `lib.hasSuffix ".nix" s`.
- **Escaping special characters**: Regex metacharacters (`.`, `*`, `+`, `?`, `[`, `]`, `(`, `)`, `{`, `}`, `^`, `$`, `|`, `\`) must be escaped once for the regex *after* unescaping Nix string literals (for instance, matching a literal quote `"\""` uses `".*\""`, not double-escaped backslashes). `nixperf` restricts this rule to non-empty plain ASCII suffixes.
- **Non-string inputs**: `builtins.match` strictly requires a string; if `s` may be a path or derivation, coerce it with `"${s}"`.
- **Point-free callbacks**: `builtins.filter (s: lib.hasSuffix ".nix" s) xs` is eta-reduced to `builtins.filter (lib.hasSuffix ".nix") xs` by [PERF094](#perf094) without overlapping `PERF164`.
- Suppress specific cases with `# nixperf: ignore[PERF164]`.

## See also

[PERF094](#perf094), [PERF141](#perf141), [PERF159](#perf159), [PERF165](#perf165)
