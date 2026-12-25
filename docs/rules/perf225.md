# PERF225: Emptiness check on `map`/`reverseList`/`sort`/`unique`/`listToAttrs`/`mapAttrs` allocates a throwaway container {#perf225}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF225` |
| **Slug** | `length-preserving-transform-empty-cmp` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF225]` |

## Overview

Testing emptiness after a length-preserving transformation (`map f xs == [ ]`, `reverseList xs == [ ]`, `sort cmp xs == [ ]`, `unique xs == [ ]`, `listToAttrs xs == { }`, `mapAttrs f s == { }`) allocates the entire transformed list or attrset only to discard it immediately.

## Why this is slow

None of these transforms change whether the container is empty. Checking `xs == [ ]` or `s == { }` directly avoids allocating the transformed container — cutting **13%–96% of GC allocations** and **up to 99.7% of thunks**.

## Bad

```nix
builtins.map (x: x + 1) items == [ ]
lib.reverseList items != [ ]
builtins.listToAttrs pairs == { }
```

## Good

```nix
items == [ ]
items != [ ]
pairs == [ ]
```

## How to fix

Run `nixperf lint -fix` or compare the input list/attrset directly against `[ ]` or `{ }`.

## Related

[PERF011](#perf011), [PERF027](#perf027), [PERF076](#perf076)
