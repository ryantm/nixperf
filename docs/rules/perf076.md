# PERF076: No-op or redundant collection transform {#perf076}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF076` |
| **Slug** | `identity-collection-transform` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF076]` |

## Overview

Applying redundant or identity collection transformations allocates unnecessary copies and thunks:

- `builtins.map (x: x) xs` / `builtins.map lib.id xs` → `xs`
- `builtins.mapAttrs (_: v: v) s` → `s`
- `builtins.concatLists [ ]` / `builtins.concatLists [ xs ]` → `[ ]` / `xs`
- `builtins.length (builtins.map f xs)` / `length (sort cmp xs)` / `length (reverseList xs)` → `builtins.length xs`
- `builtins.length (lib.stringToCharacters s)` → `builtins.stringLength s`
- `builtins.attrNames (builtins.mapAttrs f s)` → `builtins.attrNames s`
- `builtins.hasAttr k (builtins.mapAttrs f s)` / `(builtins.mapAttrs f s) ? k` → `builtins.hasAttr k s` / `s ? k`
- `builtins.elem x (lib.unique/sort/reverseList ...)` / `builtins.any`/`all` over `unique`/`sort`/`reverseList` → drop redundant inner transform
- `builtins.toString "literal"` / `builtins.toString 42` → `"literal"` / `"42"`
- `builtins.replaceStrings [ ] [ ] s` / `builtins.replaceStrings [ "a" ] [ "a" ] s` → `s`
- `lib.removePrefix "" s` / `lib.removeSuffix "" s` → `s`
- `lib.sublist start 0 xs` → `[ ]`
- `lib.attrVals (builtins.attrNames s) s` → `builtins.attrValues s`

## Why this is slow

Each of these wrappers allocates a brand-new list or attribute set (and per-element thunks or key lookups) without changing the resulting value or length.

**Evaluation impact:** Measured across n=5..2000:
- `map (x: x) xs` → `xs`: **42%–50% less GC allocation**, **50% fewer thunks**.
- `mapAttrs (_: v: v) s` → `s`: **11%–30% less GC allocation**.
- `length (map f xs)` → `length xs`: **37%–90% less GC allocation**, **33% fewer thunks**.
- `attrVals (attrNames s) s` → `attrValues s`: **17%–72% less GC allocation**, **up to 86% fewer thunks**.
- `concatLists [ xs ]` → `xs`: **67% fewer thunks**.

## Bad

```nix
builtins.map (x: x) items
builtins.mapAttrs (_: v: v) attrs
builtins.concatLists [ features ]
builtins.length (builtins.map (d: d.path) devices)
lib.attrVals (builtins.attrNames attrs) attrs
```

## Good

```nix
items
attrs
features
builtins.length devices
builtins.attrValues attrs
```

## How to fix

Remove the redundant transform or replace `lib.attrVals (builtins.attrNames s) s` with `builtins.attrValues s`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF029](#perf029), [PERF030](#perf030), [PERF049](#perf049)
