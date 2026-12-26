# PERF023: Pure-Nix `lib.flatten` used where native `builtins.concatMap` or `builtins.concatLists` suffices {#perf023}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF023` |
| **Slug** | `lib-flatten-over-concat` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF023]` |

## Why it hurts

`lib.flatten` is implemented recursively in pure Nix (`if isList x then concatMap flatten x else [ x ]`). For every leaf element it allocates a singleton list `[ x ]`, invokes `builtins.isList`, and dispatches recursive Nix closures — roughly **10x–50x slower** than single-level native C++ `builtins.concatMap` or `builtins.concatLists`:

- **C++ Nix**: Explodes thunk counts ([RT009](#rt009)) and allocates `O(n)` temporary singleton lists on the Boehm GC heap, even when the input is provably at most one level deep.
- **`iets`**: Every pure-Nix recursive thunk and throwaway singleton list `[ x ]` stays permanently resident in worker bump arenas ([RT031](#rt031)), multiplying RSS bloat.

Observed across 161 sites in `nixpkgs`.

## Before (slow)

```nix
# Pure-Nix recursive flatten over a provably 1-level list of lists
lib.flatten (builtins.map (x: [ x (x + 1) ]) xs)

lib.flatten [ listA listB listC ]
```

## After (fast)

```nix
# Single-pass native C++ / iets primop
builtins.concatMap (x: [ x (x + 1) ]) xs

builtins.concatLists [ listA listB listC ]
```

## When to ignore / Edge cases

- **Arbitrarily nested lists (CRITICAL)**: `builtins.concatLists` flattens *exactly one level* and throws if any top-level element is not a list. Do **not** replace `lib.flatten` when elements may themselves contain nested lists or bare scalars — for example, Python packages' `lib.flatten (builtins.attrValues finalAttrs.passthru.optional-dependencies)` where an `all` extra contains nested lists (accounting for ~61% of `nixpkgs` hits).
- **Auto-fix safety**: `nixperf lint -fix` only emits fixes for provably single-level patterns (such as `lib.flatten (map (x: [ ... ]) xs)`). Suppress genuinely multi-level inputs with `# nixperf: ignore[PERF023]`.

## See also

[RT009](#rt009), [RT031](#rt031), [PERF008](#perf008), [PERF048](#perf048)
