# PERF034: `lib.mapAttrs'` keeping the same attribute name instead of native `builtins.mapAttrs` {#perf034}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF034` |
| **Slug** | `map-attrs-prime-same-key` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF034]` |

## Overview

`lib.mapAttrs' (k: v: lib.nameValuePair k expr) s` (or `{ name = k; value = expr; }`) allocates N `{ name; value; }` attrsets and re-sorts bindings with `listToAttrs` even though keys do not change.

## Why this is slow

`lib.mapAttrs'` is implemented as `listToAttrs (attrValues (mapAttrs f s))`. When the returned `name` is identical to the input key `k`, the extra `nameValuePair` attrsets, `attrValues` list, and `listToAttrs` re-sort are completely redundant.

**Evaluation impact:** Measured across n=5..500: **63%–70% less GC allocation**, **79%–96% fewer thunks**, and **10%–44% less CPU**.

## Bad

```nix
lib.mapAttrs' (k: v: lib.nameValuePair k (f v)) attrs
```

## Good

```nix
builtins.mapAttrs (k: v: f v) attrs
```

## How to fix

Replace with `builtins.mapAttrs (k: v: expr) attrs`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Only applies when the key is returned unchanged; keep `lib.mapAttrs'` when renaming keys.

## Related

[PERF010](#perf010), [PERF035](#perf035)
