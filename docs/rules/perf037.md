# PERF037: `elem`/`any`/`all` over `map` allocates an intermediate list instead of fusing into `builtins.any`/`builtins.all` {#perf037}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF037` |
| **Slug** | `elem-any-all-of-map` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF037]` |

## Overview

Calling `elem target (map f xs)`, `any pred (map f xs)`, or `all pred (map f xs)` allocates an entire mapped list before scanning.

## Why this is slow

`builtins.map f xs` allocates an N-element array of thunks upfront even if `elem`/`any`/`all` finds its answer on element 0. Fusing into `builtins.any (x: f x == target) xs` or `builtins.any (x: pred (f x)) xs` allocates zero intermediate lists and short-circuits immediately.

**Evaluation impact:** Measured across n=5..500: **41%–87% less GC allocation**, **60%–99% fewer thunks**, and up to **46% less CPU** on early matches.

## Bad

```nix
builtins.elem name (builtins.map (e: e.name) networks)
builtins.any (x: x) (builtins.map checkItem items)
```

## Good

```nix
builtins.any (e: e.name == name) networks
builtins.any checkItem items
```

## How to fix

Fuse into `builtins.any` or `builtins.all`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Strictly lazier on elements after the deciding element.

## Related

[PERF006](#perf006), [PERF036](#perf036)
