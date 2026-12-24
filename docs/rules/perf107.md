# PERF107: `builtins.deepSeq` inside a fold re-traverses the entire accumulator in O(n^2 log n) {#perf107}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF107` |
| **Slug** | `deep-seq-in-fold` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF107]` |

## Overview

In C++ Nix (`src/libexpr/eval.cc:forceValueDeep`), `Value` has no "already deeply forced" bit. Every call to `builtins.deepSeq` allocates a fresh `std::set<const Value *>` and recursively traverses the entire reachable graph from scratch.

## Why this is slow

Calling `builtins.deepSeq acc ...` inside `foldl'`, `foldl`, `foldr`, or `foldlAttrs` re-walks the growing accumulator on every iteration — turning a linear $O(n)$ fold into $O(n^2 \log n)$ time and tree-node allocations.

## Bad

```nix
builtins.foldl' (acc: x: builtins.deepSeq acc (acc // { ${x} = 1; })) { } keys
```

## Good

```nix
# Force only newly computed scalar fields with builtins.seq, or deepSeq once outside the fold:
builtins.deepSeq (builtins.foldl' (acc: x: acc // { ${x} = 1; }) { } keys) result
```

## How to fix

Use `builtins.seq` on only the newly computed scalar/field inside each fold iteration (if needed to avoid thunk buildup), or call `builtins.deepSeq` once outside the fold.

## Related

[PERF002](#perf002), [PERF026](#perf026)
