# PERF239 — Equality saturation (E-Graph) discovered a multi-step algebraic fusion or deforestation rewrite {#perf239}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF239` (`egraph-multi-step-fusion`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

Single-pass AST peephole rules suffer from phase ordering: they miss optimizations that require unfolding a combinator (`lib.pipe`, `lib.optional`), simplifying redundant intermediate stages (`reverseList`, `unique`, `filter`), beta-reducing lambdas, and collapsing into a native C++ builtin (`builtins.catAttrs`, `builtins.any`, `builtins.concatMap`, `builtins.hasAttr`) all at once. `PERF239` runs bounded **Equality Saturation (E-Graph)** with an empirically calibrated Nix evaluator cost model to find minimum-cost fused rewrites automatically.

- **C++ Nix**: Eliminates intermediate lists, attrsets, and pure-Nix `lib.pipe` closure dispatch, cutting **12%–97% of allocations, `Env` frames, and function calls**.
- **`iets` (`iets-amplified`)**: Every intermediate list or attrset deforested from a multi-stage `lib.pipe` or `map`/`filter` chain directly removes permanent bump-arena allocations from peak RSS.
- **Real-world `nixpkgs` audit**: 30 hits across `nixpkgs` (100% valid multi-step rewrites, including `lib.pipe` unfolding, `map`/`filter` fusion, and `concatMap + lib.optional` collapsing to `builtins.catAttrs`).

## Before (slow)

```nix
# Allocates intermediate filtered list + mapped list
builtins.map (x: x * 2) (builtins.filter (x: x > 0) xs)
```

```nix
# 4-stage lib.pipe with redundant reverseList and full materialization just to test > 0
lib.pipe xs [
  (builtins.map (y: y * 2))
  lib.reverseList
  (builtins.filter (x: x > 10))
  builtins.length
] > 0
```

## After (fast)

```nix
builtins.concatMap (x1: if x1 > 0 then [ (x1 * 2) ] else [ ]) xs
```

```nix
builtins.any (y1: y1 * 2 > 10) xs
```

## When to ignore / Edge cases

- **Comments & formatting**: Review auto-fixed rewrites if the original multi-line `lib.pipe` carried inline explanatory comments per stage; move comments above the fused expression if needed.
- **Readability on cold code**: If a complex `lib.pipe` runs once over 5 elements and clarity outweighs micro-optimization, suppress with `# nixperf: ignore[PERF239]`.
- For whole-file closed-loop superoptimization with live differential evaluation checks and `NIX_SHOW_STATS` verification, use `nixperf superopt`.

## See also

[PERF006](#perf006), [PERF069](#perf069), [PERF223](#perf223), [PERF234](#perf234), [PERF238](#perf238), [RT031](#rt031)
