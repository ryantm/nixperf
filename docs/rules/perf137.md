# PERF137: Nested `builtins.removeAttrs (builtins.removeAttrs s a) b` copies the attrset multiple times {#perf137}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF137` |
| **Slug** | `nested-remove-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF137]` |

## Overview

Nesting `builtins.removeAttrs (builtins.removeAttrs s a) b` allocates and copies the remaining attribute-set binding array on every call.

## Why this is slow

Each `builtins.removeAttrs` call scans and copies all surviving bindings of `s` into a brand-new `Bindings` array. Combining nested calls into a single `builtins.removeAttrs s [ "a" "b" ]` (or `builtins.removeAttrs s (a ++ b)`) cuts **33%–67% of GC allocations** and **up to 40% of thunks**.

## Bad

```nix
builtins.removeAttrs (builtins.removeAttrs attrs [ "a" ]) [ "b" ]
```

## Good

```nix
builtins.removeAttrs attrs [ "a" "b" ]
```

## How to fix

Run `nixperf lint -fix` or pass all removed attribute names in a single `builtins.removeAttrs` call.

## Related

[PERF031](#perf031), [PERF053](#perf053)
