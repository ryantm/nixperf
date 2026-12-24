# PERF006: Testing emptiness via `filter` instead of short-circuiting `builtins.any` {#perf006}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF006` |
| **Slug** | `length-filter-check` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF006]` |

## Overview

Checking `builtins.length (builtins.filter pred xs) == 0` (or `> 0`, `!= 0`, `filter pred xs == []`) evaluates `pred` on every element and allocates a filtered list.

## Why this is slow

`builtins.filter` must test every element of `xs` and allocate a new list of matching elements before `length` or `== []` can inspect it. `builtins.any` stops immediately on the first matching element and allocates no list.

**Evaluation impact:** Unnecessary O(n) predicate evaluations and intermediate list allocations instead of O(1) best-case short-circuiting.

## Bad

```nix
builtins.length (builtins.filter (x: x > 10) xs) > 0
```

## Good

```nix
builtins.any (x: x > 10) xs
```

## How to fix

Replace `length (filter pred xs) > 0` / `!= 0` / `filter pred xs != []` with `builtins.any pred xs`, and `== 0` / `== []` with `!(builtins.any pred xs)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

None for pure boolean predicates; note that `builtins.any` will not force elements after the first match, which is strictly lazier.

## Related

[PERF007](#perf007), [PERF028](#perf028)
