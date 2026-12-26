# PERF001: Quadratic list concatenation inside fold {#perf001}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF001` |
| **Slug** | `quadratic-list-concat` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF001]` |

## Why it hurts

Nix lists are contiguous arrays of `Value*` pointers, not linked cons-cells. Evaluating `acc ++ [ elem ]` allocates a brand-new array of length `len(acc) + 1` and copies every existing pointer into it. Folding `++` across `n` elements copies `1 + 2 + ... + n = O(n²)` pointers:

- **C++ Nix**: Inflates `list.concats` and `list.bytes`, driving heavy Boehm GC scanning and collection churn (`O(n²)` CPU and allocations).
- **`iets`**: Amplified severely — worker threads allocate from bump arenas with no mid-eval garbage collection, so every discarded prefix array stays live in permanent RSS until evaluation exits ([RT031](#rt031)).

Observed across 22 sites in `nixpkgs` (100% sampled precision); commonly surfaces dynamically as [RT002](#rt002).

## Before (slow)

```nix
# Copies the growing accumulator array on every step: O(n^2)
builtins.foldl' (acc: x: acc ++ [ (f x) ]) [ ] xs

# Conditional append inside fold: still O(n^2)
builtins.foldl' (acc: x: if pred x then acc ++ [ (f x) ] else acc) [ ] xs
```

## After (fast)

```nix
# Single-pass O(n) allocation in C++ / iets
builtins.map (x: f x) xs

# Conditional append fused into single-pass concatMap (or filter + map)
builtins.concatMap (x: if pred x then [ (f x) ] else [ ]) xs
```

For stateful folds that genuinely depend on prior elements, accumulate small chunks (or index with `builtins.genList`) and flatten once with `builtins.concatLists` at the end.

## When to ignore / Edge cases

- **Tiny fixed lists**: On constant lists of fewer than ~10 elements, the quadratic factor is negligible, though rewriting to `map`/`concatMap` is both faster and clearer.
- **Stateful accumulation**: `nixperf lint -fix` rewrites stateless append folds automatically; folds whose step function reads earlier elements of `acc` require a manual refactor or `# nixperf: ignore[PERF001]`.

## See also

[RT002](#rt002), [RT031](#rt031), [PERF008](#perf008), [PERF025](#perf025), [PERF038](#perf038), [PERF237](#perf237)
