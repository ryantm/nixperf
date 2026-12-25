# PERF178: `lib.findFirst (x: x == "lit") def xs` scans in pure Nix instead of C++ `builtins.elem` {#perf178}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF178` |
| **Slug** | `find-first-eq-literal-over-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF178]` |

## Overview

`lib.findFirst` walks the list with pure-Nix `foldr` and per-element closure dispatches. When searching for a constant string literal (`x: x == "lit"`), native C++ `builtins.elem` avoids all pure-Nix closures and thunks.

## Why this is slow

Replacing `lib.findFirst (x: x == "lit") def xs` with `if builtins.elem "lit" xs then "lit" else def` eliminates **up to 100% of GC allocations**, **99.8% of thunks**, **100% of `Env` frames and Nix calls**, and **98%–100% of lookups**.

## Bad

```nix
lib.findFirst (x: x == "target") null xs
```

## Good

```nix
if builtins.elem "target" xs then "target" else null
```

## How to fix

Run `nixperf lint -fix` or use `builtins.elem` directly.

## Related

[PERF134](#perf134), [PERF147](#perf147)
