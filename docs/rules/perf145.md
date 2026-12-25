# PERF145: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` with constant `true`/`false` {#perf145}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF145` |
| **Slug** | `optional-const-bool` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF145]` |

## Overview

Calling `lib.optional`, `lib.optionals`, `lib.optionalAttrs`, or `lib.optionalString` with a literal `true` or `false` condition allocates curried pure-Nix closures and thunks for a constant result.

## Why this is slow

Folding constant `false` calls to `[ ]` / `{ }` / `""` and constant `true` calls to `[ x ]` / `x` eliminates **up to 55% of GC allocations**, **96%–99.9% of thunks**, and **67% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.optionalAttrs false { default = mkTester; }
lib.optionalString true "enabled"
```

## Good

```nix
{ }
"enabled"
```

## How to fix

Run `nixperf lint -fix` or simplify the constant conditional expression directly.

## Related

[PERF068](#perf068), [PERF114](#perf114)
