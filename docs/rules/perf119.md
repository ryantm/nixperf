# PERF119: `lib.replaceString` wraps `builtins.replaceStrings` in a pure-Nix curried closure {#perf119}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF119` |
| **Slug** | `lib-replace-string-over-builtins` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF119]` |

## Overview

`lib.replaceString` is defined in pure Nix as `from: to: builtins.replaceStrings [ from ] [ to ]`. Every call allocates curried closure `Env` frames and two singleton lists, and chaining multiple `lib.replaceString` calls allocates intermediate strings and re-parses string context on every step.

## Why this is slow

Calling `builtins.replaceStrings` directly reduces GC allocations by **42%–47%** (single call) and **67%–93%** (chained calls), while cutting `Env` frames and function calls by **67%–80%**.

## Bad

```nix
lib.replaceString "b" "B" (lib.replaceString "a" "A" str)
```

## Good

```nix
builtins.replaceStrings [ "a" "b" ] [ "A" "B" ] str
```

## How to fix

Replace `lib.replaceString a b s` with `builtins.replaceStrings [ a ] [ b ] s`, and fuse independent chains into a single `builtins.replaceStrings` call. Run `nixperf lint -fix` to apply automatically.

## Related

[PERF024](#perf024), [PERF124](#perf124)
