# PERF048: `concatMap` returning singleton/optional lists instead of `builtins.map` or `builtins.filter` {#perf048}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF048` |
| **Slug** | `concat-map-singleton-or-filter` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF048]` |

## Overview

Using `builtins.concatMap` / `lib.concatMap` when the callback always produces a 1-element list (`x: [ expr ]`), a conditional singleton (`x: if cond then [ x ] else [ ]`), or `lib.optional cond ...` allocates N temporary tiny lists and flattens them where `builtins.map` or `builtins.filter` works directly.

## Why this is slow

- `concatMap (x: [ expr ]) xs` allocates N 1-element list arrays, copies all N pointers into a flattened result array, and creates extra thunks compared to `builtins.map (x: expr) xs`.
- `concatMap (x: if cond then [ x ] else [ ]) xs` allocates empty/singleton lists on every item instead of native `builtins.filter`.
- `concatMap (x: lib.optional cond val) xs` additionally calls the pure-Nix curried `lib.optional` helper on every element before allocating and flattening temporary lists.

**Evaluation impact:** Measured across n=5..2000:

- `concatMap (x: [ expr ])`: **10%–50% less GC allocation** and **71%–99.9% fewer thunks**.
- `concatMap (x: lib.optional cond x)`: **36%–96% less GC allocation** and **50%–85% fewer thunks**.
- `concatMap (x: lib.optional cond expr)`: **31%–94% less GC allocation** and **67%–84% fewer thunks**.

## Bad

```nix
builtins.concatMap (x: [ (x + 1) ]) xs
builtins.concatMap (x: if x > 0 then [ x ] else [ ]) xs
builtins.concatMap (x: lib.optional (x > 0) x) xs
builtins.concatMap (x: lib.optional (x > 0) (x + 1)) xs
```

## Good

```nix
builtins.map (x: x + 1) xs
builtins.filter (x: x > 0) xs
builtins.filter (x: x > 0) xs
builtins.map (x: x + 1) (builtins.filter (x: x > 0) xs)
```

## How to fix

Replace singleton-list `concatMap` with `builtins.map`, conditional-identity `concatMap` with `builtins.filter`, and `concatMap (x: lib.optional cond expr)` with `builtins.map (x: expr) (builtins.filter (x: cond) xs)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

In `builtins.map (x: expr) (builtins.filter (x: cond) xs)`, `expr` is still evaluated only for elements where `cond` is `true`, preserving lazy error behavior identically to `lib.optional`.

## Related

[PERF008](#perf008), [PERF023](#perf023)
