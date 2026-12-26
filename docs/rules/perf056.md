# PERF056 — `mapAttrsToList` over `filterAttrs` ignores keys and allocates two throwaway attrsets {#perf056}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF056` (`map-attrs-to-list-filter-attrs-unused-key`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF056]` |

## Why it hurts

Chaining `lib.mapAttrsToList (_: v: body) (lib.filterAttrs (_: v: pred) s)` when neither lambda uses the attribute key constructs two entire intermediate attribute sets only to throw all keys away.

- **C++ Nix:**
  1. `lib.filterAttrs` calls `builtins.attrNames s`, allocates `{ name; value; }` attrsets via `concatMap`, and re-sorts bindings in `builtins.listToAttrs` to create a filtered attrset.
  2. `lib.mapAttrsToList` calls `builtins.mapAttrs` to allocate a *second* mapped attrset with duplicated keys, then immediately discards those keys via `builtins.attrValues`.
  Extracting `builtins.attrValues s` once and running native C++ `builtins.filter` + `builtins.map` eliminates both throwaway attrsets and all pure-Nix `listToAttrs` overhead.
- **`iets`:** Eliminates both dead intermediate attrsets, the `{ name; value; }` pair records, and the `attrNames` list from bump-allocated worker arenas where dead intermediates are never reclaimed.

Measured across `n = 5..2000`: **21%–83% fewer GC allocations** and **34%–85% fewer thunks**. Appears **11 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
lib.mapAttrsToList (_: v: v.pname) (lib.filterAttrs (_: v: v.enable) services)
```

## After (fast)

```nix
builtins.map (v: v.pname) (builtins.filter (v: v.enable) (builtins.attrValues services))
```

## When to ignore / Edge cases

- **Identity mapping:** When `body` is just `v` (`lib.mapAttrsToList (_: v: v) ...`), `builtins.map` drops out completely leaving `builtins.filter (v: pred) (builtins.attrValues s)` (handled automatically by `nixperf lint -fix`).
- **Order preservation:** `builtins.attrValues` yields values in sorted attribute-name order, matching `lib.filterAttrs` + `lib.mapAttrsToList` identically.
- **Lazy values:** `builtins.attrValues` does not force attribute values; only `pred` forces the fields it inspects, preserving laziness identically to `filterAttrs`. Suppress exceptions with `# nixperf: ignore[PERF056]`.

## See also

[PERF030](#perf030), [PERF033](#perf033), [PERF047](#perf047), [PERF113](#perf113), [RT031](#rt031)
