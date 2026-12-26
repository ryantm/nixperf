# PERF224 — `lib.strings.normalizePath` on a constant string or pure-Nix `foldr`/`foldl` on `[ ]` {#perf224}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF224` (`static-normalize-path-and-empty-foldr`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

This rule eliminates two pure-Nix allocation traps on constant inputs:

1. **`lib.strings.normalizePath` on a constant string**: Implemented in pure Nix via `lib.stringToCharacters` and a character-by-character fold, allocating a 1-character string and closure `Env` per byte of input (**94.8% extra GC allocations**, **100% more thunks**, **97.5% more function calls**).
2. **Pure-Nix `lib.foldr` / `lib.foldl` / `lib.fold` on `[ ]`**: Unlike `builtins.foldl'`, these are pure-Nix recursive wrappers that allocate closures and helper thunks before discovering the list is empty (**58.5% extra GC allocations**, **99.9% more thunks**).

Both C++ Nix (Boehm GC churn) and `iets` (non-reclaimed bump-arena bytes) pay for every temporary character string and closure allocated.

## Before (slow)

```nix
{
  cleanPath = lib.strings.normalizePath "/a//b///c/";
  emptySum = lib.foldr (a: b: a + b) 0 [ ];
}
```

## After (fast)

```nix
{
  cleanPath = "/a/b/c/";
  emptySum = 0;
}
```

## When to ignore / Edge cases

- **Laziness preserved**: On `[ ]`, `lib.foldr f init [ ]` and `lib.foldl f init [ ]` immediately return `init` without forcing `init` or `f`, so replacing with `init` preserves exact semantics.
- **Unit tests**: In `nixpkgs`, the sole hit (`lib/tests/misc.nix`) unit-tests `lib.strings.normalizePath`. Suppress in test suites with `# nixperf: ignore[PERF224]`.

## See also

[PERF026](#perf026), [PERF200](#perf200), [PERF208](#perf208), [RT016](#rt016)
