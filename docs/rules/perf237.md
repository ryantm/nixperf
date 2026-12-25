# PERF237: Inter-procedural quadratic fold via `let`-bound step helper (`++`, `//`, `+`, or `recursiveUpdate`) {#perf237}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF237` |
| **Slug** | `interprocedural-quadratic-fold` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF237]` |

## Overview

Using **inter-procedural function summaries** (Sharir & Pnueli, 1981; Reps, Horwitz, Sagiv, POPL 1995), `PERF237` summarizes local `let`-bound 2-argument helper functions and detects when a `builtins.foldl'`, `lib.foldl`, `lib.foldr`, or `lib.foldlAttrs` invokes a helper that accumulates via $O(n^2)$ `++`, `//`, string `+`, `mergeAttrs`, `concatLists`, or `recursiveUpdate`.

## Why this is slow

Extracting a quadratic fold step into a named `let` helper hides it from single-expression AST checks while preserving the exact same $O(n^2)$ copying of growing lists, attrsets, or strings on every iteration.

## Bad

```nix
let
  merge = acc: x: acc // x;
in
builtins.foldl' merge { } attrsets
```

## Good

```nix
lib.mergeAttrsList attrsets
```

## How to fix

Replace the quadratic fold with `builtins.concatLists` / `builtins.concatMap` (for `++`), `lib.mergeAttrsList` / `builtins.listToAttrs` (for `//`), `builtins.concatStringsSep` (for string `+`), or `lib.mkMerge` (for `recursiveUpdate`).

## Related

[PERF001](#perf001), [PERF002](#perf002), [PERF003](#perf003), [PERF004](#perf004)
