# PERF099: `concatStringsSep`/`concatStrings` on a small literal list allocates a list instead of string interpolation {#perf099}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF099` |
| **Slug** | `concat-strings-sep-empty-literal-list` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF099]` |

## Overview

Calling `builtins.concatStringsSep "" [ e1 e2 ... ]` or `lib.concatStrings [ e1 e2 ... ]` (or `builtins.concatStringsSep sep [ ... ]` inside a traversal loop) on a small 2–8 element literal list allocates a temporary list and dispatches a primop instead of using native Nix string interpolation (`"${e1}${e2}..."`), which uses the exact same `coerceToString` semantics.

## Why this is slow

Benchmarked inside `map` across `n = 500..2000`:
- **-23.8% to -25.9% GC Alloc**
- **-99.9% Thunks** at `n = 2000`

## Bad

```nix
builtins.map (x: builtins.concatStringsSep "" [ "pre-" x "-suf" ]) xs
```

## Good

```nix
builtins.map (x: "pre-${x}-suf") xs
```

## How to fix

Replace small literal `concatStringsSep`/`concatStrings` lists with native string interpolation. Safe deterministic auto-fix via `nixperf lint -fix`.

## Related

[PERF042](#perf042), [PERF049](#perf049)
