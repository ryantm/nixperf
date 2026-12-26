# PERF031: `filterAttrs` excluding keys by name instead of native `builtins.removeAttrs` {#perf031}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF031` |
| **Slug** | `filter-attrs-remove-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF031]` |

## Why it hurts

`lib.filterAttrs` runs entirely in pure Nix as `listToAttrs (concatMap ... (attrNames set))`. When the predicate only excludes keys by name (`n != "foo"`, `!(elem n keys)`, or `!(excluded ? ${n})`), it allocates an `attrNames` list, per-key singleton/empty lists, `n` `{ name; value; }` attrsets, and re-sorts everything in `listToAttrs`:

- **C++ Nix**: Measured across `n = 5..500`, switching to single-pass native C++ `builtins.removeAttrs` cuts **56%–71% GC allocations**, **68%–95% thunks** ([RT009](#rt009)), and **10%–52% CPU** with zero Nix lambdas and zero re-sorting.
- **`iets`**: Every intermediate `attrNames` list, singleton list, and `{ name; value; }` record stays permanently pinned in worker bump arenas ([RT031](#rt031)), amplifying the memory savings of `builtins.removeAttrs`.

Observed across 9 sites in `nixpkgs` (100% sampled precision; all emitted auto-fixes parse cleanly).

## Before (slow)

```nix
# Excluding a single key in pure Nix
lib.filterAttrs (n: _: n != "default.nix") entries

# Excluding a list of keys
lib.filterAttrs (n: _: !(builtins.elem n [ "a" "b" ])) entries

# Excluding keys present in another attrset
lib.filterAttrs (n: _: !(excluded ? ${n})) entries
```

## After (fast)

```nix
# Single-pass native primop with zero intermediate records or re-sorting
builtins.removeAttrs entries [ "default.nix" ]

builtins.removeAttrs entries [ "a" "b" ]

builtins.removeAttrs entries (builtins.attrNames excluded)
```

## When to ignore / Edge cases

- **Non-string keys (CRITICAL)**: `builtins.removeAttrs` requires every element of the key list to be a string (no `null` or non-string values). If a variable `optKey` can be `null` at runtime (`n != optKey`), guard with `lib.optional (optKey != null) optKey` instead of `[ optKey ]`. `nixperf lint -fix` auto-fixes only when keys are provably strings.
- **Value-dependent predicates**: Keep `lib.filterAttrs` when the predicate inspects the attribute value `v`; suppress special cases with `# nixperf: ignore[PERF031]`.

## See also

[RT009](#rt009), [RT028](#rt028), [RT031](#rt031), [PERF032](#perf032), [PERF033](#perf033)
