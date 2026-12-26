# PERF107 — `builtins.deepSeq` inside a fold re-traverses the entire accumulator in O(n^2 log n) {#perf107}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF107` (`deep-seq-in-fold`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF107]` |

## Why it hurts

In C++ Nix (`EvalState::forceValueDeep`), `Value` objects carry **no "already deeply forced" bit**. Every call to `builtins.deepSeq acc expr` allocates a fresh `std::set<const Value *>` cycle-detection tree and recursively walks every reachable attribute and list element inside `acc` from scratch.

Calling `builtins.deepSeq` on a growing fold accumulator inside `foldl'`/`foldl`/`foldr`/`foldlAttrs` walks `1 + 2 + ... + n` nodes across `n` steps, turning an O(n) fold into **O(n^2 log n)** CPU time and red-black tree node allocations in C++ Nix—and causing massive redundant forcing and bump-arena churn in `iets` (and serialized thunk contention across worker threads).

## Before (slow)

```nix
builtins.foldl' (
  acc: k:
  let
    next = acc // { ${k} = compute k; };
  in
  builtins.deepSeq next next
) { } keys
```

## After (fast)

```nix
let
  result = builtins.listToAttrs (
    builtins.map (k: {
      name = k;
      value = compute k;
    }) keys
  );
in
builtins.deepSeq result result
```

## When to ignore / Edge cases

- **Only force the newly computed piece**: If you need strictness inside a fold to prevent a thunk buildup (e.g. a numeric counter or small record field), use `builtins.seq newVal ...` on **only the newly produced value** (O(1)), not `builtins.deepSeq` on the whole growing accumulator—or call `builtins.deepSeq` once *after* the fold finishes.
- **Constant-size accumulators**: If the fold accumulator is a fixed-size 2–3 field record whose sub-values never grow with `n`, `deepSeq` is O(1) per step (though `builtins.seq` on the changed fields is still cleaner). Suppress with `# nixperf: ignore[PERF107]`.

## See also

[PERF002](#perf002), [PERF026](#perf026), [RT013](#rt013), [RT031](#rt031)
