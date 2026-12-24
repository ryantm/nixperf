# PERF043: Nested `filter p (filter q xs)` allocates an intermediate filtered list {#perf043}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF043` |
| **Slug** | `filter-of-filter` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF043]` |

## Overview

Applying `builtins.filter` twice back-to-back allocates an intermediate list and runs two separate passes over the elements.

## Why this is slow

Combining both predicates into a single `builtins.filter (x: q x && p x) xs` traverses `xs` once, allocates only the final matching list, and short-circuits `p x` whenever `q x` is `false`.

**Evaluation impact:** Measured across n=5..500: **28%–38% less GC allocation** and up to **20% fewer thunks**.

## Bad

```nix
builtins.filter (x: x < 10) (builtins.filter (x: x > 0) xs)
```

## Good

```nix
builtins.filter (x: (x > 0) && (x < 10)) xs
```

## How to fix

Fuse into a single `builtins.filter` with the inner predicate first (`q x && p x`) to preserve short-circuit safety. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Always keep the inner predicate `q` on the left of `&&` so `p` is never evaluated on elements that `q` would have rejected (e.g. type/null guards).

## Related

[PERF006](#perf006)
