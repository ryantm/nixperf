# PERF157: `lib.min` / `lib.max` inside a traversal loop allocates curried closures per element {#perf157}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF157` |
| **Slug** | `lib-min-max-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF157]` |

## Overview

`lib.min` (`x: y: if x < y then x else y`) and `lib.max` (`x: y: if x > y then x else y`) are pure-Nix curried lambdas. Calling them on simple operands inside a hot loop allocates two `Env` frames and function calls per element.

## Why this is slow

Inlining loop-body `lib.min` / `lib.max` on pure atoms or simple attribute selects eliminates **21%–96% of GC allocations**, **12%–85% of thunks**, and **67% of `Env` frames and Nix function calls**.

## Bad

```nix
builtins.foldl' (acc: x: lib.max acc x) 0 xs
```

## Good

```nix
builtins.foldl' (acc: x: if acc > x then acc else x) 0 xs
```

## How to fix

Run `nixperf lint -fix` or inline the comparison with `if ... then ... else ...`.

## Related

[PERF068](#perf068), [PERF115](#perf115), [PERF127](#perf127)
