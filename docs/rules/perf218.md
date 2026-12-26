# PERF218 — `builtins.genList f 0` invokes a primop only to return `[ ]` {#perf218}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF218` (`empty-gen-list-zero`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Calling `builtins.genList f 0` allocates the callback closure `f`, looks up `builtins.genList`, and invokes the C++ primop only to check `n == 0` and immediately return the empty list `[ ]`. When executed repeatedly inside generated Nix code or hot functions, this wastes closure `Env` frames, thunk allocations, and attribute lookups in C++ Nix (Boehm GC) and adds uncollected closure/thunk bytes to `iets`'s bump arena.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-40.2% to -89.1% GC allocations** (at `n=500`/`2000`) and **-98.0% to -100.0% lookups**.

## Before (slow)

```nix
builtins.genList (i: "item-${toString i}") 0
```

## After (fast)

```nix
[ ]
```

## When to ignore / Edge cases

- **Exact semantic equivalence**: `builtins.genList f 0` never invokes or forces `f`, so `[ ]` is strictly equivalent in all cases.
- **Unit tests / parameterized templates**: Suppress with `# nixperf: ignore[PERF218]` in tests verifying `builtins.genList` edge cases or when `0` is a temporary placeholder count in a benchmark harness.

## See also

[PERF040](#perf040), [PERF206](#perf206), [PERF226](#perf226), [RT027](#rt027)
