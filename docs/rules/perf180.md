# PERF180: `elem-tiny-literal-list-in-loop` {#perf180}

- **Severity**: `warning`
- **Category**: `evaluation`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.elem x [ a b ]` or `builtins.elem x [ a b c ]` inside a traversal loop (`map`, `filter`, `foldl'`, `mapAttrs`, `filterAttrs`, `genAttrs`, etc.) allocates a fresh Nix list and one thunk per list element on every iteration, plus performs a primop call and linear list scan.

```nix
# Slow: allocates a 2-element list + thunks on every iteration
builtins.filter (s: builtins.elem s [ "x86_64-linux" "aarch64-linux" ]) systems
```

## Fix

When the needle is a pure identifier or simple attribute selection and the haystack is a 2- or 3-element literal list of cheap constants, replace `builtins.elem` with short-circuiting `==` checks joined by `||`:

```nix
# Fast: zero list allocation, zero thunks, short-circuits on match
builtins.filter (s: s == "x86_64-linux" || s == "aarch64-linux") systems
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-35.5%` to `-85.5%`
- **Thunks**: `-98.0%` to `-100.0%`
- **Lookups**: `-98.0%` to `-100.0%`
