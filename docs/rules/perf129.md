# PERF129: `builtins.listToAttrs (lib.mapAttrsToList ...)` rebuilds an attrset through an intermediate list {#perf129}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF129` |
| **Slug** | `list-to-attrs-of-map-attrs-to-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF129]` |

## Overview

Wrapping `lib.mapAttrsToList` inside `builtins.listToAttrs` builds an intermediate mapped attrset, extracts its values into a list of `{ name; value; }` attrsets, and re-sorts them into another attrset.

## Why this is slow

- When the key `k` is preserved (`name = k`), `builtins.mapAttrs (k: v: expr) s` avoids the intermediate list, per-entry `{ name; value; }` records, and `listToAttrs` sorting — cutting **56%–98% of GC allocations** and **95%–99.9% of thunks**.
- When renaming keys with curried `lib.nameValuePair`, inlining `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (k: v: { name = ...; value = ...; }) s))` eliminates `lib.mapAttrsToList` and `lib.nameValuePair` closure overhead — cutting **13%–47% of GC allocations** and **50% of `Env` frames and calls**.

## Bad

```nix
builtins.listToAttrs (lib.mapAttrsToList (k: v: lib.nameValuePair k (v + 1)) attrs)
```

## Good

```nix
builtins.mapAttrs (k: v: v + 1) attrs
```

## How to fix

Run `nixperf lint -fix` or use `builtins.mapAttrs` when keys are unchanged (or inline `{ name = ...; value = ...; }` inside `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs ...))` when renaming).

## Related

[PERF010](#perf010), [PERF034](#perf034), [PERF057](#perf057), [PERF125](#perf125)
