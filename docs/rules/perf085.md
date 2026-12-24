# PERF085: `lib.recursiveUpdate` with a shallow non-attrset RHS runs pure-Nix recursion instead of `//` {#perf085}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF085` |
| **Slug** | `recursive-update-shallow-rhs` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF085]` |

## Overview

`lib.recursiveUpdate lhs rhs` recurses in pure Nix over every attribute in `rhs` checking `isAttrs` on both sides. When `rhs` is `{ }` or a shallow attrset literal whose values are all provably non-attrsets (strings, ints, floats, bools, `null`, lists, paths, lambdas), native C++ `lhs // rhs` is 100% semantically identical.

## Why this is slow

Benchmarked across `n = 5..2000` calls:
- **-66.7% to -99.9% GC allocations**
- **-91.0% to -100.0% thunks**
- **~1.9x faster CPU** at `n = 2000` (24.9 ms → 13.3 ms)

Even when `lhs.k` is a nested attrset, if `rhs.k` is a scalar/list/lambda, `lib.recursiveUpdate` overwrites `lhs.k` directly — matching `lhs // rhs` exactly.

## Bad

```nix
lib.recursiveUpdate base { enable = true; port = 8080; tags = [ "a" ]; }
```

## Good

```nix
base // { enable = true; port = 8080; tags = [ "a" ]; }
```

## How to fix

Replace shallow `lib.recursiveUpdate lhs rhs` with `lhs // rhs` (or `lhs` when `rhs` is `{ }`). Safe deterministic auto-fix via `nixperf lint -fix` (skips any multi-segment path like `a.b = 1` or any value that might evaluate to an attrset).

## Related

[PERF002](#perf002), [PERF004](#perf004), [PERF061](#perf061)
