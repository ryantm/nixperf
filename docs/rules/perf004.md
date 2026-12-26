# PERF004: Quadratic `lib.recursiveUpdate` inside fold {#perf004}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF004` |
| **Slug** | `quadratic-recursive-update` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF004]` |

## Why it hurts

`lib.recursiveUpdate` is implemented in pure Nix using `lib.zipAttrsWith`, recursively walking overlapping attribute paths and allocating fresh merged attrsets and thunks at every depth level. Folding it left-to-right over `n` nested attrsets re-clones the entire accumulated tree on every iteration:

- **C++ Nix**: Produces `O(n² * depth)` attrset allocations, binding copies (`nrOpUpdateValuesCopied`), and pure-Nix thunk frames, frequently triggering [RT001](#rt001) and [RT009](#rt009).
- **`iets`**: Every intermediate cloned tree and thunk graph stays permanently resident in bump-allocated worker arenas, multiplying RSS bloat ([RT031](#rt031)) and serializing parallel thunk evaluation along the linear fold spine.

## Before (slow)

```nix
# Recursively re-clones the growing attrset tree on every iteration: O(n^2 * depth)
builtins.foldl' lib.recursiveUpdate { } listOfConfigs
```

## After (fast)

```nix
# Inside NixOS / Home Manager modules: single-pass per-option merging
lib.mkMerge listOfConfigs

# Outside the module system: recursive zipAttrsWith merges all sets at each level in one pass
let
  recursiveMerge =
    attrsList:
    builtins.zipAttrsWith (
      _name: values:
      if builtins.all builtins.isAttrs values then recursiveMerge values else lib.last values
    ) attrsList;
in
recursiveMerge listOfConfigs
```

Alternatively, a balanced binary tree reduction merges `n` trees in `O(n log n)` instead of `O(n²)`.

## When to ignore / Edge cases

- **Small constant literal lists**: Folding `lib.recursiveUpdate` over a fixed 2–3 element literal list (common in NixOS service modules) is `O(1)`, not quadratic — suppress with `# nixperf: ignore[PERF004]`.
- **Non-associativity**: `recursiveUpdate` is *not* associative when a non-attrset value sits between two attrsets at the same path (`[ { a.x = 1; } { a = 2; } { a.y = 3; } ]` yields `{ a.y = 3; }` under left fold, not `{ a = { x = 1; y = 3; }; }`). Verify uniform nesting types (or drop everything before the last non-attrset) before switching to `zipAttrsWith` or balanced merging.

## See also

[RT001](#rt001), [RT009](#rt009), [RT031](#rt031), [PERF002](#perf002), [PERF237](#perf237)
