# PERF162: `lib.intersperse` or `lib.reverseList` on a small literal list runs pure-Nix `genList` {#perf162}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF162` |
| **Slug** | `lib-intersperse-and-reverse-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF162]` |

## Overview

Calling `lib.intersperse` or `lib.reverseList` on a small literal list (`<= 8` elements) invokes pure-Nix `genList` and per-element `elemAt`/index arithmetic instead of writing the literal list directly.

## Why this is slow

Inlining small literal `lib.intersperse` and `lib.reverseList` calls eliminates **76%–96% of GC allocations**, **99.9%–100% of thunks**, and **83% of `Env` frames and Nix calls**.

## Bad

```nix
lib.intersperse "," [ a b c ]
lib.reverseList [ 1 2 3 ]
```

## Good

```nix
[ a "," b "," c ]
[ 3 2 1 ]
```

## How to fix

Run `nixperf lint -fix` or write the interleaved or reversed literal list directly.

## Related

[PERF042](#perf042), [PERF076](#perf076), [PERF158](#perf158)
