# PERF221: `lib.strings.sanitizeDerivationName` on a constant string literal runs regex splitting at eval time {#perf221}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF221` |
| **Slug** | `static-sanitize-derivation-name` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF221]` |

## Overview

Calling `lib.strings.sanitizeDerivationName` on a constant ASCII string literal executes `builtins.match`, `builtins.split`, `concatMapStrings`, and a 6-stage `lib.pipe` pipeline on every evaluation.

## Why this is slow

The pure-Nix regex pipeline allocates intermediate lists, closures, and thunks even when the input is a constant string literal — causing **up to 92% extra GC allocations**, **100% more thunks**, and **95.8% more function calls**.

## Bad

```nix
lib.strings.sanitizeDerivationName "my pkg+1.0"
```

## Good

```nix
"my-pkg+1.0"
```

## How to fix

Run `nixperf lint -fix` or replace with the precomputed sanitized string literal.

## Related

[PERF204](#perf204), [PERF220](#perf220)
