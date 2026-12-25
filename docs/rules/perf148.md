# PERF148: `lib.toLower` / `lib.toUpper` on a static string literal runs 26-entry `replaceStrings` at eval time {#perf148}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF148` |
| **Slug** | `static-to-lower-upper` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF148]` |

## Overview

`lib.toLower` and `lib.toUpper` invoke `builtins.replaceStrings` over 26-character ASCII lookup tables. Calling them on a constant string literal repeats that work on every evaluation.

## Why this is slow

Folding a static string literal directly eliminates **48%–86% of GC allocations**, **50% of thunks**, and **50% of lookups** while preserving Nixpkgs' exact ASCII-only case-folding semantics.

## Bad

```nix
lib.toLower "HELLO_WORLD"
```

## Good

```nix
"hello_world"
```

## How to fix

Run `nixperf lint -fix` or write the already-lowercased/uppercased string literal directly.

## Related

[PERF076](#perf076), [PERF143](#perf143), [PERF146](#perf146)
