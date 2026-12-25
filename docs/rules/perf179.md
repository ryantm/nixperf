# PERF179: `lib.versions.major`/`minor`/`patch`/`majorMinor` on a constant version string runs at eval time {#perf179}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF179` |
| **Slug** | `static-lib-versions-fold` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF179]` |

## Overview

Calling `lib.versions.major`, `minor`, `patch`, or `majorMinor` on a static dotted-numeric version literal runs `builtins.splitVersion`, `lib.take`, and `builtins.concatStringsSep` on every evaluation.

## Why this is slow

Folding constant `lib.versions.*` calls into string literals eliminates **98%–99% of GC allocations**, **99.9%–100% of thunks**, and **100% of `Env` frames and Nix calls**.

## Bad

```nix
lib.versions.majorMinor "12.4.1"
```

## Good

```nix
"12.4"
```

## How to fix

Run `nixperf lint -fix` or write the constant version component literal directly.

## Related

[PERF143](#perf143), [PERF158](#perf158), [PERF173](#perf173)
