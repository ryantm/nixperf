# PERF147: `lib.lists.findFirstIndex` linearly scans a static string list instead of O(log n) attrset indexing {#perf147}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF147` |
| **Slug** | `find-first-index-static-enum` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF147]` |

## Overview

Looking up an enum string's numeric index via `lib.lists.findFirstIndex (x: x == val) default [ "auto" "manual" "off" ]` recursively walks the list in pure Nix on every lookup.

## Why this is slow

Indexing a static `{ auto = 0; manual = 1; off = 2; }` attrset performs an $O(\log n)$ binary search in C++ with zero Nix recursion, eliminating **46%–75% of GC allocations**, **99%–100% of thunks**, and **96% of `Env` frames and Nix function calls**. Guarding with `builtins.isString` preserves identical fallback behavior on non-string values such as `null`.

## Bad

```nix
lib.lists.findFirstIndex (x: x == mode) (-1) [ "auto" "manual" "off" ]
```

## Good

```nix
if builtins.isString mode then { auto = 0; manual = 1; off = 2; }.${mode} or (-1) else (-1)
```

## How to fix

Run `nixperf lint -fix` or replace static-list `findFirstIndex` lookups with a static index attrset.

## Related

[PERF005](#perf005), [PERF086](#perf086), [PERF104](#perf104)
