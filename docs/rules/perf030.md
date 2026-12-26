# PERF030: `mapAttrsToList` / `attrValues (mapAttrs ...)` discards the key and allocates a throwaway attrset {#perf030}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF030` |
| **Slug** | `map-attrs-to-list-unused-key` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF030]` |

## Why it hurts

In Nixpkgs, `lib.mapAttrsToList f s` is defined as `builtins.attrValues (builtins.mapAttrs f s)`. When `f` ignores the key (`_: v: expr`), `builtins.mapAttrs` allocates a brand-new `n`-binding sorted attribute set and populates every `(Symbol, Value*, Pos)` slot solely for `builtins.attrValues` to copy out the values and throw the attrset away:

- **C++ Nix**: Allocates an unnecessary `O(n)` `Bindings` array and `n` two-argument closure thunks on the Boehm GC heap, whereas `builtins.map (v: expr) (builtins.attrValues s)` goes straight from values to the output list.
- **`iets`**: The throwaway `mapAttrs` attrset table is bump-allocated permanently in worker arenas without mid-eval GC, roughly doubling RSS for the operation ([RT031](#rt031)).

Very common in practice: 102 hits across `nixpkgs` (100% sampled precision; all 102 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates a throwaway N-binding attrset just to extract its values
lib.mapAttrsToList (_: v: v.pname) pkgsSet

builtins.attrValues (builtins.mapAttrs (_: v: v.pname) pkgsSet)
```

## After (fast)

```nix
# Extracts values once and maps directly in O(n) with no intermediate attrset
builtins.map (v: v.pname) (builtins.attrValues pkgsSet)
```

## When to ignore / Edge cases

- **Exact equivalence**: `builtins.attrValues s` preserves the exact lexicographical key order and per-element laziness of `lib.mapAttrsToList`.
- **When the key is needed**: Only flagged when the key parameter is unused (`_` or unreferenced in the body). If you actually need the attribute name, `lib.mapAttrsToList (k: v: ...)` is the right idiom. Suppress exceptional cases with `# nixperf: ignore[PERF030]`.

## See also

[RT031](#rt031), [PERF010](#perf010), [PERF029](#perf029), [PERF033](#perf033), [PERF046](#perf046), [PERF047](#perf047)
