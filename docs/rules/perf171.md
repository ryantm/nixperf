# PERF171: Nested inline-lambda `mapAttrs (k: v: ...) (mapAttrs (k: v: ...) s)` allocates an intermediate attrset {#perf171}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF171` |
| **Slug** | `nested-inline-map-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF171]` |

## Overview

Nesting two inline-lambda `mapAttrs` calls (`builtins.mapAttrs (k: v: body1) (builtins.mapAttrs (k: v: body2) s)`) where `v` is referenced at most once allocates a throwaway intermediate attribute set and doubles closure dispatches.

## Why this is slow

Fusing both inline lambdas into one `builtins.mapAttrs` eliminates **50% of GC allocations, thunks, `Env` frames, Nix function calls, and lookups** across all attrset sizes.

## Bad

```nix
builtins.mapAttrs (k: v: v + 1) (builtins.mapAttrs (k: v: v * 2) s)
```

## Good

```nix
builtins.mapAttrs (k: v: (v * 2) + 1) s
```

## How to fix

Run `nixperf lint -fix` or fuse both inline lambdas into a single `builtins.mapAttrs`.

## Related

[PERF067](#perf067), [PERF133](#perf133), [PERF170](#perf170)
