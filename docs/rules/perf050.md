# PERF050: Testing `intersectLists`/`subtractLists` emptiness instead of short-circuiting `builtins.any`/`builtins.all` {#perf050}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF050` |
| **Slug** | `intersect-or-subtract-lists-empty-check` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF050]` |

## Overview

Testing `lib.intersectLists a b == [ ]` / `!= [ ]` or `lib.subtractLists a b == [ ]` / `!= [ ]` allocates and evaluates the full O(n * m) filtered list even when the answer is decided by the very first element.

## Why this is slow

Both `lib.intersectLists` and `lib.subtractLists` run `builtins.filter` over the entire second list, performing `builtins.elem` scans against the first list and allocating a result list of all matches or differences. Using `builtins.any` (for overlap) or `builtins.all` (for subset/emptiness of difference) short-circuits immediately on the first witness and allocates zero intermediate lists.

**Evaluation impact:** Measured across n=5..500: **65%–93% less GC allocation** on early matches/failures (and **5%–81% less** even in worst-case full scans) with **~94% fewer thunks**.

## Bad

```nix
lib.intersectLists hostapdInterfaces wirelessInterfaces != [ ]
lib.subtractLists supportedLocales requestedLocales == [ ]
```

## Good

```nix
builtins.any (x: builtins.elem x hostapdInterfaces) wirelessInterfaces
builtins.all (x: builtins.elem x supportedLocales) requestedLocales
```

## How to fix

- `lib.intersectLists a b != [ ]` → `builtins.any (x: builtins.elem x a) b`
- `lib.intersectLists a b == [ ]` → `!(builtins.any (x: builtins.elem x a) b)`
- `lib.subtractLists a b == [ ]` → `builtins.all (x: builtins.elem x a) b`
- `lib.subtractLists a b != [ ]` → `!(builtins.all (x: builtins.elem x a) b)`

Safe deterministic rewrite via `nixperf lint -fix` (automatically picks a fresh lambda variable to avoid shadowing variables in `a`).

## Related

[PERF006](#perf006), [PERF039](#perf039)
