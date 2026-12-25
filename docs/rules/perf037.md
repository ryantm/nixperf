# PERF037: `any`/`all` over `map` allocates an intermediate list instead of fusing into `builtins.any`/`builtins.all` {#perf037}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF037` |
| **Slug** | `elem-any-all-of-map` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF037]` |

## Overview

Calling `any pred (map f xs)` or `all pred (map f xs)` allocates an entire mapped list before scanning. (See [PERF135](#perf135) for `elem target (map f xs)`.)

## Why this is slow

`builtins.map f xs` allocates an N-element array of thunks upfront even if `any`/`all` finds its answer on element 0. Fusing into `builtins.any (x: pred (f x)) xs` or `builtins.all (x: pred (f x)) xs` allocates zero intermediate lists and short-circuits immediately.

**Evaluation impact:** Measured across n=5..500: **41%–87% less GC allocation**, **60%–99% fewer thunks**, and up to **46% less CPU** on early matches.

## Bad

```nix
builtins.any (x: x) (builtins.map checkItem items)
builtins.all isValid (builtins.map (e: e.value) entries)
```

## Good

```nix
builtins.any checkItem items
builtins.all (e: isValid e.value) entries
```

## How to fix

Fuse into `builtins.any` or `builtins.all`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Strictly lazier on elements after the deciding element.

## Related

[PERF006](#perf006), [PERF036](#perf036), [PERF135](#perf135)
