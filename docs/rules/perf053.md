# PERF053 — Folding `builtins.removeAttrs` one key at a time instead of a single bulk call {#perf053}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF053` (`fold-remove-attrs`) |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF053]` |

## Why it hurts

Attribute sets in Nix are immutable sorted arrays of `(Symbol, Value*)` bindings. Folding `builtins.removeAttrs acc [ k ]` over a list of `M` keys forces the evaluator to copy the entire surviving attribute set on every single key.

- **C++ Nix:** Each `builtins.removeAttrs acc [ k ]` allocates a fresh `Bindings` array of size `|acc| - 1` (plus a 1-element `[ k ]` list), copies all remaining bindings, and drops the previous attrset on the Boehm GC heap — O(`N * M`) copying. Calling `builtins.removeAttrs s keys` once sorts/indexes `keys` in C++ and allocates exactly one output `Bindings` array in a single linear pass.
- **`iets`:** Without mid-eval GC in bump-allocated worker arenas, every one of the `M` intermediate attrset copies (totaling O(`N * M`) bindings) stays permanently live in memory, causing dramatic RSS blowup (`RT031`).

Measured across `n = 5..500`: **up to 90.5% fewer GC allocations** (10.5x less memory at `n = 500`) and **15%–25% fewer thunks**.

## Before (slow)

```nix
builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) attrs dropKeys
```

## After (fast)

```nix
builtins.removeAttrs attrs dropKeys
```

## When to ignore / Edge cases

- **Semantic equivalence:** `builtins.removeAttrs attrs dropKeys` accepts any list of strings (including empty lists, duplicates, or keys absent from `attrs`) and produces the exact same result as folding single-key removals.
- **Dynamic key filtering:** If keys are being computed dynamically inside a fold, collect the list of keys to drop first (e.g., with `builtins.filter` or `builtins.map`) and pass the resulting list to a single `builtins.removeAttrs` call.
- Suppress exceptions with `# nixperf: ignore[PERF053]`.

## See also

[PERF002](#perf002), [PERF031](#perf031), [RT001](#rt001), [RT028](#rt028), [RT031](#rt031)
