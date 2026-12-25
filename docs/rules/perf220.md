# PERF220: `lib.escapeShellArg` / `escapeNixIdentifier` / `escapeNixString` on a constant string literal {#perf220}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF220` |
| **Slug** | `static-escape-shell-arg-and-nix-id` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF220]` |

## Overview

Calling `lib.escapeShellArg`, `lib.strings.escapeNixIdentifier`, or `lib.strings.escapeNixString` on a constant ASCII string literal runs regex matching, keyword scans, or `toJSON` escaping at evaluation time.

## Why this is slow

Each call dispatches multiple pure-Nix helper functions and `builtins.match` / `builtins.replaceStrings` calls — causing **41%–53% extra GC allocations**, **99.8%–99.9% more thunks**, and **50% more function calls** compared to a precomputed string literal.

## Bad

```nix
lib.escapeShellArg "two words"
lib.strings.escapeNixIdentifier "hello"
lib.strings.escapeNixString "a$b"
```

## Good

```nix
"'two words'"
"hello"
"\"a\\$b\""
```

## How to fix

Run `nixperf lint -fix` or replace with the precomputed escaped string literal.

## Caveats

For `lib.escapeShellArg`, simple shell-safe ASCII tokens (`[[:alnum:],._+:@%/-]+`) are intentionally skipped because older and newer Nixpkgs versions differ on whether those tokens are single-quoted.

## Related

[PERF182](#perf182), [PERF204](#perf204), [PERF207](#perf207)
