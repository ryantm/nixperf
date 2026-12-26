# PERF075 — `filter (x: x != null) (map (x: if cond then expr else null) xs)` allocates null sentinels before filtering {#perf075}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF075` (`filter-nonnull-of-map-if`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix` when `expr` is provably non-null) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF075]` |

## Why it hurts

Mapping a list with `x: if cond then expr else null` and then stripping sentinels via `builtins.filter (x: x != null)` allocates an `N`-element intermediate list populated with `null` entries just to discard them on the next pass.

- **C++ Nix:** `builtins.map` allocates a full `N`-element array plus `N` conditional thunks; `builtins.filter` then forces all `N` thunks, invokes a second lambda `x: x != null` per element, and allocates a second list. Filtering first (`builtins.filter (x: cond) xs`) eliminates the sentinel pass entirely (and drops `builtins.map` altogether when `expr` is `x`).
- **`iets`:** Because bump-allocated worker arenas do not free dead intermediates during evaluation, the `N`-element sentinel-filled list and its `N` conditional thunks permanently inflate arena RSS (`RT031`).

Measured across `n = 5..2000`: **29%–40% fewer GC allocations** for identity projections and **13%–19% fewer GC allocations** when mapping non-null expressions. Occurs in `nixpkgs` (e.g., `portmaster.nix`) with 100% precision.

## Before (slow)

```nix
{
  positive = builtins.filter (x: x != null) (builtins.map (x: if x > 0 then x else null) xs);
  okNames = builtins.filter (x: x != null) (builtins.map (x: if x.ok then x.name else null) records);
}
```

## After (fast)

```nix
{
  positive = builtins.filter (x: x > 0) xs;
  okNames = builtins.map (x: x.name) (builtins.filter (x: x.ok) records);
}
```

## When to ignore / Edge cases

- **Nullable `expr` branch:** If `expr` itself can evaluate to `null` even when `cond` is `true`, dropping `x != null` would retain those `null` elements in the output. `nixperf lint -fix` therefore only marks the rewrite safe when `expr` is provably non-null (for instance, a non-null literal, attrset/list literal, or string interpolation).
- **Laziness:** In `builtins.map (x: expr) (builtins.filter (x: cond) xs)`, `expr` is never forced until a caller demands elements of the output list — strictly lazier than forcing `expr` during `x != null`.
- Suppress exceptions with `# nixperf: ignore[PERF075]`.

## See also

[PERF043](#perf043), [PERF048](#perf048), [PERF069](#perf069), [RT031](#rt031)
