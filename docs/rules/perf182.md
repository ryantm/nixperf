# PERF182: `static-trim-and-empty-string-builders` {#perf182}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.trim` on a static string literal runs pure-Nix regex matching (`builtins.match`) at evaluation time to strip leading and trailing ASCII whitespace. Similarly, calling `lib.makeBinPath [ ]`, `lib.makeLibraryPath [ ]`, `lib.makeSearchPath sub [ ]`, or `lib.escapeShellArgs [ ]` on an empty list literal allocates closures and runs string-joining logic only to always return `""`.

```nix
# Unnecessary eval-time regex and helper overhead
trimmed = lib.trim "  hello world  \n";
emptyPath = lib.makeBinPath [ ];
```

## Fix

Fold constant `lib.trim` literals and empty string-builder calls directly into string literals:

```nix
trimmed = "hello world";
emptyPath = "";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-87.0%` to `-98.0%`
- **Thunks**: `-99.8%` to `-100.0%`
- **Envs / Function Calls**: `-100.0%`
