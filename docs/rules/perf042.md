# PERF042: `concatStrings (intersperse sep xs)` allocates an interleaved list instead of `builtins.concatStringsSep` {#perf042}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF042` |
| **Slug** | `concat-strings-intersperse` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF042]` |

## Overview

`lib.intersperse sep xs` allocates a 2N-1 element list in pure Nix before `concatStrings` joins it.

## Why this is slow

`lib.intersperse` uses pure-Nix `builtins.genList` with modulo arithmetic to build an intermediate list twice as long as `xs`. Native C++ `builtins.concatStringsSep sep xs` inserts the separator directly into a single output buffer.

**Evaluation impact:** Measured across n=5..500: **65%–84% less GC allocation**, **69%–92% fewer thunks**, and **~28% less CPU**.

## Bad

```nix
lib.concatStrings (lib.intersperse ", " items)
```

## Good

```nix
builtins.concatStringsSep ", " items
```

## How to fix

Replace with `builtins.concatStringsSep sep xs`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Exact same output including empty and single-element lists.

## Related

[PERF003](#perf003)
