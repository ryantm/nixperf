# PERF005: Linear `elem` scan inside list/attrset traversal {#perf005}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF005` |
| **Slug** | `elem-in-loop` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF005]` |

## Overview

Calling `builtins.elem` or `lib.elem` inside `map`, `filter`, `concatMap`, `foldl'`, `any`, or `all` performs an O(m) linear scan on every element.

## Why this is slow

`builtins.elem` compares elements sequentially from index 0 to `m - 1`. Nesting it inside a traversal of `n` items produces O(n * m) comparisons, which quickly becomes a hotspot on package lists, module lists, or test filters.

**Evaluation impact:** O(n * m) evaluation time on large collections.

## Bad

```nix
builtins.filter (x: builtins.elem x allowed) items
```

## Good

```nix
let
  allowedSet = builtins.listToAttrs (
    builtins.map (k: { name = k; value = true; }) allowed
  );
in
builtins.filter (x: allowedSet ? ${x}) items
```

## How to fix

When elements are strings without context, convert the searched list into an attrset once outside the loop (`builtins.listToAttrs` or `lib.genAttrs`) and test `set ? ${x}` in O(log m). For attrset keys, use `builtins.intersectAttrs` or `builtins.removeAttrs` directly.

## Caveats

Attrset keys can only be strings without string context. For polymorphic lists (integers, derivations, attrsets, or strings with context), `elem` cannot be replaced by an attrset lookup; suppress with `# nixperf: ignore[PERF005]`.

## Related

[PERF009](#perf009), [RT010](#rt010)
