# PERF127: `lib.defaultTo` wraps a null check in a curried pure-Nix closure {#perf127}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF127` |
| **Slug** | `lib-default-to-over-if` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF127]` |

## Overview

`lib.defaultTo d x` is implemented in pure Nix as a curried two-argument function `d: e: if e == null then d else e`.

## Why this is slow

Each call allocates two `Env` frames and performs two Nix function applications just to evaluate `if x == null then d else x`. When `x` is a simple variable or static attribute selection (a memoized thunk), inlining cuts **up to 45% of GC allocations** and **67% of `Env` frames and function calls**.

## Bad

```nix
lib.defaultTo "localhost" cfg.host
```

## Good

```nix
if cfg.host == null then "localhost" else cfg.host
```

## How to fix

Run `nixperf lint -fix` or replace `lib.defaultTo d x` with `if x == null then d else x` whenever `x` is a variable or static attribute path.

## Related

[PERF068](#perf068), [PERF126](#perf126), [PERF131](#perf131)
