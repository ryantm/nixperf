# PERF050 — Testing `intersectLists`/`subtractLists` emptiness instead of short-circuiting `builtins.any`/`builtins.all` {#perf050}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF050` (`intersect-or-subtract-lists-empty-check`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF050]` |

## Why it hurts

`lib.intersectLists a b` and `lib.subtractLists a b` both run `builtins.filter` over the entire second list `b`, checking `builtins.elem x a` for every element and materializing the full filtered output list before comparing it to `[ ]`.

- **C++ Nix:** Pays O(`|a| * |b|`) comparisons and allocates an intermediate result list on the Boehm GC heap even when the very first element of `b` already decides the boolean result. Replacing with `builtins.any` / `builtins.all` short-circuits in C++ at the first witness and allocates zero lists.
- **`iets`:** Avoids both evaluating unnecessary `elem` thunks across the remaining tail of `b` and leaving a discarded filtered list permanently allocated in the bump-allocated worker arena.

Measured across `n = 5..500`: **65%–93% fewer GC allocations** on early matches/failures (and **5%–81% fewer** even on full worst-case scans) with **~94% fewer thunks**. Appears **22 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  hasOverlap = lib.intersectLists hostapdInterfaces wirelessInterfaces != [ ];
  isSubset = lib.subtractLists supportedLocales requestedLocales == [ ];
}
```

## After (fast)

```nix
{
  hasOverlap = builtins.any (x: builtins.elem x hostapdInterfaces) wirelessInterfaces;
  isSubset = builtins.all (x: builtins.elem x supportedLocales) requestedLocales;
}
```

## When to ignore / Edge cases

- **Rewrite table:**
  - `lib.intersectLists a b != [ ]` → `builtins.any (x: builtins.elem x a) b`
  - `lib.intersectLists a b == [ ]` → `!(builtins.any (x: builtins.elem x a) b)`
  - `lib.subtractLists a b == [ ]` → `builtins.all (x: builtins.elem x a) b`
  - `lib.subtractLists a b != [ ]` → `!(builtins.all (x: builtins.elem x a) b)`
- **Argument order & shadowing:** `nixperf lint -fix` preserves exact `a`/`b` evaluation behavior and chooses a fresh lambda parameter if `x` appears free in `a`.
- **Large string lists:** If both lists are large sets of strings, converting `a` to an attrset (or probing an existing attrset directly with `builtins.hasAttr`) drops complexity further from O(N * M) to O(M log N); see [PERF039](#perf039) and [PERF063](#perf063). Suppress exceptions with `# nixperf: ignore[PERF050]`.

## See also

[PERF006](#perf006), [PERF039](#perf039), [PERF063](#perf063), [RT014](#rt014)
