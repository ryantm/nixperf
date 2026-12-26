# PERF148: `lib.toLower` / `lib.toUpper` on a static string literal runs 26-entry `replaceStrings` at eval time {#perf148}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF148` |
| **Slug** | `static-to-lower-upper` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF148]` |

## Why it hurts

Nixpkgs implements `lib.toLower` and `lib.toUpper` in pure Nix by calling `builtins.replaceStrings` with two 26-element character lists (`upperChars` and `lowerChars`). Calling `lib.toLower "HELLO_WORLD"` or `lib.toUpper "debug"` on a constant string literal executes a pure-Nix function lookup and a 26-pattern C++ `replaceStrings` scan on every evaluation to produce a string that is already statically known.

Writing the folded string literal directly eliminates **48%–86% of GC allocations**, **50% of thunks**, and **50% of attribute lookups** in **C++ Nix**. In **`iets`**, folding the constant removes the pure-Nix call frame and newly allocated output string from bump-allocated worker arenas.

## Before (slow)

```nix
envKey = lib.toLower "HELLO_WORLD";
header = lib.toUpper "content-type";
```

## After (fast)

```nix
envKey = "hello_world";
header = "CONTENT-TYPE";
```

## When to ignore / Edge cases

- **ASCII-only case folding**: Nixpkgs' `lib.toLower` and `lib.toUpper` transform only ASCII `A`–`Z` / `a`–`z` and leave non-ASCII UTF-8 characters untouched; `nixperf lint -fix` matches this exact ASCII-only semantics.
- **Unit tests**: Tests specifically asserting `lib.toLower` / `lib.toUpper` behavior should exclude test files or suppress with `# nixperf: ignore[PERF148]`.
- **Nested calls**: Duplicate `lib.toLower (lib.toLower s)` on a dynamic string is handled separately by [PERF150](#perf150).

## See also

[PERF076](#perf076), [PERF143](#perf143), [PERF146](#perf146), [PERF150](#perf150)
