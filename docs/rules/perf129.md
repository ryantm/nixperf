# PERF129: `builtins.listToAttrs (lib.mapAttrsToList ...)` rebuilds an attrset through an intermediate list {#perf129}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF129` |
| **Slug** | `list-to-attrs-of-map-attrs-to-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF129]` |

## Why it hurts

`lib.mapAttrsToList f s` is implemented in Nixpkgs as `builtins.attrValues (builtins.mapAttrs f s)`. Wrapping it in `builtins.listToAttrs` executes four separate stages: (1) `builtins.mapAttrs` allocates a full intermediate attrset whose values are `{ name; value; }` (or curried `lib.nameValuePair` thunks), (2) `builtins.attrValues` copies all pointers into an N-element list, (3) every `{ name; value; }` wrapper attrset is forced, and (4) `builtins.listToAttrs` allocates yet another attrset and sorts all N keys in O(N log N) time.

In **C++ Nix**, when keys are preserved, direct `builtins.mapAttrs` cuts **56%–98% of GC allocations** and **95%–99.9% of thunks** because C++ Nix reuses the input attrset's sorted key array directly. Even when keys are renamed, inlining `{ name = ...; value = ...; }` inside `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs ...))` removes curried `lib.nameValuePair` closures and cuts **13%–47% of allocations** and **50% of `Env` frames**. In **`iets`**, this rule is amplified because bump-allocated worker arenas retain every discarded intermediate attrset, list, and `{ name; value; }` record until evaluation finishes.

## Before (slow)

```nix
# Preserving keys unnecessarily via list round-trip
builtins.listToAttrs (lib.mapAttrsToList (k: v: lib.nameValuePair k (v + 1)) attrs)

# Renaming keys with curried nameValuePair overhead
builtins.listToAttrs (lib.mapAttrsToList (k: v: lib.nameValuePair "pkg-${k}" v.out) attrs)
```

## After (fast)

```nix
# Preserving keys: single native C++ mapAttrs pass
builtins.mapAttrs (k: v: v + 1) attrs

# Renaming keys: avoid mapAttrsToList + curried nameValuePair closures
builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (k: v: { name = "pkg-${k}"; value = v.out; }) attrs))
```

## When to ignore / Edge cases

- **Duplicate renamed keys**: If a key-renaming callback can map two distinct input keys to the *same* output `name`, `builtins.listToAttrs` keeps the first occurrence in sorted key order — the inlined `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs ...))` preserves this exact order and semantics.
- **Value laziness**: Both `builtins.mapAttrs` and `builtins.listToAttrs` keep attribute values lazy until selected.
- Suppress specific cases with `# nixperf: ignore[PERF129]`.

## See also

[PERF010](#perf010), [PERF034](#perf034), [PERF057](#perf057), [PERF125](#perf125)
