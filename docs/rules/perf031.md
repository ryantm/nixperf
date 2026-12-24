# PERF031: `filterAttrs` excluding keys by name instead of native `builtins.removeAttrs` {#perf031}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF031` |
| **Slug** | `filter-attrs-remove-attrs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF031]` |

## Overview

Using pure-Nix `lib.filterAttrs` to exclude keys (`k != key`, `!(elem k keys)`, or `!(other ? ${k})`) allocates `attrNames`, per-key lists, `{ name; value; }` records, and re-sorts via `listToAttrs`.

## Why this is slow

`lib.filterAttrs` runs in pure Nix (`listToAttrs (concatMap ... (attrNames set))`). When the predicate only excludes keys by name, native C++ `builtins.removeAttrs` removes them in a single pass with zero intermediate thunks, zero Nix lambdas, and zero re-sorting.

**Evaluation impact:** Measured across n=5..500: **56%–71% less GC allocation**, **68%–95% fewer thunks**, and **10%–52% less CPU** with `builtins.removeAttrs`.

## Bad

```nix
# Excluding a single key
lib.filterAttrs (n: _: n != "default.nix") entries

# Excluding a list of keys
lib.filterAttrs (n: _: !(builtins.elem n [ "a" "b" ])) entries

# Excluding keys from another attrset
lib.filterAttrs (n: _: !(excluded ? ${n})) entries
```

## Good

```nix
builtins.removeAttrs entries [ "default.nix" ]

builtins.removeAttrs entries [ "a" "b" ]

builtins.removeAttrs entries (builtins.attrNames excluded)
```

## How to fix

Replace with `builtins.removeAttrs`. Deterministic safe auto-fixes apply automatically via `nixperf lint -fix` when the excluded key(s) are provably strings (static string literals, string-literal lists, or `builtins.attrNames other`).

## Caveats

`builtins.removeAttrs` requires every element in the key list to be a string; if a variable `k` could be `null` at runtime (e.g. `n != optKey` when `optKey = null`), guard with `lib.optional (optKey != null) optKey`.

## Related

[PERF032](#perf032), [PERF033](#perf033), [RT009](#rt009)
