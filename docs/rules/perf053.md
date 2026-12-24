# PERF053: Folding `builtins.removeAttrs` one key at a time instead of a single bulk call {#perf053}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF053` |
| **Slug** | `fold-remove-attrs` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF053]` |

## Overview

Removing a list of attribute names by folding `builtins.removeAttrs acc [ k ]` one key at a time copies the entire attribute set binding array on every removed key.

## Why this is slow

Attribute sets in Nix are stored as sorted contiguous arrays of bindings. Each call to `builtins.removeAttrs acc [ k ]` allocates a new array of size `|acc| - 1` and copies all surviving bindings. Folding over `m` keys on an `n`-key attribute set takes O(n * m) copies, whereas `builtins.removeAttrs s keys` removes all `m` keys in a single C++ pass.

**Evaluation impact:** Measured across n=5..500: **up to 90.5% less GC allocation** (10.5x less memory at n=500) and **15%–25% fewer thunks**.

## Bad

```nix
builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) attrs dropKeys
```

## Good

```nix
builtins.removeAttrs attrs dropKeys
```

## How to fix

Pass the entire list of keys directly to `builtins.removeAttrs s keys`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF002](#perf002), [PERF031](#perf031)
