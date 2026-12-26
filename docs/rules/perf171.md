# PERF171 — Nested inline-lambda `mapAttrs` allocates an intermediate attrset {#perf171}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF171` |
| **Slug** | `nested-inline-map-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF171]` |

## Why it hurts

Nesting two `builtins.mapAttrs` calls (`builtins.mapAttrs (k: v: body1) (builtins.mapAttrs (k: v: body2) s)`) constructs a complete throwaway intermediate `Bindings` attrset of size $n$ (copying every attribute name symbol and allocating $n$ intermediate value thunks), then immediately walks it again to build the final attrset and dispatch $n$ more outer closures.

- **C++ Nix**: Fusing both inline lambdas into a single `builtins.mapAttrs` eliminates the throwaway attrset and halves closure evaluation, cutting **50% of GC allocations, thunks, `Env` frames, Nix function calls, and lookups** uniformly across all attrset sizes.
- **`iets` (amplified)**: In `iets`, the entire intermediate attrset and its $n$ thunks are never reclaimed mid-evaluation, so fusing removes a full copy of the attrset from permanent bump-arena RSS ([RT031](#rt031)).

## Before (slow)

```nix
builtins.mapAttrs (k: v: v + 1) (builtins.mapAttrs (k: v: v * 2) counts)
```

## After (fast)

```nix
builtins.mapAttrs (k: v: (v * 2) + 1) counts
```

## When to ignore / Edge cases

- **Single-use value requirement**: `PERF171` only matches when the outer value parameter `v` is referenced at most once in `body1` (and key names are compatible without variable capture), preventing accidental recomputation of `body2`. If `v` is referenced multiple times, fuse manually with `builtins.mapAttrs (k: v0: let v = ...; in ...) s`.
- **Distinct outer/inner key bindings**: When both lambdas use different non-`_` key parameter names, `nixperf` skips auto-rewriting to avoid capture; you can still fuse them manually under a single key name.
- **Lazy unused attributes**: Even if only a subset of keys are ever forced, fusing still eliminates the entire intermediate attrset shell and half the thunk wrappers. Suppress with `# nixperf: ignore[PERF171]`.

## See also

[PERF067](#perf067), [PERF133](#perf133), [PERF170](#perf170), [PERF183](#perf183), [PERF239](#perf239), [RT031](#rt031)
