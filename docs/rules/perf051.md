# PERF051: Checking `lib.count pred xs == 0` / `> 0` instead of short-circuiting `builtins.any` {#perf051}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF051` |
| **Slug** | `count-zero-check` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF051]` |

## Overview

Checking `lib.count pred xs > 0`, `lib.count pred xs != 0`, `lib.count pred xs >= 1`, or `lib.count pred xs == 0` evaluates `pred` across the entire list just to ask whether at least one element matches.

## Why this is slow

`lib.count` is implemented in pure Nix as `builtins.foldl' (c: x: if pred x then c + 1 else c) 0`. Even if the very first element matches `pred`, `lib.count` strictly traverses every remaining element of the list. Native `builtins.any pred xs` short-circuits on the first `true` match in O(1) best-case time.

**Evaluation impact:** Measured across n=5..2000: **67%–97% less GC allocation** and **~95% fewer thunks**.

## Bad

```nix
if lib.count (x: lib.isList x) versionSplit > 0 then ... else ...
lib.count isNull items == 0
```

## Good

```nix
if builtins.any (x: lib.isList x) versionSplit then ... else ...
!(builtins.any isNull items)
```

## How to fix

Replace `lib.count pred xs > 0` / `!= 0` / `>= 1` with `builtins.any pred xs`, and `lib.count pred xs == 0` / `< 1` with `!(builtins.any pred xs)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF006](#perf006), [PERF028](#perf028)
