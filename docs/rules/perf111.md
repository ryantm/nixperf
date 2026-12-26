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

In legacy C++ Nix (`< 2.24`, `src/libexpr/eval.cc:ExprAttrs::eval`) and older Lix, evaluating an attribute set literal with `S` static keys and `K` dynamic `${k}` keys called `Bindings::sort()` over the growing bindings array on each dynamic key after the first.

> [!IMPORTANT]
> **Evaluator note (Nix ≥ 2.24 & `iets`):** Modern Nix (Determinate Nix 2.35 / Nix ≥ 2.24) and `iets 0.4.1` no longer suffer per-dynamic-key re-sorting. Empirically, replacing `{ s0..s99; ${d0}..${d24}; }` with `{ s0..s99; } // builtins.listToAttrs [ ... ]` **increases allocations by +148.0% on Nix 2.35 and +95.8% on `iets 0.4.1`** with virtually no wall-time benefit (`-0.4%` / `-1.9%`). On modern Nix or `iets`, keep the literal (only hoist an invariant `staticBase` outside hot loops).

## Why this is slow (legacy Nix/Lix only)

On legacy evaluators without deferred dynamic-attr sorting, mixing many dynamic keys directly into a large static attrset literal triggers repeated sorting. Separating a hoisted `staticBase` avoids re-sorting static bindings on every dynamic key.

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
