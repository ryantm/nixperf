# PERF151: `lib.mergeAttrs a b` invokes a curried pure-Nix wrapper instead of native `//` {#perf151}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF151` |
| **Slug** | `lib-merge-attrs-over-update` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF151]` |

## Overview

`lib.mergeAttrs` is defined in Nixpkgs as `a: b: a // b`. Calling it directly with two arguments allocates two curried closure `Env` frames and wrapper thunks instead of invoking the native C++ `//` operator.

## Why this is slow

Replacing `lib.mergeAttrs a b` with `a // b` eliminates **49%–96% of GC allocations**, **99.9%–100% of thunks**, **67% of `Env` frames and Nix function calls**, and **33% of lookups**.

## Bad

```nix
lib.mergeAttrs base overrides
```

## Good

```nix
base // overrides
```

## How to fix

Run `nixperf lint -fix` or replace `lib.mergeAttrs a b` with `a // b`.

## Related

[PERF002](#perf002), [PERF061](#perf061), [PERF096](#perf096)
