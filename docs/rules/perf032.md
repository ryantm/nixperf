# PERF032: `filterAttrs` selecting keys present in another set/list instead of `builtins.intersectAttrs` {#perf032}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF032` |
| **Slug** | `filter-attrs-intersect-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF032]` |

## Why it hurts

Using pure-Nix `lib.filterAttrs` to retain only keys present in another attrset (`other ? ${k}` / `builtins.hasAttr k other`) or key list (`builtins.elem k keys`) runs `listToAttrs (concatMap ... (attrNames attrs))` in Nix — allocating `attrNames`, singleton lists, `{ name; value; }` attrsets, and re-sorting (plus an `O(n * m)` linear scan for `elem`):

- **C++ Nix**: `builtins.intersectAttrs other attrs` computes the key intersection natively in `O(min(|other|, |attrs|) * log max)` while keeping values from `attrs`. Measured across `n = 5..500`: **64%–71% fewer GC allocations**, **79%–95% fewer thunks**, and **13%–44% less CPU** (up to **-57% CPU / -92% thunks** vs `elem k keys`).
- **`iets`**: Eliminates all throwaway intermediate lists and `{ name; value; }` records that otherwise remain permanently allocated in bump worker arenas ([RT031](#rt031)).

Observed across 16 sites in `nixpkgs` (100% sampled precision; all 10 emitted auto-fixes parse cleanly).

## Before (slow)

```nix
# Selecting keys present in another attrset via pure-Nix filterAttrs
lib.filterAttrs (k: _: allowed ? ${k}) attrs

# Selecting keys present in a list: pure-Nix rebuild + O(n * m) linear elem scan
lib.filterAttrs (k: _: builtins.elem k [ "a" "b" ]) attrs
```

## After (fast)

```nix
# Native C++ / iets key intersection (takes values from the SECOND argument `attrs`)
builtins.intersectAttrs allowed attrs

# Build a dummy key set once, then intersect natively
builtins.intersectAttrs (
  builtins.listToAttrs (builtins.map (name: { inherit name; value = null; }) [ "a" "b" ])
) attrs
```

## When to ignore / Edge cases

- **Argument order (CRITICAL)**: `builtins.intersectAttrs other attrs` keeps **values from the second argument (`attrs`)**, not `other`. Swapping arguments silently yields the wrong values!
- **String-only keys**: When replacing `elem k keys`, every element in `keys` must be a context-free string for `builtins.listToAttrs`; otherwise filter strings first or suppress with `# nixperf: ignore[PERF032]`.

## See also

[RT014](#rt014), [RT028](#rt028), [RT031](#rt031), [PERF005](#perf005), [PERF031](#perf031), [PERF039](#perf039)
