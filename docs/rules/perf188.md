# PERF188: `concat-lists-of-literal-lists` {#perf188}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Passing a literal list whose elements are all literal lists—such as `builtins.concatLists [ [ a b ] [ c d ] ]`—allocates every inner list, allocates per-element thunks, and calls the `concatLists` primop to build a list that can be written directly as one flat literal.

```nix
# Slow: allocates 3 lists and calls concatLists
builtins.concatLists [ [ a b ] [ c d ] ]
```

## Fix

Flatten the literal lists into a single list literal:

```nix
# Fast: single flat list literal with zero intermediate allocations
[ a b c d ]
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: up to `-45.4%` (`0.0%` at `n=50`, `-44.6%` at `n=500`, `-45.4%` at `n=2000`)
- **Thunks**: `-99.3%` to `-100.0%`
- **Lookups**: `-98.0%` to `-100.0%`
