# PERF075: `filter (x: x != null) (map (x: if cond then expr else null) xs)` allocates null sentinels before filtering {#perf075}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF075` |
| **Slug** | `filter-nonnull-of-map-if` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF075]` |

## Overview

Using `map (x: if cond then expr else null) xs` followed by `filter (x: x != null)` allocates an N-element intermediate list populated with `null` sentinels just to immediately discard them.

## Why this is slow

Mapping every element to `expr` or `null` allocates a full N-element intermediate list before `builtins.filter` runs a second pass to remove all `null` entries. Filtering first with `builtins.filter (x: cond) xs` eliminates the sentinel allocation completely (and avoids the `map` pass altogether when `expr` is `x`).

**Evaluation impact:** Measured across n=5..2000: **29%–40% less GC allocation** for identity projections and **13%–19% less GC allocation** when mapping non-null expressions.

## Bad

```nix
builtins.filter (x: x != null) (builtins.map (x: if x > 0 then x else null) xs)
builtins.filter (x: x != null) (builtins.map (x: if x.ok then x.name else null) xs)
```

## Good

```nix
builtins.filter (x: x > 0) xs
builtins.map (x: x.name) (builtins.filter (x: x.ok) xs)
```

## How to fix

Filter before mapping. Safe deterministic rewrite via `nixperf lint -fix` when the kept branch is provably non-null.

## Caveats

If `expr` itself can evaluate to `null` even when `cond` is `true`, removing `x != null` would retain those `null` results. `nixperf` only marks the rewrite safe when `expr` cannot be `null`.

## Related

[PERF043](#perf043), [PERF048](#perf048)
