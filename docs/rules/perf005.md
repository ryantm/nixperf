# PERF005: Linear `elem` scan inside list/attrset traversal {#perf005}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF005` |
| **Slug** | `elem-in-loop` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF005]` |

## Why it hurts

`builtins.elem` scans a list sequentially from index `0` to `m - 1`, forcing each compared element until a match is found. Nesting `elem` inside `map`, `filter`, `concatMap`, `foldl'`, `any`, or `all` over `n` items yields `O(n * m)` equality checks:

- **C++ Nix**: Generates high `elem` call and equality-comparison CPU counts ([RT014](#rt014)), turning package, module, or test filters into quadratic evaluation hotspots.
- **`iets`**: Same `O(n * m)` algorithmic complexity; each linear scan inside a worker task burns CPU and forces elements sequentially instead of performing `O(log m)` sorted-table lookup.

Common in real codebases: 88 hits across `nixpkgs`.

## Before (slow)

```nix
# O(n * m): scans the entire `allowed` list for every element in `items`
builtins.filter (x: builtins.elem x allowed) items
```

## After (fast)

```nix
# O(m log m + n log m): build an attrset once, then binary-search per item
let
  allowedSet = builtins.listToAttrs (
    builtins.map (name: { inherit name; value = true; }) allowed
  );
in
builtins.filter (x: allowedSet ? ${x}) items
```

When filtering an attribute set by a key list, prefer `builtins.intersectAttrs` or `builtins.removeAttrs` directly ([PERF031](#perf031), [PERF032](#perf032)). If both needle and haystack are loop-invariant (neither depends on the loop variable), hoist the `elem` call into a `let` binding outside the loop instead.

## When to ignore / Edge cases

- **Non-string or context-bearing elements**: Nix attrset keys must be strings without string context. Lists of integers, derivations, attrsets, or store-path strings cannot be indexed by an attrset; suppress with `# nixperf: ignore[PERF005]`.
- **Small lists**: When `m` is tiny (e.g., 2–8 items), building a `listToAttrs` lookup table costs more than the linear scan itself.

## See also

[RT010](#rt010), [RT014](#rt014), [PERF009](#perf009), [PERF031](#perf031), [PERF032](#perf032), [PERF039](#perf039)
