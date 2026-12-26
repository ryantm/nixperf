# PERF039: `subtractLists`/`intersectLists` with `attrNames s` scans linearly in O(n * m) instead of O(n log m) `hasAttr` {#perf039}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF039` |
| **Slug** | `subtract-or-intersect-lists-attr-names` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF039]` |

## Why it hurts

In Nixpkgs, `lib.subtractLists e xs` is `builtins.filter (x: !(builtins.elem x e)) xs` and `lib.intersectLists e xs` is `builtins.filter (x: builtins.elem x e) xs`. Passing `builtins.attrNames s` as `e` materializes all `m` keys of `s` into a list and then linearly scans all `m` keys for every element of `xs` (`O(n * m)`):

- **C++ Nix**: Measured across `n = 5..500`, switching to `builtins.filter` + `builtins.hasAttr x s` cuts **51%–73% thunks**, **8%–20% GC allocations**, and **13%–31% CPU**, improving asymptotic scaling from `O(n * m)` to `O(n log m)` ([RT014](#rt014)).
- **`iets`**: Eliminates both the `O(n * m)` linear scan and the throwaway `attrNames` key list from worker bump arenas.

Observed across 10 sites in `nixpkgs` (100% sampled precision; all 10 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates all keys of `allowed` and scans linearly for every item: O(n * m)
lib.subtractLists (builtins.attrNames allowed) items

lib.intersectLists (builtins.attrNames allowed) items
```

## After (fast)

```nix
# O(n log m) binary search directly on `allowed` with full polymorphic safety
builtins.filter (x: !(builtins.isString x && builtins.hasAttr x allowed)) items

builtins.filter (x: builtins.isString x && builtins.hasAttr x allowed) items
```

## When to ignore / Edge cases

- **Polymorphic lists**: Guarding with `builtins.isString x && builtins.hasAttr x allowed` preserves exact `elem` behavior even if `items` contains non-strings (integers, nulls, attrsets) without throwing a type error. If `items` is guaranteed to contain only strings, `builtins.hasAttr x allowed` alone is even cleaner.
- **Argument order**: `lib.subtractLists e xs` removes elements of `e` from `xs` (so `e` is the first argument, `xs` is the second). Double-check which argument is `attrNames s` if refactoring manually; suppress edge cases with `# nixperf: ignore[PERF039]`.

## See also

[RT014](#rt014), [PERF005](#perf005), [PERF009](#perf009), [PERF032](#perf032), [PERF050](#perf050)
