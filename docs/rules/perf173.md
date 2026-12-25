# PERF173: `substring`, `replaceStrings`, or `fixedWidthString` on constant string literals computes at eval time {#perf173}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF173` |
| **Slug** | `static-string-primop-fold` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF173]` |

## Overview

Calling `builtins.substring`, `builtins.replaceStrings`, or `lib.fixedWidthString` with constant literal arguments performs string slicing, pattern replacement, or pure-Nix padding at evaluation time for a statically known result.

## Why this is slow

Folding these static calls into string literals eliminates **67%–99% of GC allocations** and **98%–100% of thunks and lookups**.

## Bad

```nix
builtins.replaceStrings [ "a" ] [ "b" ] "banana"
```

## Good

```nix
"bbnbnb"
```

## How to fix

Run `nixperf lint -fix` or write the constant string literal directly.

## Related

[PERF076](#perf076), [PERF143](#perf143), [PERF148](#perf148)
