# PERF064: `lib.remove val xs` wraps `builtins.filter` in pure Nix {#perf064}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF064` |
| **Slug** | `lib-remove-over-filter` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF064]` |

## Overview

`lib.remove val xs` is a curried pure-Nix wrapper around `builtins.filter (x: x != val) xs` that adds function-dispatch and closure overhead on every call.

## Why this is slow

Calling `lib.remove val xs` resolves `lib.remove`, allocates a curried closure capturing `val`, and then invokes `builtins.filter`. Calling `builtins.filter (x: x != val) xs` directly eliminates the pure-Nix wrapper overhead.

**Evaluation impact:** Measured across n=5..2000: **55%–94% less GC allocation** and **40%–83% fewer thunks** on small/medium lists (`n=5..50`), with zero regressions at large sizes.

## Bad

```nix
lib.remove "" pieces
```

## Good

```nix
builtins.filter (x: x != "") pieces
```

## How to fix

Replace `lib.remove val xs` with `builtins.filter (x: x != val) xs`. Safe deterministic rewrite via `nixperf lint -fix` (automatically picks a fresh variable name if `x` appears in `val`).

## Related

[PERF043](#perf043), [PERF060](#perf060)
