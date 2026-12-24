# PERF047: `lib.concatMapAttrsStringSep` ignores the attribute key and allocates a throwaway attrset {#perf047}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF047` |
| **Slug** | `concat-map-attrs-string-sep-unused-key` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF047]` |

## Overview

`lib.concatMapAttrsStringSep sep (_: v: body) s` discards the attribute key while routing through `mapAttrsToList` / `builtins.mapAttrs`.

## Why this is slow

`lib.concatMapAttrsStringSep` calls `builtins.concatStringsSep sep (builtins.attrValues (builtins.mapAttrs f set))`. When `f` ignores the key, `builtins.mapAttrs` still allocates a brand-new intermediate attribute set copying every key binding just to immediately discard the keys via `builtins.attrValues`. Mapping over `builtins.attrValues s` directly avoids allocating the throwaway attribute set.

**Evaluation impact:** Measured across n=5..2000: **12%–76% less GC allocation** and **up to 85% fewer thunks**.

## Bad

```nix
lib.concatMapAttrsStringSep "\n" (_: grammar: grammar.text) grammars
```

## Good

```nix
builtins.concatStringsSep "\n" (builtins.map (grammar: grammar.text) (builtins.attrValues grammars))
```

## How to fix

Replace with `builtins.concatStringsSep sep (builtins.map (v: body) (builtins.attrValues s))` (or `builtins.concatStringsSep sep (builtins.attrValues s)` when `body` is simply `v`). Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF030](#perf030), [PERF049](#perf049)
