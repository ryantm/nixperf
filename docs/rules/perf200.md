# PERF200 — Collection combinator on literal empty `[ ]` or `{ }` {#perf200}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF200` |
| **Slug** | `empty-collection-combinator` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF200]` |

## Why it hurts

Calling traversal combinators — `lib.genAttrs`, `lib.filterAttrs`, `lib.mapAttrsToList`, `lib.mapAttrs'`, `lib.concatMapAttrs`, `lib.concatMapStrings`, `lib.concatMapStringsSep`, `builtins.foldl'`, `lib.foldr`, `builtins.concatMap`, `builtins.filter`, `builtins.any`, or `builtins.all` — on a literal empty list `[ ]` or empty attrset `{ }` allocates the callback closure, empty container, curried pure-Nix helper `Env` frames, and intermediate thunks only to return a compile-time constant (`{ }`, `[ ]`, `""`, `false`, `true`, or `init`).

- **C++ Nix**: Folding directly to the constant result eliminates **81%–97% of GC allocations**, **99.8%–100% of thunks**, and **67%–100% of `Env` frames and Nix calls**.
- **`iets`**: Avoids allocating dead callback closures and pure-Nix helper thunks in bump-allocated worker arenas.

## Before (slow)

```nix
{
  filtered = lib.filterAttrs (k: v: v != null) { };
  names = lib.mapAttrsToList (k: v: k) { };
  hasMatch = builtins.any (x: x > 0) [ ];
  folded = builtins.foldl' (acc: x: acc + x) 0 [ ];
}
```

## After (fast)

```nix
{
  filtered = { };
  names = [ ];
  hasMatch = false;
  folded = 0;
}
```

## When to ignore / Edge cases

- **Strictness subtlety on `foldl'`**: `builtins.foldl' f init [ ]` evaluates `init` to WHNF immediately (so `builtins.foldl' f (throw "err") [ ]` throws when forced, just as bare `init` does when forced, whereas `lib.foldl'` has an extra wrapper check). If `init` is a throwing expression in a unit test checking strictness, verify behavior before simplifying.
- **Unit tests**: In Nixpkgs, the 2 occurrences of `PERF200` are in `lib/tests/misc.nix` unit-testing `foldl'` on `[ ]`. Always suppress with `# nixperf: ignore[PERF200]` in library test suites.
- **Template placeholders**: If an empty `[ ]` or `{ }` is a scaffold awaiting future entries, keeping the combinator temporarily with `# nixperf: ignore[PERF200]` is harmless in cold code.

## See also

[PERF167](#perf167), [PERF182](#perf182), [PERF190](#perf190), [PERF192](#perf192), [PERF198](#perf198)
