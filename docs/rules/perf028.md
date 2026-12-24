# PERF028: `foldl'` with `||`/`&&` evaluates all elements instead of short-circuiting {#perf028}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF028` |
| **Slug** | `foldl-boolean-or-and` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF028]` |

## Overview

Using `foldl'` (or `foldr`) with `||`/`lib.or` or `&&`/`lib.and` steps through every list element even after the boolean result is decided.

## Why this is slow

Because `builtins.foldl'` runs the reducer over every element in the list, `foldl' (acc: x: acc || pred x) false xs` continues invoking the Nix lambda on all remaining elements after the first `true`. Native C++ `builtins.any` and `builtins.all` terminate immediately on the first `true`/`false`.

**Evaluation impact:** Wasted O(n) function calls and allocations instead of O(1) best-case short-circuiting.

## Bad

```nix
builtins.foldl' (acc: x: acc || x.enabled) false items
```

## Good

```nix
builtins.any (x: x.enabled) items
```

## How to fix

Replace `||`/`lib."or"` folds with `builtins.any`, and `&&`/`lib.and` folds with `builtins.all`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Because `builtins.any`/`builtins.all` short-circuit, elements after the deciding element are not forced (unlike `foldl'` which forces the accumulator at every step).

## Related

[PERF006](#perf006)
