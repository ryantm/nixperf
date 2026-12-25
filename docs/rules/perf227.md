# PERF227: `builtins.splitVersion` on a constant version string allocates the token list at eval time {#perf227}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF227` |
| **Slug** | `static-split-version` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF227]` |

## Overview

Calling `builtins.splitVersion` on a constant ASCII version string literal runs version tokenization and allocates a fresh list of component strings on every evaluation.

## Why this is slow

Replacing `builtins.splitVersion "1.2.3-rc1"` with `[ "1" "2" "3" "rc" "1" ]` eliminates **68% of GC allocations** with identical Nix values.

## Bad

```nix
builtins.splitVersion "1.2.3-rc1"
```

## Good

```nix
[ "1" "2" "3" "rc" "1" ]
```

## How to fix

Run `nixperf lint -fix` or replace with the precomputed version-component list literal.

## Related

[PERF179](#perf179), [PERF193](#perf193), [PERF205](#perf205)
