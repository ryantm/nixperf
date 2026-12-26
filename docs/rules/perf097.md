# PERF097 — `mapAttrsToList`/`foldlAttrs`/`concatMapAttrsStringSep` ignores the attribute value instead of iterating `builtins.attrNames` {#perf097}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF097` (`unused-value-attrset-traversal`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF097]` |

## Why it hurts

`lib.mapAttrsToList` is defined as `f: attrs: attrValues (mapAttrs f attrs)`—it allocates a brand-new intermediate attribute set of size N only to extract its values and throw the attrset away. Likewise, `lib.concatMapAttrsStringSep` allocates a throwaway attrset via `mapAttrs`, and `lib.foldlAttrs` iterates `attrNames attrs` in pure Nix while performing an O(log N) `attrs.${name}` lookup and passing an unused value argument on every iteration.

When the callback ignores the value parameter (`k: _: ...`), operating directly on `builtins.attrNames attrs` via `builtins.map`, `builtins.concatMap`, `builtins.foldl'`, or `builtins.concatStringsSep` skips the intermediate attrset and redundant lookups completely—cutting GC allocations by 9%–100%, thunks by 28%–99.9%, and closure `Env` frames by 33%–50% in C++ Nix, while avoiding permanent throwaway attrset allocations in `iets`.

## Before (slow)

```nix
lib.mapAttrsToList (name: _: "service-${name}") services
```

## After (fast)

```nix
builtins.map (name: "service-${name}") (builtins.attrNames services)
```

## When to ignore / Edge cases

- **Laziness equivalence**: Neither `lib.mapAttrsToList (k: _: body) s` nor `builtins.map (k: body) (builtins.attrNames s)` forces the attribute values of `s`, and both iterate in identical sorted `attrNames` order.
- **Identity case**: `lib.mapAttrsToList (k: _: k) s` collapses directly to `builtins.attrNames s` (and `concatLists (mapAttrsToList (k: _: ...) s)` fuses into `builtins.concatMap (k: ...) (builtins.attrNames s)`).
- **Unused key instead of unused value**: See [PERF030](#perf030), [PERF046](#perf046), and [PERF047](#perf047) for the symmetric `(_: v: ...)` cases using `builtins.attrValues`.
- Suppress with `# nixperf: ignore[PERF097]`.

## See also

[PERF030](#perf030), [PERF046](#perf046), [PERF047](#perf047), [RT009](#rt009), [RT016](#rt016)
