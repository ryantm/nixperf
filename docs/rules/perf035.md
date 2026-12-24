# PERF035: `lib.genAttrs (attrNames s) ...` rebuilds attrset via `listToAttrs` instead of `builtins.mapAttrs` {#perf035}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF035` |
| **Slug** | `gen-attrs-of-attr-names` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF035]` |

## Overview

`lib.genAttrs (builtins.attrNames s) (k: ...)` allocates a key list, N `{ name; value; }` records, repeated `s.${k}` lookups, and re-sorts bindings via `listToAttrs`.

## Why this is slow

`lib.genAttrs names f` builds `{ name; value; }` pairs for each name and calls `listToAttrs` to sort them. When `names` comes from `builtins.attrNames s`, the keys are already sorted in `s` and `builtins.mapAttrs` maps directly over `s` in O(n) C++.

**Evaluation impact:** Measured across n=5..500: **51%–58% less GC allocation**, **79%–96% fewer thunks**, and up to **18% less CPU**.

## Bad

```nix
lib.genAttrs (builtins.attrNames cmds) (k: mkWrapper k cmds.${k})
```

## Good

```nix
builtins.mapAttrs (k: v: mkWrapper k v) cmds
```

## How to fix

Replace with `builtins.mapAttrs (k: v: ...) s` (substituting `s.${k}` with `v`). Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Exact same keys and laziness as `genAttrs (attrNames s)`.

## Related

[PERF010](#perf010), [PERF029](#perf029), [PERF034](#perf034)
