# PERF175: Complementary `optionalAttrs`/`optionals`/`optionalString` pair on `c` and `!c` instead of `if ... then ... else ...` {#perf175}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF175` |
| **Slug** | `complementary-optional-pair` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF175]` |

## Overview

Combining `lib.optionalAttrs c a // lib.optionalAttrs (!c) b`, `lib.optionals c a ++ lib.optionals (!c) b`, or `lib.optionalString c a + lib.optionalString (!c) b` calls two curried pure-Nix helpers, negates `c`, and executes `//`, `++`, or `+` instead of a single native `if c then a else b`.

## Why this is slow

Replacing a complementary `optional*` pair with native `if c then a else b` eliminates **54%–99% of GC allocations**, **100% of thunks**, **80%–81% of `Env` frames and Nix calls**, and **99%–100% of lookups**.

## Bad

```nix
lib.optionalString cond "yes" + lib.optionalString (!cond) "no"
```

## Good

```nix
if cond then "yes" else "no"
```

## How to fix

Run `nixperf lint -fix` or replace the complementary pair with `if ... then ... else ...`.

## Related

[PERF149](#perf149), [PERF155](#perf155), [PERF161](#perf161)
