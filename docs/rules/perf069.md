# PERF069: Redundant 0–1 stage `lib.pipe` or fusable adjacent stages inside `lib.pipe` {#perf069}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF069` |
| **Slug** | `redundant-or-fusable-pipe` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF069]` |

## Overview

`lib.pipe` is implemented in pure Nix as `builtins.foldl' (x: f: f x)`. Using `lib.pipe` with 0 or 1 stages (`lib.pipe x [ ]`, `lib.pipe x [ f ]`) pays unnecessary list + `foldl'` overhead, and adjacent stages inside a pipeline often hide fusable patterns that allocate intermediate lists or attribute sets:

- `(filter p) (filter q)` → fused single `builtins.filter`
- `(filterAttrs p) (filterAttrs q)` → fused single `lib.filterAttrs`
- `unique (filter p)` → filter first before O(n^2) `unique`
- `(sort cmp) reverseList` → inverted comparator directly
- `(mapAttrs (_: v: body)) attrValues` → `builtins.attrValues` + `builtins.map`
- `(map f) flatten` (for 1-level-list functions) → `builtins.concatMap`

## Why this is slow

Each unnecessary stage inside `lib.pipe` allocates an intermediate collection and dispatches extra thunks. Unwrapping 0–1 stage `lib.pipe` calls saves **30%–98% GC allocations** and **71%–99.9% thunks**; fusing adjacent `filter` / `filterAttrs` / `sort + reverseList` / `unique + filter` stages saves **15%–48% GC allocations** and eliminates throwaway structures.

## Bad

```nix
lib.pipe xs [
  (builtins.filter (x: x > 0))
  (builtins.filter (x: x < 100))
]

lib.pipe x [ f ]
```

## Good

```nix
lib.pipe xs [
  (builtins.filter (x: (x > 0) && (x < 100)))
]

f x
```

## How to fix

Unwrap 0–1 stage `lib.pipe` calls directly and fuse adjacent stages in-place. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF023](#perf023), [PERF030](#perf030), [PERF043](#perf043), [PERF052](#perf052), [PERF060](#perf060), [PERF067](#perf067)
