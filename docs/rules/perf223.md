# PERF223: `any`/`all` over `filter` allocates an intermediate list instead of fusing into short-circuiting `builtins.any`/`builtins.all` {#perf223}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF223` |
| **Slug** | `any-all-of-filter` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF223]` |

## Overview

Calling `builtins.any pred (builtins.filter cond xs)` or `builtins.all pred (builtins.filter cond xs)` evaluates `cond` across all N elements and allocates a filtered list before `any`/`all` can inspect the first element or short-circuit.

## Why this is slow

Fusing `any pred (filter cond xs)` into `builtins.any (x: (cond) && (pred)) xs` and `all pred (filter cond xs)` into `builtins.all (x: !(cond) || (pred)) xs` preserves identical short-circuiting (`pred` is never evaluated when `cond` is false) while avoiding the intermediate filtered list — cutting **50% of thunks** and **33%–96% of function calls and environments**.

## Bad

```nix
builtins.any (x: x > 10) (builtins.filter (x: x > 5) xs)
builtins.all isValid (builtins.filter (x: x.enable) items)
```

## Good

```nix
builtins.any (x: (x > 5) && (x > 10)) xs
builtins.all (x: !(x.enable) || (isValid x)) items
```

## How to fix

Run `nixperf lint -fix` or fuse the filter predicate directly into `builtins.any` / `builtins.all`.

## Related

[PERF037](#perf037), [PERF135](#perf135), [PERF136](#perf136)
