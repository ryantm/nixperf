# PERF002: Quadratic attribute set merge (`//`) inside fold {#perf002}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF002` |
| **Slug** | `quadratic-attrset-update` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF002]` |

## Why it hurts

Nix attribute sets are stored as sorted arrays of `(Symbol, Value*, Pos)` bindings. Merging `acc // rhs` allocates a fresh binding array of size up to `|acc| + |rhs|` and performs a sorted merge copy, copying `O(n²)` bindings across a fold (`nrOpUpdateValuesCopied`):

- **C++ Nix**: Modern C++ Nix's layered `Bindings` optimization (`ExprOpUpdate`) only shares the **LHS** (`baseLayer`, up to 8 layers) and always copies the **RHS** in full. Thus `foldl' (acc: x: { ${x} = 1; } // acc) { }` remains strictly `O(n²)` even on modern C++ Nix, while `acc // x` still triggers repeated layer flattening and Boehm GC churn; Lix remains `O(n²)` in both directions.
- **`iets`**: Because `iets` bump-allocates attrset tables in per-worker arenas without mid-eval GC, discarded intermediate merged attrsets permanently bloat RSS ([RT031](#rt031)).

Observed across 35 sites in `nixpkgs`; surfaces dynamically as [RT001](#rt001).

## Before (slow)

```nix
# Linearly merges growing attrset on every iteration: O(n^2) copies
builtins.foldl' (acc: x: acc // x) { } listOfSets

# Building an attrset one key at a time inside a fold: O(n^2)
builtins.foldl' (acc: k: acc // { ${k} = mkValue k; }) { } keys
```

## After (fast)

```nix
# Balanced binary merge in O(n log n), preserving right-biased `//` precedence
lib.mergeAttrsList listOfSets

# Native C++ O(n log n) attrset construction from key-value pairs
builtins.listToAttrs (builtins.map (k: { name = k; value = mkValue k; }) keys)
```

For conditional key aggregation inside a fold, group once with `builtins.groupBy` and transform with `builtins.mapAttrs`.

## When to ignore / Edge cases

- **Small lists of tiny sets**: `lib.mergeAttrsList` runs in pure Nix recursion while `builtins.foldl'` loops in C++; for fewer than ~64 tiny 1–3 key sets, `foldl'` can be slightly faster. Above that threshold, `lib.mergeAttrsList` or `builtins.listToAttrs` wins decisively.
- **Duplicate key precedence**: `//` and `lib.mergeAttrsList` are **last-wins**; `builtins.listToAttrs` is **first-wins**. Verify key uniqueness or reverse precedence intentionally before using `listToAttrs`.
- **`lib` in scope**: `lib.mergeAttrsList` requires `lib` to be bound in scope; otherwise use `builtins.listToAttrs` or suppress with `# nixperf: ignore[PERF002]`.

## See also

[RT001](#rt001), [RT031](#rt031), [PERF004](#perf004), [PERF010](#perf010), [PERF237](#perf237)
