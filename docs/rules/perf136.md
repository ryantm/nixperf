# PERF136: Nested `filter (x: p) (filter (x: q) xs)` allocates an intermediate list instead of fusing with `&&` {#perf136}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF136` |
| **Slug** | `nested-filter-over-and` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF136]` |

## Overview

Chaining inline-lambda `builtins.filter` calls back-to-back allocates an intermediate filtered list and dispatches two separate closures for every surviving element.

## Why this is slow

Fusing `builtins.filter (x: p) (builtins.filter (x: q) xs)` into a single `builtins.filter (x: q && p) xs` (preserving short-circuit order with the inner predicate first) eliminates the intermediate list and second closure dispatch — saving **33%–52% of GC allocations**, **33% of thunks**, and **44%–50% of `Env` frames and Nix function calls**.

## Bad

```nix
builtins.filter (x: x < 100) (builtins.filter (x: x > 0) xs)
```

## Good

```nix
builtins.filter (x: x > 0 && x < 100) xs
```

## How to fix

Run `nixperf lint -fix` or combine nested inline-lambda `filter` predicates into one `builtins.filter` using `&&` (inner predicate first).

## Related

[PERF067](#perf067), [PERF069](#perf069), [PERF075](#perf075)
