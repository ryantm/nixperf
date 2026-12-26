# PERF181 — Value-ignoring `mapAttrsToList` over `filterAttrs` {#perf181}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF181` |
| **Slug** | `map-attrs-to-list-filter-attrs-unused-value` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF181]` |

## Why it hurts

Chaining `lib.mapAttrsToList (k: _: expr) (lib.filterAttrs (k: _: pred) s)` when neither lambda inspects attribute values performs two full attrset materializations for no reason: `lib.filterAttrs` builds an intermediate filtered attrset via `builtins.listToAttrs` (allocating `{ name; value; }` pairs and sorting keys), and `lib.mapAttrsToList` calls `builtins.attrValues (builtins.mapAttrs ...)` which allocates a *second* throwaway attrset before flattening it into a list.

- **C++ Nix**: Operating directly on `builtins.attrNames s` with `builtins.filter` and `builtins.map` eliminates both intermediate attrsets and their value thunks, cutting **54%–82% of GC allocations**, **99.5%–99.9% of thunks**, **60%–63% of `Env` frames and Nix calls**, and **75% of lookups**. When `expr` is just `k`, the outer `builtins.map` disappears completely.
- **`iets` (amplified)**: Neither of the two throwaway attrsets can be reclaimed mid-evaluation in `iets`'s bump-allocated worker arenas, so removing both cuts permanent peak RSS substantially ([RT031](#rt031)).

## Before (slow)

```nix
lib.mapAttrsToList (k: _: "item-${k}") (lib.filterAttrs (k: _: k != "default") attrs)
```

## After (fast)

```nix
builtins.map (k: "item-${k}") (builtins.filter (k: k != "default") (builtins.attrNames attrs))
```

## When to ignore / Edge cases

- **Order preservation**: Both `lib.mapAttrsToList` / `lib.filterAttrs` and `builtins.attrNames` iterate keys in Nix's canonical lexicographical (sorted) order, so the output list order is 100% identical.
- **Value-dependent lambdas**: If either `pred` or `expr` references the attribute value `v`, `PERF181` does not fire; consider whether [PERF030](#perf030) or [PERF033](#perf033) applies instead.
- **Key membership filtering**: If `pred` tests key membership in another attrset `other ? ${k}`, prefer `builtins.attrNames (builtins.intersectAttrs attrs other)` ([PERF186](#perf186)). Suppress with `# nixperf: ignore[PERF181]`.

## See also

[PERF030](#perf030), [PERF033](#perf033), [PERF183](#perf183), [PERF186](#perf186), [RT031](#rt031)
