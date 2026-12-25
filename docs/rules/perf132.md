# PERF132: `lib.drop 1 xs` runs pure-Nix `genList` + `elemAt` instead of C++ `builtins.tail` {#perf132}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF132` |
| **Slug** | `lib-drop-one-over-tail` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF132]` |

## Overview

`lib.drop 1 xs` drops the first element of a list by calling pure-Nix `lib.sublist` (`builtins.genList (i: builtins.elemAt xs (i + 1)) (len - 1)`).

## Why this is slow

Unlike C++ `builtins.tail xs`, which performs a single pointer-array slice copy with zero thunks, `lib.drop 1 xs` allocates a `genList` closure and $n - 1$ `elemAt` index thunks — costing **65%–89% extra GC allocations** and **100% avoidable thunks, `Env` frames, and Nix function calls**.

This rule is advisory (not auto-fixed) because `lib.drop 1 [ ]` returns `[ ]` whereas `builtins.tail [ ]` throws an evaluation error.

## Bad

```nix
lib.drop 1 parts
```

## Good

```nix
builtins.tail parts
```

## How to fix

When `xs` is guaranteed non-empty (or after checking `xs != [ ]`), replace `lib.drop 1 xs` with `builtins.tail xs`.

## Related

[PERF025](#perf025), [PERF059](#perf059), [PERF076](#perf076)
