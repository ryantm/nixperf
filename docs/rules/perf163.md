# PERF163: Constant-boolean `lib.mkIf true` or dead `lib.mkIf false` branch in `lib.mkMerge` {#perf163}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF163` |
| **Slug** | `mk-if-const-bool` |
| **Severity** | `info` |
| **Category** | `nixos` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF163]` |

## Overview

Wrapping a NixOS/Home Manager module definition in `lib.mkIf true body` or retaining `lib.mkIf false ...` branches inside `lib.mkMerge` forces `lib.evalModules` to allocate, traverse, and discharge unnecessary conditional module nodes.

## Why this is slow

Measured inside `lib.evalModules`, removing constant `mkIf true` wrappers and dead `mkIf false` branches inside `mkMerge` eliminates **11%–34% of GC allocations**, **8%–28% of thunks**, **16%–30% of `Env` frames**, and **18%–32% of Nix function calls**.

## Bad

```nix
lib.mkMerge [ (lib.mkIf false { a = 1; }) (lib.mkIf true { b = 2; }) ]
```

## Good

```nix
{ b = 2; }
```

## How to fix

Run `nixperf lint -fix` or unwrap `lib.mkIf true` and drop dead `lib.mkIf false` branches from `lib.mkMerge`.

## Related

[PERF084](#perf084), [PERF116](#perf116), [PERF145](#perf145)
