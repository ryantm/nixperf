# PERF125: `lib.concatMapAttrs` returning single `{ ${k} = ...; }` instead of `builtins.mapAttrs` / `lib.filterAttrs` {#perf125}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF125` |
| **Slug** | `concat-map-attrs-over-map-or-filter` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF125]` |

## Overview

Calling `lib.concatMapAttrs (k: v: { ${k} = expr; }) s` or `lib.concatMapAttrs (k: v: lib.optionalAttrs cond { ${k} = expr; }) s` (or `if cond then { ${k} = expr; } else { }`) emits at most one entry under the original key `k`.

## Why this is slow

`lib.concatMapAttrs` allocates a brand-new singleton attrset for every key in `s`, extracts all singleton sets via `builtins.attrValues`, and merges them back together via `builtins.zipAttrsWith`. Native `builtins.mapAttrs` (and `lib.filterAttrs` for conditional entries) eliminates **69%–99% of GC allocations**, **70%–100% of thunks**, and **50%–75% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.concatMapAttrs (n: v: { ${n} = v.package; }) charts
```

```nix
lib.concatMapAttrs (k: v: lib.optionalAttrs (v != null) { ${k} = v; }) env
```

## Good

```nix
builtins.mapAttrs (n: v: v.package) charts
```

```nix
lib.filterAttrs (k: v: v != null) env
```

## How to fix

Run `nixperf lint -fix` or replace single-key `lib.concatMapAttrs` with `builtins.mapAttrs`, `lib.filterAttrs`, or `builtins.mapAttrs ... (lib.filterAttrs ... s)`.

## Related

[PERF034](#perf034), [PERF113](#perf113), [PERF129](#perf129)
