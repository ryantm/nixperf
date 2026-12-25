# PERF214: `static-char-to-int` {#perf214}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.strings.charToInt` on a constant single ASCII character looks up the pure-Nix `asciiTable` attrset on every evaluation to return a compile-time constant integer.

```nix
# Unnecessary eval-time ASCII table lookup
code = lib.strings.charToInt "A";
```

## Fix

Use the integer literal directly:

```nix
code = 65;
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-61.8%` to `-97.1%`
- **Thunks**: `-99.8%`
- **Lookups**: `-99.3%` to `-100.0%`
