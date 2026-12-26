# PERF124: `lib.stringAsChars` allocates N single-character substrings and thunks {#perf124}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF124` |
| **Slug** | `string-as-chars-char-subst` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF124]` |

## Why it hurts

`lib.stringAsChars f s` is implemented in pure Nix as `concatStrings (map f (stringToCharacters s))`, where `stringToCharacters` builds an N-element list via `builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s)`. For a string of length N, this allocates N heap-backed 1-byte strings, N `substring` thunks, N `Env` frames and Nix lambda calls to `f`, and an intermediate list before re-concatenating everything back into a single string.

In **C++ Nix**, this produces **95%–99.6% extra Boehm GC allocations** and **100% avoidable Nix function calls** compared to native C++ string primitives. In **`iets`**, worker arenas are bump-allocated with no mid-evaluation garbage collection, so every discarded 1-byte string, thunk, and intermediate list remains resident in memory for the lifetime of the evaluation.

## Before (slow)

```nix
# Character-by-character replacement in pure Nix
lib.stringAsChars (c: if c == "a" then "X" else c) str
```

## After (fast)

```nix
# Native C++ single-pass replacement (zero per-character Nix thunks)
builtins.replaceStrings [ "a" ] [ "X" ] str
```

For character-class filtering or sanitization, tokenize with C++ regex `builtins.split` and rejoin with `builtins.concatStringsSep` instead of branching per byte in Nix:

```nix
builtins.concatStringsSep "" (builtins.filter builtins.isString (builtins.split "[^a-zA-Z0-9_-]+" str))
```

## When to ignore / Edge cases

- **Complex per-character logic** that cannot be expressed as fixed `replaceStrings` tables or POSIX ERE patterns (for example, stateful escaping or lookup tables indexed by arbitrary bytes) may legitimately need `lib.stringAsChars` on short inputs.
- **Unicode / multi-byte UTF-8**: `lib.stringAsChars` slices by byte offset (`builtins.substring i 1`), splitting multi-byte UTF-8 code points; `builtins.replaceStrings` matches whole byte sequences safely, which can differ if you intentionally operate on raw bytes.
- Suppress intentional occurrences on tiny strings with `# nixperf: ignore[PERF124]`.

## See also

[PERF024](#perf024), [PERF119](#perf119), [PERF146](#perf146)
