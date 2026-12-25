# PERF150: Nested duplicate call to idempotent `lib` function (`flatten`, `toLower`, `toUpper`, `trim`, `cleanSource`) {#perf150}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF150` |
| **Slug** | `redundant-double-idempotent-call` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF150]` |

## Overview

Nesting an idempotent pure-Nix `lib` function directly inside itself — such as `lib.flatten (lib.flatten xs)`, `lib.toLower (lib.toLower s)`, `lib.toUpper (lib.toUpper s)`, `lib.trim (lib.trim s)`, or `lib.cleanSource (lib.cleanSource p)` — repeats the entire traversal for an identical result.

## Why this is slow

Because each of these functions is implemented in pure Nix (recursive list flattening, 26-entry `replaceStrings`, regex matching, or source filtering), calling it twice allocates redundant intermediate lists, strings, or filter layers (**8%–46% extra GC allocations** and **33%–99.8% more thunks**).

## Bad

```nix
lib.flatten (lib.flatten xs)
```

## Good

```nix
lib.flatten xs
```

## How to fix

Run `nixperf lint -fix` or remove the redundant outer call.

## Related

[PERF023](#perf023), [PERF076](#perf076), [PERF148](#perf148)
