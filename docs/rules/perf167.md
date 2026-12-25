# PERF167: `lib.genAttrs` on a small static string list allocates `{ name; value; }` pairs and runs `listToAttrs` {#perf167}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF167` |
| **Slug** | `gen-attrs-small-static-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF167]` |

## Overview

Calling `lib.genAttrs` on an empty or small distinct static string list (`<= 8` keys) allocates an intermediate list of `{ name; value; }` attrsets and runs `builtins.listToAttrs` instead of constructing the attrset literal directly.

## Why this is slow

Inlining small static-key `lib.genAttrs` calls eliminates **67%–93% of GC allocations**, **36%–100% of thunks**, and **60%–91% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.genAttrs [ "x86_64-linux" "aarch64-linux" ] mkPkgs
```

## Good

```nix
{ x86_64-linux = mkPkgs "x86_64-linux"; aarch64-linux = mkPkgs "aarch64-linux"; }
```

## How to fix

Run `nixperf lint -fix` or write the attrset literal directly.

## Related

[PERF035](#perf035), [PERF133](#perf133), [PERF139](#perf139)
