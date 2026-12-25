# PERF219: Recursive attrset helpers on empty literals (`updateManyAttrsByPath [ ]`, `filterAttrsRecursive`/`mapAttrsRecursive` on `{ }`) {#perf219}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF219` |
| **Slug** | `empty-recursive-attrset-ops` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF219]` |

## Overview

Calling `lib.updateManyAttrsByPath [ ] s`, `lib.filterAttrsRecursive p { }`, `lib.mapAttrsRecursive f { }`, or `lib.mapAttrsRecursiveCond c f { }` invokes pure-Nix recursive attrset machinery on empty inputs only to return `s` or `{ }`.

## Why this is slow

These recursive helpers set up pure-Nix `foldl'`, `mapAttrs`, and recursion closures before discovering the input is empty — causing **73%–79% extra GC allocations**, **99.9%–100% more thunks**, and **75%–83% more function calls**.

## Bad

```nix
lib.updateManyAttrsByPath [ ] baseSet
lib.filterAttrsRecursive (_: v: v != null) { }
lib.mapAttrsRecursive (_: v: v) { }
```

## Good

```nix
baseSet
{ }
{ }
```

## How to fix

Run `nixperf lint -fix` or replace directly with `s` / `{ }`.

## Related

[PERF076](#perf076), [PERF085](#perf085), [PERF213](#perf213)
