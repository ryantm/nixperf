# PERF155: Adjacent `lib.optionals` concatenations with the same condition allocate extra lists {#perf155}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF155` |
| **Slug** | `chained-same-cond-optionals` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF155]` |

## Why it hurts

Writing `base ++ lib.optionals cond [ a ] ++ lib.optionals cond [ b ]` evaluates `cond` repeatedly, looks up and dispatches pure-Nix `lib.optionals` (allocating two curried `Env` frames per call) multiple times, and executes an extra `++` list concatenation that allocates and copies the entire growing prefix array on every step. Across `nixpkgs`, this pattern appears repeatedly in `buildInputs`, `configureFlags`, and `nixos` service argument lists (13 hits in the full-tree audit).

Merging adjacent same-condition `lib.optionals` into one `lib.optionals cond [ a b ]` evaluates `cond` once, allocates one guarded list, and performs one `++` copy. In **C++ Nix**, this cuts **31%–76% of GC allocations**, **8%–44% of thunks**, **38%–40% of `Env` frames and Nix calls**, and **49%–50% of attribute lookups**. In **`iets`**, the savings are amplified because bump-allocated worker arenas never reclaim the intermediate `++`-copied list arrays mid-evaluation.

## Before (slow)

```nix
buildInputs =
  base
  ++ lib.optionals cfg.enable [ a ]
  ++ lib.optionals cfg.enable [ b ];
```

## After (fast)

```nix
buildInputs = base ++ lib.optionals cfg.enable [ a b ];
```

## When to ignore / Edge cases

- **Non-adjacent branches**: When another list or a different condition sits between two `lib.optionals cond` calls, element ordering could matter (e.g., CLI flags or compiler search paths), so `nixperf` only merges strictly *adjacent* `lib.optionals` with the exact same condition.
- **Inline comments**: When adjacent `lib.optionals` blocks carry explanatory comments on each line, preserve those comments above or beside the merged list elements.
- **Constant `true`/`false` conditions**: Handled separately by [PERF145](#perf145). For long `++` chains with *different* conditions, see [PERF038](#perf038) (`builtins.concatLists`).
- Suppress specific cases with `# nixperf: ignore[PERF155]`.

## See also

[PERF038](#perf038), [PERF145](#perf145), [PERF149](#perf149), [PERF161](#perf161)
