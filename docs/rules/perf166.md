# PERF166 — `lib.filterAttrs` key membership check instead of `intersectAttrs`/`removeAttrs` {#perf166}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF166` |
| **Slug** | `filter-attrs-has-attr-over-intersect` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF166]` |

## Why it hurts

Filtering an attribute set by testing whether each key exists in another attribute set (`lib.filterAttrs (k: _: other ? ${k}) s` or `!(other ? ${k})`) executes `lib.filterAttrs` in pure Nix: it materializes `builtins.attrNames s`, allocates a closure `Env` per key, invokes dynamic attribute lookups in Nix closures, constructs `{ name; value; }` pairs for surviving entries, and rebuilds the result with `builtins.listToAttrs`.

- **C++ Nix**: Native `builtins.intersectAttrs other s` intersects the two sorted `Bindings` arrays directly in C++ in $O(\min(|a|, |b|) \log \max(|a|, |b|))$ with zero Nix closures or intermediate lists. Replacing `filterAttrs` cuts **77%–97% of GC allocations**, **99.8%–100% of thunks**, **100% of `Env` frames and Nix calls**, and **75%–88% of lookups**.
- **`iets` (amplified)**: `iets` uses bump-allocated worker arenas without mid-eval GC, so the throwaway `attrNames` list, per-key `Env` frames, and `{ name; value; }` pair attrsets allocated by `lib.filterAttrs` remain resident in RAM until evaluation ends.

## Before (slow)

```nix
{
  kept = lib.filterAttrs (k: _: allowed ? ${k}) attrs;
  pruned = lib.filterAttrs (k: _: !(blocked ? ${k})) attrs;
}
```

## After (fast)

```nix
{
  kept = builtins.intersectAttrs allowed attrs;
  pruned = builtins.removeAttrs attrs (builtins.attrNames blocked);
}
```

## When to ignore / Edge cases

- **Operand order matters**: `builtins.intersectAttrs a b` keeps keys present in both sets and takes **values from the second argument `b`** (`attrs` above). Swapping the arguments silently returns values from `allowed` instead!
- **Negated form (`removeAttrs`)**: `builtins.removeAttrs s (builtins.attrNames blocked)` is optimal when `blocked` is not vastly larger than `s`; if `s` has 3 keys and `blocked` is all of `pkgs` (20,000+ keys), materializing `attrNames blocked` would be slower than testing `!(blocked ? ${k})` per key of `s`. Suppress with `# nixperf: ignore[PERF166]` in that asymmetric case.
- **Value-dependent predicates**: Only applies when the value parameter `_` is unused.

## See also

[PERF031](#perf031), [PERF032](#perf032), [PERF039](#perf039), [PERF186](#perf186), [RT028](#rt028), [RT031](#rt031)
