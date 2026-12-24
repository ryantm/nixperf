# PERF002: Quadratic attribute set merge (`//`) inside fold {#perf002}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF002` |
| **Slug** | `quadratic-attrset-update` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF002]` |

## Overview

Accumulating an attribute set with `//` (or `lib.mergeAttrs`) inside a fold copies the growing sorted binding array on every iteration.

## Why this is slow

Nix attribute sets are stored as sorted arrays of `(Symbol, Value*, Pos)` bindings. Every `acc // rhs` allocates a fresh binding array of size up to `|acc| + |rhs|` and performs a sorted merge copy. Folding `//` linearly over `n` sets copies `O(n^2)` bindings (`nrOpUpdateValuesCopied`).

**Evaluation impact:** O(n^2) binding copies and heavy GC allocation churn; shows up as runtime anomaly [RT001](#rt001).

## Bad

```nix
builtins.foldl' (acc: x: acc // x) { } listOfSets
```

## Good

```nix
lib.mergeAttrsList listOfSets
```

## How to fix

Use `lib.mergeAttrsList` for O(n log n) balanced binary merging (preserving right-biased `//` precedence), or `builtins.listToAttrs` (O(n log n) in C++, first-wins precedence) when building key-value pairs. For conditional key updates in a fold, group keys once with `builtins.groupBy` and transform with `builtins.mapAttrs`.

## Caveats

`lib.mergeAttrsList` is implemented in pure Nix recursion, whereas `builtins.foldl'` loops in C++. When merging small numbers of tiny attrsets (roughly fewer than 64–128 sets of 1–3 keys each), C++ `foldl'` can be faster than `lib.mergeAttrsList`; for large lists or large sets, `lib.mergeAttrsList` or `builtins.listToAttrs` wins dramatically.

Note also that modern C++ Nix's layered `Bindings` optimization (`src/libexpr/eval.cc:ExprOpUpdate`) only shares the **LHS** (`baseLayer`) and always copies the **RHS** in full: `foldl' (acc: x: { ${x} = 1; } // acc) { }` remains strictly $O(n^2)$ even on modern C++ Nix, whereas `acc // { ... }` is amortized $O(n \log n)$ (up to 8 layers) and both directions remain $O(n^2)$ in Lix.

## Related

[RT001](#rt001), [PERF004](#perf004), [PERF010](#perf010)
