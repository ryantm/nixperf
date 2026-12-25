# PERF201: `singleton-string-concat-strings-sep` {#perf201}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Passing a single-element string literal or interpolated string list (`builtins.concatStringsSep "," [ "foo-${x}" ]` or `lib.concatStrings [ "foo" ]`) allocates a temporary 1-element list and invokes a primop even though no separator is ever inserted.

```nix
# Unnecessary singleton list + primop call
builtins.concatStringsSep "," [ "item-${name}" ]
```

## Fix

Use the string expression directly:

```nix
"item-${name}"
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-29.7%` to `-46.6%`
- **Thunks**: `-99.0%` to `-100.0%`
- **Lookups**: `-98.0%` to `-100.0%`
