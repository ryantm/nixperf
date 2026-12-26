# PERF186 — Filtering `attrNames` for key intersection instead of `builtins.intersectAttrs` {#perf186}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF186` |
| **Slug** | `filter-attr-names-over-intersect` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF186]` |

## Why it hurts

Computing the common keys of two attribute sets via `builtins.filter (k: builtins.hasAttr k other) (builtins.attrNames s)` (or `other ? ${k}`, or even worse `builtins.elem k (builtins.attrNames other)`) materializes the full key list of `s` and invokes a pure-Nix closure per key — allocating $n$ `Env` frames and performing $n$ lookups in Nix (or $O(n \cdot m)$ quadratic linear scans in the `elem (attrNames other)` variant!).

- **C++ Nix**: `builtins.attrNames (builtins.intersectAttrs s other)` runs the intersection natively in C++ over the sorted `Bindings` arrays with zero Nix closures or `Env` frames, cutting **66%–100% of GC allocations**, **100% of `Env` frames and Nix calls**, and **96%–100% of lookups**.
- **`iets` (amplified)**: Eliminates both the $O(n)$ closure/thunk allocations and (in the `elem` variant) the discarded `attrNames other` list that would otherwise stay permanently resident in `iets`'s bump-allocated worker arenas ([RT031](#rt031)).

## Before (slow)

```nix
{
  common1 = builtins.filter (k: builtins.hasAttr k other) (builtins.attrNames attrs);
  common2 = builtins.filter (k: builtins.elem k (builtins.attrNames other)) (builtins.attrNames attrs);
}
```

## After (fast)

```nix
{
  common1 = builtins.attrNames (builtins.intersectAttrs attrs other);
  common2 = builtins.attrNames (builtins.intersectAttrs attrs other);
}
```

## When to ignore / Edge cases

- **Key ordering & laziness**: Both expressions return the exact same lexicographically sorted list of common key strings and never force any attribute values from either `attrs` or `other`.
- **Argument order in `intersectAttrs`**: Since `builtins.attrNames` only reads the key names (not the values), `builtins.intersectAttrs attrs other` and `builtins.intersectAttrs other attrs` produce the exact same key list — though placing the smaller attrset first can be slightly faster in C++ Nix when sizes are heavily skewed.
- **Extra predicate conditions**: Only pure membership predicates are matched; if you also filter on key prefixes/values, keep `builtins.filter` or intersect first and filter the smaller result. Suppress with `# nixperf: ignore[PERF186]`.

## See also

[PERF009](#perf009), [PERF032](#perf032), [PERF039](#perf039), [PERF166](#perf166), [RT028](#rt028), [RT031](#rt031)
