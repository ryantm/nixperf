# PERF111 — Attrset literal mixing many dynamic keys triggers O(K * (S + K) log(S + K)) re-sorting on legacy C++ Nix/Lix {#perf111}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF111` (`multi-dynamic-attrset-literal`) |
| **Severity** | `info` |
| **Category** | `complexity` |
| **Auto-fixable** | No |
| **Evaluator impact** | `Legacy Nix < 2.24` |
| **Suppress** | `# nixperf: ignore[PERF111]` |

## Why it hurts

In **legacy C++ Nix (`< 2.24`)** and older Lix (`src/libexpr/eval.cc:ExprAttrs::eval`), evaluating an attrset literal containing `S` static keys and `K` dynamic `${k}` keys called `Bindings::sort()` across the entire growing bindings array after each dynamic key beyond the first—costing O(K * (S + K) log(S + K)) sorting work when `K >= 6` or `K >= 3` alongside a large static base (`S + K >= 10`).

> [!IMPORTANT]
> **Modern Nix (≥ 2.24 / Determinate Nix) and `iets` are unaffected:** Modern evaluators defer sorting until all dynamic keys are collected. Empirical benchmarks show that rewriting `{ s0..s99; ${d0}..${d24}; }` to `{ s0..s99; } // builtins.listToAttrs [ ... ]` **increases allocations by +148.0% on Nix 2.35 and +95.8% on `iets 0.4.1`** with no meaningful wall-time gain (`-0.4%` / `-1.9%`). On modern Nix or `iets`, **keep the attrset literal** (or only hoist a loop-invariant `staticBase` outside hot loops).

## Before (slow on legacy Nix < 2.24)

```nix
# Inside a hot loop on legacy Nix < 2.24:
{
  s1 = 1; s2 = 2; s3 = 3; s4 = 4; s5 = 5; s6 = 6; s7 = 7;
  ${k1} = v1;
  ${k2} = v2;
  ${k3} = v3;
}
```

## After (fast on legacy Nix < 2.24, safe on modern Nix)

```nix
let
  staticBase = {
    s1 = 1; s2 = 2; s3 = 3; s4 = 4; s5 = 5; s6 = 6; s7 = 7;
  };
in
staticBase // {
  ${k1} = v1;
  ${k2} = v2;
  ${k3} = v3;
}
```

## When to ignore / Edge cases

- **Running Nix ≥ 2.24 or `iets`**: Ignore this rule (the `iets` preset disables `PERF111` automatically). Do **not** replace dynamic attrset literals with `builtins.listToAttrs`, which allocates intermediate `{ name; value; }` attrsets and worsens memory usage on modern evaluators.
- **Evaluated once**: Even on legacy Nix, a top-level literal evaluated once has negligible impact. Suppress with `# nixperf: ignore[PERF111]`.

## See also

[PERF002](#perf002), [PERF096](#perf096), [RT001](#rt001)
