# PERF036: `any (x: x == target)` invokes Nix lambdas instead of native `builtins.elem` {#perf036}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF036` |
| **Slug** | `any-eq-or-all-neq-over-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF036]` |

## Overview

Testing membership with `builtins.any (x: x == target) xs` dispatches a Nix lambda closure on every element instead of running C++ `builtins.elem` (or `builtins.hasAttr` on `builtins.attrNames s`). See [PERF134](#perf134) for `builtins.all (x: x != target) xs`.

## Why this is slow

`builtins.elem target xs` performs the equality loop entirely in C++ without allocating a closure environment or invoking a Nix lambda on each element.

**Evaluation impact:** Measured across n=5..500: **45%–75% less GC allocation** and up to **38% less CPU**.

## Bad

```nix
builtins.any (x: x == target) items
builtins.any (k: k == "debug") (builtins.attrNames cfg)
```

## Good

```nix
builtins.elem target items
builtins.hasAttr "debug" cfg
```

## How to fix

Replace with `builtins.elem target xs` (or `builtins.hasAttr target s` on `attrNames`). Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Exact same Nix equality semantics and short-circuiting behavior.

## Related

[PERF006](#perf006), [PERF028](#perf028), [PERF037](#perf037), [PERF134](#perf134)
