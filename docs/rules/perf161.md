# PERF161: Adjacent `lib.optionalString` static literals with the same condition concatenate extra strings {#perf161}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF161` |
| **Slug** | `chained-same-cond-optional-string-lit` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF161]` |

## Overview

Chaining adjacent `lib.optionalString cond "a" + lib.optionalString cond "b"` calls guarded by the same condition `cond` evaluates `cond` repeatedly, invokes pure-Nix `optionalString` multiple times, and concatenates intermediate strings with `+`.

## Why this is slow

Merging adjacent same-condition static `lib.optionalString` literals into a single `lib.optionalString cond "ab"` eliminates **26%–63% of GC allocations**, **38%–40% of `Env` frames and Nix calls**, and **49%–50% of lookups** with zero extra thunks.

## Bad

```nix
lib.optionalString cfg.enable "a\n" + lib.optionalString cfg.enable "b\n"
```

## Good

```nix
lib.optionalString cfg.enable "a\nb\n"
```

## How to fix

Run `nixperf lint -fix` or merge adjacent same-condition static `lib.optionalString` literals.

## Related

[PERF105](#perf105), [PERF149](#perf149), [PERF155](#perf155)
