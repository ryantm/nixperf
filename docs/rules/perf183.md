# PERF183 — Key-only `lib.filterAttrs` wrapping `builtins.mapAttrs` {#perf183}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF183` |
| **Slug** | `filter-attrs-key-only-of-map-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF183]` |

## Why it hurts

Wrapping `builtins.mapAttrs` inside a key-only `lib.filterAttrs (k: _: pred) (builtins.mapAttrs f s)` applies `mapAttrs` to *every* key in `s` first — allocating a full-size intermediate `Bindings` attrset and a closure thunk for every entry — and then immediately discards all entries whose key fails `pred`. Because `builtins.mapAttrs` never adds, removes, or renames keys and `pred` does not inspect values, filtering before mapping is algebraically identical and avoids allocating mapped thunks for dropped keys.

- **C++ Nix**: Pushing the key-only filter inside `builtins.mapAttrs` saves **4%–12% of GC allocations** even at moderate selectivities, and scales dramatically higher when `pred` drops most keys (e.g., filtering a large package set down to a handful of entries) or when `f` builds heavy closures.
- **`iets` (amplified)**: In `iets`, the oversized intermediate attrset and every discarded mapped thunk remain permanently allocated in bump-allocated worker arenas; filtering first eliminates those dead arena allocations ([RT031](#rt031)).

## Before (slow)

```nix
lib.filterAttrs (k: _: k != "default") (builtins.mapAttrs (k: v: mkPackage k v) inputs)
```

## After (fast)

```nix
builtins.mapAttrs (k: v: mkPackage k v) (lib.filterAttrs (k: _: k != "default") inputs)
```

## When to ignore / Edge cases

- **Single-key exclusion**: If the predicate simply excludes fixed keys (`k != "default"`), go one step further and replace `lib.filterAttrs` with native C++ `builtins.removeAttrs inputs [ "default" ]` ([PERF031](#perf031)) — zero pure-Nix filtering at all!
- **Value-dependent predicates**: If `filterAttrs` inspects the mapped value `v`, you cannot reorder the filter before `mapAttrs`; `PERF183` only triggers when `v` is unused in the predicate.
- **High pass-through ratio**: If `pred` keeps nearly 100% of keys, both orders allocate roughly the same surviving thunks, though filtering first still never regresses. Suppress with `# nixperf: ignore[PERF183]`.

## See also

[PERF031](#perf031), [PERF171](#perf171), [PERF181](#perf181), [PERF184](#perf184), [RT031](#rt031)
