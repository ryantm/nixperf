# PERF239 — `egraph-multi-step-fusion` {#perf239}

| Property | Value |
| --- | --- |
| **ID** | `PERF239` |
| **Name** | `egraph-multi-step-fusion` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fix** | Deterministic (`nixperf lint -fix`) |

## Summary

Runs bounded **Equality Saturation (E-Graph)** with an empirically calibrated Nix C++ evaluator cost model to discover multi-step algebraic rewrites that single-pass peephole linters miss due to phase ordering — including `lib.pipe` deforestation, `map (x: x.k) (filter (x: x ? k) xs)` / `concatMap + lib.optional` collapsing to `builtins.catAttrs`, `mapAttrs` composition fusion, `attrNames`/`hasAttr` elimination over `mapAttrs`, and multi-stage quantifier/collection chains.

## Why This Matters

Greedy single-step AST rewriters cannot easily discover optimizations that require unfolding a combinator (`lib.pipe`, `lib.optional`), simplifying intermediate operations (`reverseList`, `unique`, `filter`), and beta-reducing lambdas simultaneously. By exploring all equivalent forms in an E-Graph and extracting the minimum-cost expression under Nix's calibrated `Value`/`Env`/list allocation cost model, `PERF239` eliminates intermediate allocations and short-circuits scans (**-12% to -97% allocations and function calls**).

For interactive or whole-file superoptimization with live `nix-instantiate` semantic verification and `NIX_SHOW_STATS` benchmarking, use `nixperf superopt`.

## Bad Example

```nix
builtins.map (x: x * 2) (builtins.filter (x: x > 0) xs)
```

```nix
lib.pipe xs [
  (builtins.map (y: y * 2))
  lib.reverseList
  (builtins.filter (x: x > 10))
  builtins.length
] > 0
```

## Good Example

```nix
builtins.concatMap (x1: if x1 > 0 then [ (x1 * 2) ] else [ ]) xs
```

```nix
builtins.any (y1: y1 * 2 > 10) xs
```

## Suppressing

```nix
# nixperf: ignore[PERF239]
```
