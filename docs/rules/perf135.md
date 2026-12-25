# PERF135: `elem val (map f xs)` allocates the entire mapped list before scanning instead of short-circuiting `builtins.any` {#perf135}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF135` |
| **Slug** | `elem-of-map-over-any` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF135]` |

## Overview

Calling `builtins.elem val (builtins.map f xs)` constructs an entire N-element mapped list and per-element thunk array before `builtins.elem` inspects even the first element.

## Why this is slow

Replacing `elem val (map (x: expr) xs)` with `builtins.any (x: expr == val) xs` allocates zero intermediate lists and short-circuits on the first match — eliminating **100% of GC allocations and 50% of thunks** on early matches, and **33%–100% of GC allocations and 67% of thunks** even on a full miss.

## Bad

```nix
builtins.elem pname (builtins.map (pkg: pkg.pname) buildInputs)
```

## Good

```nix
builtins.any (pkg: pkg.pname == pname) buildInputs
```

## How to fix

Run `nixperf lint -fix` or rewrite to short-circuiting `builtins.any (x: f x == val) xs`.

## Related

[PERF006](#perf006), [PERF102](#perf102), [PERF134](#perf134)
