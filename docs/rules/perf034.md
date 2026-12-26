# PERF034: `lib.mapAttrs'` keeping the same attribute name instead of native `builtins.mapAttrs` {#perf034}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF034` |
| **Slug** | `map-attrs-prime-same-key` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF034]` |

## Why it hurts

In Nixpkgs, `lib.mapAttrs' f s` is defined as `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs f s))`. When `f` returns `lib.nameValuePair k expr` (or `{ name = k; value = expr; }`) with the **unchanged** input key `k`, it runs `builtins.mapAttrs` anyway and then piles three completely redundant layers on top — `n` `{ name; value; }` attrsets, an `attrValues` list, and an `O(n log n)` `listToAttrs` re-sort:

- **C++ Nix**: Measured across `n = 5..500`, replacing with `builtins.mapAttrs (k: v: expr) s` saves **63%–70% GC allocations**, **79%–96% thunks** ([RT009](#rt009)), and **10%–44% CPU**.
- **`iets`**: Eliminates the throwaway intermediate attrset, the `attrValues` list, and all `n` `{ name; value; }` records that would otherwise remain permanently allocated in worker bump arenas ([RT031](#rt031)).

Observed across 10 sites in `nixpkgs` (100% sampled precision; all 10 auto-fixes parse cleanly).

## Before (slow)

```nix
# Allocates N `{ name; value; }` records, extracts attrValues, and re-sorts unchanged keys
lib.mapAttrs' (k: v: lib.nameValuePair k (transform v)) attrs

lib.mapAttrs' (k: v: { name = k; value = transform v; }) attrs
```

## After (fast)

```nix
# Single-pass O(n) native primop preserving sorted bindings directly
builtins.mapAttrs (_k: v: transform v) attrs
```

## When to ignore / Edge cases

- **Key renaming**: Only applies when the output `name` is identical to the input key `k`. Keep `lib.mapAttrs'` whenever keys are prefixed, suffixed, normalized, or otherwise renamed.
- **Value laziness**: `builtins.mapAttrs` is at least as lazy as `lib.mapAttrs'` because it never has to force `name` strings for `listToAttrs` sorting. Suppress rare edge cases with `# nixperf: ignore[PERF034]`.

## See also

[RT009](#rt009), [RT031](#rt031), [PERF010](#perf010), [PERF035](#perf035)
