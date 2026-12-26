# PERF033: `attrValues`/`attrNames` over `filterAttrs` allocates a throwaway intermediate attrset {#perf033}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF033` |
| **Slug** | `attr-values-or-names-of-filter-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF033]` |

## Why it hurts

Calling `builtins.attrValues (lib.filterAttrs (_: v: pred v) s)` or `builtins.attrNames (lib.filterAttrs (k: _: pred k) s)` runs `lib.filterAttrs`'s full pure-Nix `listToAttrs (concatMap ... (attrNames s))` pipeline to construct and sort a brand-new attrset, only to extract its values or keys into a list and immediately discard the attrset:

- **C++ Nix**: Measured across `n = 5..500`, replacing with native `builtins.filter` over `builtins.attrValues s` / `builtins.attrNames s` eliminates **46%–59% GC allocations** and **50%–96% thunks** ([RT009](#rt009)).
- **`iets`**: Avoids permanently pinning the throwaway `filterAttrs` attrset, its `{ name; value; }` pairs, and its intermediate lists inside non-GC'd worker bump arenas ([RT031](#rt031)).

Observed across 39 sites in `nixpkgs` (100% sampled precision; all 39 auto-fixes parse cleanly).

## Before (slow)

```nix
# Constructs and sorts an entire throwaway attrset in pure Nix
builtins.attrValues (lib.filterAttrs (_: v: lib.isDerivation v) pkgs)

builtins.attrNames (lib.filterAttrs (k: _: k != "default") sets)
```

## After (fast)

```nix
# Filters the extracted list directly in a single native C++ / iets pass
builtins.filter (v: lib.isDerivation v) (builtins.attrValues pkgs)

builtins.filter (k: k != "default") (builtins.attrNames sets)
```

## When to ignore / Edge cases

- **Exact order and laziness**: Both `builtins.attrValues` and `builtins.attrNames` yield elements in the exact same lexicographical key order as `filterAttrs`, and `builtins.filter` preserves identical per-element evaluation semantics.
- **Predicates using both `k` and `v`**: Only flagged when the predicate ignores the unused parameter (`_` or unreferenced). If the predicate needs *both* key and value, `filterAttrs` (or `lib.concatLists (lib.mapAttrsToList ...)`) is still needed; suppress unusual cases with `# nixperf: ignore[PERF033]`.

## See also

[RT009](#rt009), [RT031](#rt031), [PERF030](#perf030), [PERF031](#perf031), [PERF234](#perf234)
