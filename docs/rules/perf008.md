# PERF008: `concatLists (map f xs)` can be fused into `builtins.concatMap` {#perf008}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF008` |
| **Slug** | `concat-lists-of-map` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF008]` |

## Why it hurts

`builtins.concatLists (builtins.map f xs)` executes in two separate passes: first `map` allocates an intermediate `n`-element pointer array filled with application thunks, then `concatLists` forces every thunk and allocates a second flat array to copy the resulting elements into:

- **C++ Nix**: Allocates an unnecessary outer list array and `n` intermediate thunks on the Boehm GC heap, doubling list traversal and adding GC mark/sweep pressure ([RT002](#rt002)).
- **`iets`**: The intermediate `map` array and its application thunks are never freed mid-evaluation in bump-allocated worker arenas, permanently inflating peak RSS ([RT031](#rt031)).

`builtins.concatMap f xs` fuses both steps into a single native primop. Observed across 32 sites in `nixpkgs` (100% sampled precision; all 32 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates an intermediate list of lists, then flattens in a second pass
builtins.concatLists (builtins.map (pkg: pkg.outputs or [ ]) packages)
```

## After (fast)

```nix
# Single-pass native primop with zero intermediate outer list
builtins.concatMap (pkg: pkg.outputs or [ ]) packages
```

## When to ignore / Edge cases

- **Semantic equivalence**: `builtins.concatMap f xs` is strictly equivalent to `builtins.concatLists (builtins.map f xs)` in both C++ Nix and `iets` (including error behavior when `f x` is not a list).
- **Shared intermediate list**: Only keep `map` separate if the unflattened list-of-lists is bound to a variable and consumed elsewhere; suppress with `# nixperf: ignore[PERF008]` if intentionally structured that way.

## See also

[RT002](#rt002), [RT031](#rt031), [PERF001](#perf001), [PERF023](#perf023), [PERF048](#perf048), [PERF234](#perf234)
