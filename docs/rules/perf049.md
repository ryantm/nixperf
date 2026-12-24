# PERF049: `concatMapStringsSep`/`concatMapStrings` with identity function instead of `builtins.concatStringsSep` {#perf049}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF049` |
| **Slug** | `identity-concat-map-strings` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF049]` |

## Overview

Calling `lib.concatMapStringsSep sep (x: x) xs` or `lib.concatMapStrings (x: x) xs` (or passing `lib.id`) maps an identity function over the list before concatenating strings.

## Why this is slow

`lib.concatMapStringsSep sep f list` is implemented as `builtins.concatStringsSep sep (builtins.map f list)`. When `f` is the identity function `(x: x)` or `lib.id`, `builtins.map` allocates a full duplicate list of N identity thunks and invokes a Nix closure on every string before passing the list to `builtins.concatStringsSep`.

**Evaluation impact:** Measured across n=5..2000: **30%–93% less GC allocation** and **~98% fewer thunks**.

## Bad

```nix
lib.concatMapStringsSep "\n" (line: line) lines
lib.concatMapStrings lib.id chunks
```

## Good

```nix
builtins.concatStringsSep "\n" lines
builtins.concatStringsSep "" chunks
```

## How to fix

Replace with `builtins.concatStringsSep sep xs` (or `builtins.concatStringsSep "" xs`). Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF042](#perf042), [PERF047](#perf047)
