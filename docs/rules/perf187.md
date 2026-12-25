# PERF187: `imap0-unused-value` {#perf187}

- **Severity**: `warning`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

`lib.imap0 (i: _: body) xs` is implemented in pure Nix as `genList (i: f i (elemAt xs i)) (length xs)`. Even when the callback ignores the element value (`_`), it allocates an `elemAt` thunk and an extra curried closure per element.

```nix
# Slow: allocates elemAt thunks and curried closures for unused element values
lib.imap0 (i: _: "slot-${toString i}") items
```

## Fix

Call `builtins.genList` directly with `builtins.length xs`:

```nix
# Fast: single-argument native C++ genList with zero elemAt thunks
builtins.genList (i: "slot-${toString i}") (builtins.length items)
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-21.5%` to `-96.2%`
- **Thunks**: `-99.7%` to `-99.9%`
- **Envs / Function Calls**: `-66.7%` to `-69.5%`
- **Lookups**: `-60.0%`
