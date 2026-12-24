# PERF111: Attrset literal mixing many dynamic keys triggers O(K * (S + K) log(S + K)) re-sorting {#perf111}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF111` |
| **Slug** | `multi-dynamic-attrset-literal` |
| **Severity** | `info` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF111]` |

## Overview

In both C++ Nix (`src/libexpr/eval.cc:ExprAttrs::eval`, marked `// FIXME: inefficient`) and Lix (`lix/libexpr/eval-expr.cc`), evaluating an attribute set literal with `S` static keys and `K` dynamic `${k}` keys calls `Bindings::sort()` (`std::sort` over the entire `S + i` bindings array) on **every** dynamic key after the first just to binary-search for duplicates.

## Why this is slow

Mixing multiple dynamic keys directly into a large static attrset literal turns attrset construction into $O(K \cdot (S + K) \log(S + K))$ sorting. Separating the static base and merging dynamic keys via `staticBase // builtins.listToAttrs [ ... ]` (which performs a single $O(K \log K)$ sort) reduces GC allocations by **14%–82%** in repeated evaluations.

## Bad

```nix
{
  s1 = 1; s2 = 2; /* ... many static attrs ... */ s20 = 20;
  ${k1} = v1;
  ${k2} = v2;
  ${k3} = v3;
}
```

## Good

```nix
let
  staticBase = { s1 = 1; s2 = 2; /* ... */ s20 = 20; };
in
staticBase // builtins.listToAttrs [
  { name = k1; value = v1; }
  { name = k2; value = v2; }
  { name = k3; value = v3; }
]
```

## How to fix

Hoist static attributes into a separate attrset literal and merge dynamic attributes using `//` with `builtins.listToAttrs` (or a small dynamic attrset literal).

## Related

[PERF002](#perf002), [PERF096](#perf096)
