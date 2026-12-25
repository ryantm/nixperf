# PERF149: Adjacent `lib.optionalAttrs` updates with the same condition allocate extra attrsets {#perf149}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF149` |
| **Slug** | `chained-same-cond-optional-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF149]` |

## Overview

Chaining adjacent `lib.optionalAttrs cond { a = 1; } // lib.optionalAttrs cond { b = 2; }` calls guarded by the same condition `cond` with disjoint static keys evaluates `cond` multiple times, dispatches pure-Nix `optionalAttrs` repeatedly, and performs extra `//` attrset copies.

## Why this is slow

Merging adjacent same-condition disjoint `optionalAttrs` literals into a single `lib.optionalAttrs cond { a = 1; b = 2; }` eliminates **100% of the extra `//` GC allocations**, **25% of thunks**, and **50% of closure `Env` frames and Nix function calls**.

## Bad

```nix
base // lib.optionalAttrs cfg.enable { a = 1; } // lib.optionalAttrs cfg.enable { b = 2; }
```

## Good

```nix
base // lib.optionalAttrs cfg.enable { a = 1; b = 2; }
```

## How to fix

Run `nixperf lint -fix` or combine adjacent disjoint `lib.optionalAttrs` blocks that share the same condition.

## Related

[PERF096](#perf096), [PERF114](#perf114), [PERF145](#perf145)
