# PERF133: `mapAttrs` / `mapAttrs'` over `lib.genAttrs` allocates and sorts an intermediate attrset twice {#perf133}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF133` |
| **Slug** | `map-attrs-of-gen-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF133]` |

## Why it hurts

`lib.genAttrs names f` builds an attribute set by calling `builtins.listToAttrs (builtins.map (n: { name = n; value = f n; }) names)`, which allocates a list of `{ name; value; }` attrsets and sorts all keys in O(N log N) time. Immediately feeding that result into `builtins.mapAttrs` or `lib.mapAttrs'` discards the freshly constructed attrset, allocates another intermediate attrset (and for `mapAttrs'`, a second `attrValues` list, a second wave of `nameValuePair` closures, and a second O(N log N) `listToAttrs` sort!).

In **C++ Nix**, fusing both stages into a single `builtins.listToAttrs (builtins.map ... names)` eliminates **33%–90% of GC allocations** and **75%–80% of `Env` frames and Nix calls**. In **`iets`**, the savings are amplified because bump-allocated worker arenas never reclaim the discarded intermediate attrset or `nameValuePair` closures mid-evaluation, so eliminating the intermediate pass cuts permanent RSS directly.

## Before (slow)

```nix
# Two listToAttrs sorts + intermediate attrset + curried nameValuePair closures
lib.mapAttrs' (n: lib.nameValuePair "nixos-${n}") (lib.genAttrs hosts mkHost)
```

## After (fast)

```nix
# Single map + single listToAttrs pass
builtins.listToAttrs (builtins.map (n: { name = "nixos-${n}"; value = mkHost n; }) hosts)
```

## When to ignore / Edge cases

- **Non-injective key renamings in `mapAttrs'`**: When `mapAttrs'` renames keys with a non-injective function (where two distinct names in `hosts` could collide on the same output key), the original code deduplicated `hosts` first via `genAttrs` and then visited keys in sorted order before calling `listToAttrs`. For safety, `nixperf` only auto-fixes `mapAttrs'` when the renamed key expression is provably injective (such as `"prefix-${n}"`); otherwise it emits an advisory diagnostic.
- **Duplicate names in `hosts`**: If `hosts` contains duplicate strings, both `genAttrs` and the fused `listToAttrs` keep the first occurrence, and value thunks remain lazy in both forms.
- Suppress specific cases with `# nixperf: ignore[PERF133]`.

## See also

[PERF035](#perf035), [PERF057](#perf057), [PERF113](#perf113), [PERF129](#perf129)
