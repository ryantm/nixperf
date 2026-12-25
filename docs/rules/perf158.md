# PERF158: `lib.range` or `lib.toInt` on constant literals computes static values at evaluation time {#perf158}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF158` |
| **Slug** | `static-lib-range-and-to-int` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF158]` |

## Overview

Calling `lib.range` on small constant integer bounds (`<= 17` elements) evaluates pure-Nix `genList` on every evaluation, and calling `lib.toInt` / `lib.toIntBase10` on a static decimal string runs regex matching plus `builtins.fromJSON` at eval time.

## Why this is slow

Folding small static `lib.range` and static decimal `lib.toInt` calls into literals eliminates **81%–98% of GC allocations**, **99.8%–100% of thunks**, and **100% of `Env` frames and Nix calls**.

## Bad

```nix
lib.range 0 5
lib.toInt "42"
```

## Good

```nix
[ 0 1 2 3 4 5 ]
42
```

## How to fix

Run `nixperf lint -fix` or write the constant integer list or integer literal directly.

## Related

[PERF040](#perf040), [PERF143](#perf143), [PERF146](#perf146), [PERF148](#perf148)
