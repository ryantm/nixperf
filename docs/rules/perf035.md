# PERF035: `lib.genAttrs (attrNames s) ...` rebuilds attrset via `listToAttrs` instead of `builtins.mapAttrs` {#perf035}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF035` |
| **Slug** | `gen-attrs-of-attr-names` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF035]` |

## Why it hurts

`lib.genAttrs names f` builds a list of `{ name = n; value = f n; }` attrsets and calls `builtins.listToAttrs` to sort and deduplicate them in `O(n log n)`. When `names` comes directly from `builtins.attrNames s`, the keys are already unique and sorted inside `s`:

- **C++ Nix**: Allocates an `attrNames` key list, a `map` list, `n` `{ name; value; }` attrsets, performs `n` `O(log n)` lookups (`s.${k}`), and re-sorts bindings in `listToAttrs`. Measured across `n = 5..500`, `builtins.mapAttrs` cuts **51%–58% GC allocations**, **79%–96% thunks**, and up to **18% CPU**.
- **`iets`**: Avoids permanently retaining the throwaway `attrNames` list, `map` list, and `n` `{ name; value; }` records inside non-GC'd worker bump arenas ([RT031](#rt031)).

Observed across 3 sites in `nixpkgs` (100% sampled precision; all 3 auto-fixes parse cleanly).

## Before (slow)

```nix
# Extracts keys, allocates N name/value records, looks up cmds.${k}, and re-sorts
lib.genAttrs (builtins.attrNames cmds) (k: mkWrapper k cmds.${k})
```

## After (fast)

```nix
# Single-pass O(n) native primop receiving both key and value directly
builtins.mapAttrs (k: v: mkWrapper k v) cmds
```

## When to ignore / Edge cases

- **Semantic equivalence**: `builtins.mapAttrs` produces the exact same keys, sorted order, and lazy attribute thunks as `lib.genAttrs (builtins.attrNames s)`.
- **Derived key lists**: Only applies when `genAttrs` consumes `builtins.attrNames s` directly; if the key list is filtered, concatenated, or transformed first, `lib.genAttrs` (or `builtins.listToAttrs`) is still needed. Suppress exceptional cases with `# nixperf: ignore[PERF035]`.

## See also

[RT031](#rt031), [PERF010](#perf010), [PERF029](#perf029), [PERF034](#perf034)
