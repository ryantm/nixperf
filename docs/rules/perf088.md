# PERF088: `builtins.sort` comparator invokes pure-Nix parsing/allocation on every comparison {#perf088}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF088` |
| **Slug** | `expensive-sort-comparator` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF088]` |

## Overview

Invoking pure-Nix string/regex/I/O operations (`lib.splitString`, `builtins.split`, `builtins.match`, `lib.toLower`, `lib.toUpper`, `builtins.replaceStrings`, `builtins.readFile`, `builtins.fromJSON`, `builtins.fromTOML`) inside a `builtins.sort` comparator recomputes the derived sort key $O(n \log n)$ times instead of $O(n)$ times.

*(Note: native C++ comparators like `lib.versionOlder` / `builtins.compareVersions` are intentionally not flagged because they benchmark faster directly than a Schwarzian `splitVersion` wrapper.)*

## Why this is slow

Benchmarked for `lib.splitString` inside `builtins.sort` vs a Schwarzian decorate-sort-undecorate transform (`n = 10..200`):
- **-25.0% to -96.5% GC allocations**
- **-34.2% to -70.5% thunks**

## Bad

```nix
builtins.sort (a: b:
  builtins.elemAt (lib.splitString "-" a) 1
  < builtins.elemAt (lib.splitString "-" b) 1
) items
```

## Good

```nix
let
  decorated = builtins.map (v: {
    inherit v;
    k = builtins.elemAt (lib.splitString "-" v) 1;
  }) items;
in
builtins.map (x: x.v) (builtins.sort (a: b: a.k < b.k) decorated)
```

## How to fix

Precompute each element's sort key once via `builtins.map` (Schwarzian transform), sort by the precomputed key, and unwrap the original values with `builtins.map (x: x.v)`.

## Related

[PERF052](#perf052)
