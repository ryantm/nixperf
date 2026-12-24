# PERF019: Unnecessary `rec` attribute set with no self-references {#perf019}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF019` |
| **Slug** | `unnecessary-rec` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF019]` |

## Overview

A `rec { ... }` attribute set whose bindings do not reference any sibling attribute allocates a recursive environment frame unnecessarily.

## Why this is slow

Every `rec { ... }` creates a recursive `Env` frame and wraps its attribute expressions as thunks referencing that environment, even when no sibling binding is ever referenced.

**Evaluation impact:** Extra closure environment allocations (`envs.bytes`) and tighter GC retention.

## Bad

```nix
rec {
  a = 1;
  b = 2;
}
```

## Good

```nix
{
  a = 1;
  b = 2;
}
```

## How to fix

Remove the redundant `rec` keyword. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

Only flagged when no attribute in the set references any sibling binding.

## Related

[PERF022](#perf022)
