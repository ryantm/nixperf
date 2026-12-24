# PERF067: Nested `filterAttrs p (filterAttrs q s)` allocates two intermediate attrsets in pure Nix {#perf067}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF067` |
| **Slug** | `filter-attrs-of-filter-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF067]` |

## Overview

Nesting two `lib.filterAttrs` calls back-to-back (`lib.filterAttrs p (lib.filterAttrs q s)`) allocates two intermediate `{ name; value; }` lists and re-sorts bindings via `builtins.listToAttrs` twice in pure Nix.

## Why this is slow

Unlike C++ `builtins.filter`, `lib.filterAttrs` is implemented in pure Nix over `builtins.attrNames` + `builtins.concatMap` + `builtins.listToAttrs`. Fusing two nested `filterAttrs` passes into a single pass (`lib.filterAttrs (k: v: (q k v) && (p k v)) s`) eliminates the intermediate attrset allocation and second re-sort while preserving exact short-circuit evaluation order (`q` runs before `p`).

**Evaluation impact:** Measured across n=50..2000: **20%–26% less GC allocation** and **18%–33% fewer thunks**.

## Bad

```nix
lib.filterAttrs (_: v: v < 100) (lib.filterAttrs (_: v: v > 0) attrs)
```

## Good

```nix
lib.filterAttrs (_: v: (v > 0) && (v < 100)) attrs
```

## How to fix

Fuse the inner predicate `q` and outer predicate `p` with `&&` (`q` first to preserve short-circuit safety). Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF033](#perf033), [PERF043](#perf043), [PERF069](#perf069)
