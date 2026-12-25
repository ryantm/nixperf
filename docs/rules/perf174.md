# PERF174: `builtins.attrNames` on a plain static attrset literal allocates an attrset to list known keys {#perf174}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF174` |
| **Slug** | `static-attr-names-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF174]` |

## Overview

Calling `builtins.attrNames { b = ...; a = ...; }` on a plain non-recursive attrset literal with static keys allocates the attrset and its value thunks just to produce its sorted key list.

## Why this is slow

Writing the sorted key list literal `[ "a" "b" ]` directly eliminates **67%–72% of GC allocations** and **98%–100% of thunks and lookups** (preserving laziness in the discarded values).

## Bad

```nix
builtins.attrNames { b = 1; a = 2; }
```

## Good

```nix
[ "a" "b" ]
```

## How to fix

Run `nixperf lint -fix` or write the sorted key list literal directly.

## Related

[PERF011](#perf011), [PERF076](#perf076), [PERF139](#perf139)
