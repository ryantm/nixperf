# PERF003: Quadratic string concatenation inside fold {#perf003}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF003` |
| **Slug** | `quadratic-string-concat` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF003]` |

## Overview

Concatenating strings with `+` or string interpolation inside a fold reallocates and copies the entire growing string on every step.

## Why this is slow

Nix strings are immutable flat buffers plus an optional string-context set. Evaluating `acc + piece` allocates a new string of size `len(acc) + len(piece)`, copies both halves, and merges their string contexts. Repeating this inside a fold takes O(n^2) time and memory.

**Evaluation impact:** O(n^2) string buffer copies and repeated string-context merges.

## Bad

```nix
builtins.foldl' (acc: x: acc + x + "\n") "" lines
```

## Good

```nix
builtins.concatStringsSep "\n" lines
```

## How to fix

Build a list of string segments (e.g. with `builtins.map` or `builtins.filter`) and join once with `builtins.concatStringsSep` (or `lib.concatMapStringsSep`), which computes the total byte length in a single C++ pass.

## Caveats

When replacing per-character folds with `builtins.split` + `builtins.concatStringsSep`, note that `builtins.split` strips string context; use `lib.strings.addContextFrom orig result` if string context must be preserved.

## Related

[PERF024](#perf024), [RT003](#rt003)
