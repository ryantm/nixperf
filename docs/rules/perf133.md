# PERF133: `mapAttrs` / `mapAttrs'` over `lib.genAttrs` allocates and sorts an intermediate attrset twice {#perf133}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF133` |
| **Slug** | `map-attrs-of-gen-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF133]` |

## Overview

Passing `lib.genAttrs xs f` into `builtins.mapAttrs` or `lib.mapAttrs'` constructs an attrset from `xs` via `builtins.listToAttrs` and immediately discards it to construct a second attrset.

## Why this is slow

`lib.genAttrs` maps `xs` into `{ name; value; }` records and sorts them via `builtins.listToAttrs`. Wrapping it in `mapAttrs'` extracts `builtins.attrNames`, looks up every value, allocates `{ name; value; }` records again, and calls `listToAttrs` a second time. Fusing both into a single `builtins.listToAttrs (builtins.map ... xs)` pass cuts **33%–90% of GC allocations** and **75%–80% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.mapAttrs' (n: lib.nameValuePair "nixos-${n}") (lib.genAttrs hosts mkHost)
```

## Good

```nix
builtins.listToAttrs (builtins.map (n: { name = "nixos-${n}"; value = mkHost n; }) hosts)
```

## How to fix

Run `nixperf lint -fix` or fuse `mapAttrs`/`mapAttrs'` over `lib.genAttrs` into a single `builtins.listToAttrs (builtins.map ... xs)` pass.

## Related

[PERF035](#perf035), [PERF057](#perf057), [PERF113](#perf113), [PERF129](#perf129)
