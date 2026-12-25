# PERF204: `static-escape-regex-xml` {#perf204}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.escapeRegex` or `lib.escapeXML` on a constant string literal executes pure-Nix `replaceStrings` and character-list lookups at evaluation time for a compile-time constant string.

```nix
# Unnecessary eval-time escaping on static string literal
re = lib.escapeRegex "foo.bar[0]";
xml = lib.escapeXML "a < b & c";
```

## Fix

Replace with the escaped string literal directly:

```nix
re = "foo\\.bar\\[0]";
xml = "a &lt; b &amp; c";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-70.0%` to `-97.1%`
- **Thunks**: `-99.8%`
- **Lookups**: `-98.1%` to `-100.0%`
