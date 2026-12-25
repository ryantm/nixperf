# PERF209: `static-to-json-and-typeof-literal` {#perf209}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `builtins.toJSON` on trivial constant literals (`{ }`, `[ ]`, `true`, `false`, `null`, integers) runs JSON serialization and allocates a string at evaluation time. Similarly, calling `builtins.typeOf` on a plain attrset or list literal allocates the container just to return `"set"` or `"list"`.

```nix
# Unnecessary serialization / container allocation
emptyJson = builtins.toJSON { };
kind = builtins.typeOf { a = 1; };
```

## Fix

Replace with the constant string literal directly:

```nix
emptyJson = "{}";
kind = "set";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-60.2%` to `-94.6%`
- **Thunks / Lookups**: `-98.0%` to `-100.0%`
