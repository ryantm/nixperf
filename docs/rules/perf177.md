# PERF177: `concatStringsSep sep (lib.optional c s)` allocates a singleton list for at most one string {#perf177}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF177` |
| **Slug** | `concat-strings-sep-of-optional` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF177]` |

## Overview

Passing `lib.optional cond s` directly to `builtins.concatStringsSep sep` allocates a 0- or 1-element list and invokes `concatStringsSep` even though the separator can never be inserted between <=1 elements.

## Why this is slow

Replacing `builtins.concatStringsSep sep (lib.optional cond s)` with `if cond then s else ""` eliminates **45%–96% of GC allocations**, **99.8%–100% of thunks**, **67%–69% of `Env` frames and Nix calls**, and **99%–100% of lookups**.

## Bad

```nix
builtins.concatStringsSep "," (lib.optional enable "flag")
```

## Good

```nix
if enable then "flag" else ""
```

## How to fix

Run `nixperf lint -fix` or use `if cond then s else ""` directly.

## Related

[PERF068](#perf068), [PERF099](#perf099), [PERF145](#perf145)
