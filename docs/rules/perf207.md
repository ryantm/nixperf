# PERF207: `static-show-attr-path` {#perf207}

- **Severity**: `info`
- **Category**: `memory`
- **Auto-fix**: Yes (`nixperf lint -fix`)

## Problem

Calling `lib.showAttrPath [ "a" "b" "c" ]` on a static list of string literals executes pure-Nix identifier escaping (`escapeNixIdentifier`) and string joining at evaluation time for a compile-time constant string.

```nix
# Unnecessary eval-time pure-Nix attr-path formatting
label = lib.showAttrPath [ "services" "nginx" "enable" ];
```

## Fix

Replace with the formatted attribute path string literal directly:

```nix
label = "services.nginx.enable";
```

## Benchmark Evidence

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across $n \in \{50, 500, 2000\}$:

- **GC Allocations**: `-92.8%` to `-98.2%`
- **Thunks**: `-99.9%` to `-100.0%`
- **Envs / Function Calls**: `-87.5%` to `-88.1%`
- **Lookups**: `-98.3%` to `-100.0%`
