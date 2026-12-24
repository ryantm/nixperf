# PERF124: `lib.stringAsChars` allocates N single-character substrings and thunks {#perf124}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF124` |
| **Slug** | `string-as-chars-char-subst` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF124]` |

## Overview

`lib.stringAsChars f s` calls `lib.stringToCharacters s` (allocating N 1-byte substrings via `genList` + `substring`), maps a pure-Nix lambda `f` over every single character, and joins the resulting list back into a string.

## Why this is slow

For character or substring replacement, native C++ `builtins.replaceStrings` eliminates **95%–99.6% of GC allocations** and **100% of per-character Nix function calls**. For character-class sanitization, `builtins.split` + `builtins.concatStringsSep` runs in C++ regex rather than per-byte Nix callbacks.

## Bad

```nix
lib.stringAsChars (c: if c == "a" then "X" else c) str
```

## Good

```nix
builtins.replaceStrings [ "a" ] [ "X" ] str
```

## How to fix

Replace `lib.stringAsChars` with `builtins.replaceStrings` for literal character/substring substitutions, or `builtins.split` for regex character-class filtering.

## Related

[PERF024](#perf024), [PERF119](#perf119)
