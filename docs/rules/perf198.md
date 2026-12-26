# PERF198 — Redundant `lib.unique` or `lib.uniqueStrings` on already-unique lists {#perf198}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF198` |
| **Slug** | `trivial-unique-and-unique-strings` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF198]` |

## Why it hurts

`lib.unique` runs an $O(n^2)$ pure-Nix `foldl'` + `elem` deduplication loop, and `lib.uniqueStrings` builds an intermediate attrset via `builtins.groupBy` / `builtins.attrNames`. Calling either helper on a 0- or 1-element literal list (`[ ]` or `[ x ]`) can never drop duplicates, and calling `lib.uniqueStrings` on `builtins.attrNames s` (which C++ Nix already guarantees sorted and duplicate-free) or on another `lib.uniqueStrings` repeats the entire attrset-backed deduplication pass for zero effect.

- **C++ Nix**: Removing the redundant `unique` / `uniqueStrings` wrapper eliminates the intermediate `groupBy` attrset, closures, and `attrNames` rebuild, cutting **98%–99.9% of GC allocations** and **99.8%–100% of thunks and Nix calls**.
- **`iets`**: Prevents dead `groupBy` attrsets and duplicate-checking thunks from permanently consuming worker bump-arena RAM.

## Before (slow)

```nix
{
  keys = lib.uniqueStrings (builtins.attrNames attrs);
  deduped = lib.uniqueStrings (lib.uniqueStrings tags);
  single = lib.unique [ pkg ];
}
```

## After (fast)

```nix
{
  keys = builtins.attrNames attrs;
  deduped = lib.uniqueStrings tags;
  single = [ pkg ];
}
```

## When to ignore / Edge cases

- **String coercion / sorting of `lib.uniqueStrings [ x ]`**: `lib.uniqueStrings [ x ]` checks that `x` is a string (via `groupBy`/`attrNames`), whereas `[ x ]` does not force `x` until demanded. For valid string elements, behavior is identical.
- **`lib.unique` on `builtins.attrNames s`**: Even though `attrNames s` is already unique, `lib.uniqueStrings` is matched explicitly because it also guarantees identical sorted output; `lib.unique` on large string lists with potential duplicates should be upgraded to `lib.uniqueStrings` (when sorting is acceptable) rather than removed.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF198]` when testing `lib.unique` / `lib.uniqueStrings` edge cases.

## See also

[PERF076](#perf076), [PERF172](#perf172), [PERF200](#perf200), [RT014](#rt014)
