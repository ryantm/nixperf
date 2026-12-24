# PERF073: `lib.findFirst pred null xs != null` scans via pure-Nix `foldl'` instead of short-circuiting `builtins.any`/`builtins.elem` {#perf073}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF073` |
| **Slug** | `find-first-null-check` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF073]` |

## Overview

Checking whether a list contains an element matching `pred` by writing `lib.findFirst pred null xs != null` (or `== null`) uses a pure-Nix `foldl'` wrapper instead of short-circuiting C++ `builtins.any` or `builtins.elem`.

## Why this is slow

`lib.findFirst` is implemented in pure Nix over `foldl'` (which does not short-circuit in C++). Comparing its result to `null` evaluates through the entire list and allocates a thunk per element, whereas `builtins.elem` and `builtins.any` stop immediately at the first match inside C++.

**Evaluation impact:** Measured across n=5..2000: **32%–92% less GC allocation** and **91%–99.6% fewer thunks**.

## Bad

```nix
lib.findFirst (c: "/" == c) null chars == null
lib.findFirst ({ supportedFeatures, ... }: supportedFeatures == [ "silent" ]) null scripts != null
```

## Good

```nix
!(builtins.elem "/" chars)
builtins.any ({ supportedFeatures, ... }: supportedFeatures == [ "silent" ]) scripts
```

## How to fix

Replace equality checks with `builtins.elem target xs` (or `!(builtins.elem ...)`), and general predicates with `builtins.any pred xs`. Safe deterministic rewrite via `nixperf lint -fix` when `null` cannot match `pred`.

## Caveats

If the input list can contain `null` elements that themselves satisfy `pred`, `findFirst pred null xs` returns `null` even on a match; `nixperf` only marks the fix safe when `pred` cannot match `null` (non-null literal equality or attrset formal parameters).

## Related

[PERF006](#perf006), [PERF007](#perf007), [PERF036](#perf036)
