# PERF042 — `concatStrings (intersperse sep xs)` allocates an interleaved list instead of `builtins.concatStringsSep` {#perf042}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF042` (`concat-strings-intersperse`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF042]` |

## Why it hurts

`lib.intersperse sep xs` is implemented in pure Nix using `builtins.genList` with modulo arithmetic to construct an intermediate list of length `2N - 1`, wrapping each element and separator in a thunk before `lib.concatStrings` (`builtins.concatStringsSep ""`) flattens it.

- **C++ Nix:** Allocates `2N - 1` list slots, `2N - 1` `genList` index/callback thunks, and closure `Env` frames on the Boehm GC heap before performing a second pass to measure and concatenate the string buffer. Native `builtins.concatStringsSep sep xs` iterates `xs` once in C++, summing byte lengths and writing directly into a single output buffer.
- **`iets`:** Because `iets` uses bump-allocated per-worker arenas with no mid-eval GC, the entire `2N - 1` interleaved list and its thunks remain permanently resident in arena RSS for the lifetime of the evaluation.

Measured across `n = 5..500`: **65%–84% fewer GC allocations**, **69%–92% fewer thunks**, and **~28% less CPU**. Occurs in `nixpkgs` (e.g., GCC build flag formatting).

## Before (slow)

```nix
lib.concatStrings (lib.intersperse ", " flags)
```

## After (fast)

```nix
builtins.concatStringsSep ", " flags
```

## When to ignore / Edge cases

- **Semantic equivalence:** `builtins.concatStringsSep sep xs` produces identical output for empty (`[]`), singleton (`[ "a" ]`), and multi-element lists, and preserves string context identically.
- **Non-string elements:** Neither `concatStrings` nor `concatStringsSep` coerces arbitrary integers or booleans; elements must be strings or path/derivation values coercible to strings.
- If `lib.intersperse` is intentionally used on a non-string list (not wrapped in `concatStrings`), this rule does not fire. Suppress rare exceptions with `# nixperf: ignore[PERF042]`.

## See also

[PERF003](#perf003), [PERF049](#perf049), [RT023](#rt023), [RT031](#rt031)
