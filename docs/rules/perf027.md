# PERF027: Checking list emptiness via `length xs == 0` instead of `xs == []` {#perf027}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF027` |
| **Slug** | `length-empty-list-check` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF027]` |

## Overview

Testing `builtins.length xs == 0` (or `!= 0`, `> 0`, `>= 1`) invokes the `length` primop instead of direct empty-list comparison.

## Why this is slow

`xs == [ ]` directly compares against the empty list in the `==` operator without dispatching the `length` primop and allocating an integer result.

**Evaluation impact:** Minor primop call and thunk overhead in hot paths.

## Bad

```nix
if builtins.length xs == 0 then default else builtins.head xs
```

## Good

```nix
if xs == [ ] then default else builtins.head xs
```

## How to fix

Replace `length xs == 0` with `xs == [ ]`, and `length xs != 0` / `length xs > 0` / `length xs >= 1` with `xs != [ ]`.

## Caveats

Only equivalent when `xs` is known to be a list (if `xs` could be a non-list, `length xs` throws whereas `xs == [ ]` returns `false`).

## Related

[PERF011](#perf011)
