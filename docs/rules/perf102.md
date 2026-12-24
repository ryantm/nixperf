# PERF102: `elem`/`any`/`all`/`length` over `a ++ b` allocates and copies the concatenated list {#perf102}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF102` |
| **Slug** | `list-concat-in-elem-any-all-length` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF102]` |

## Overview

Passing a concatenated list `a ++ b` (or `a ++ b ++ c`) to `builtins.elem`, `builtins.any`, `builtins.all`, or `builtins.length` forces Nix to allocate a brand-new pointer array of size `|a| + |b|` and copy all elements before the consumer even inspects the first element.

## Why this is slow

- `builtins.elem x (a ++ b)` copies both lists instead of short-circuiting `builtins.elem x a || builtins.elem x b` (**95%–99% fewer GC allocations** and **98% fewer thunks**).
- `builtins.any f (a ++ b)` and `builtins.all f (a ++ b)` copy both lists instead of short-circuiting with `||` / `&&` (**29%–92% fewer GC allocations**).
- `builtins.length (a ++ b)` copies `|a| + |b|` pointers in $O(|a| + |b|)$ instead of $O(1)$ `builtins.length a + builtins.length b` (**91%–96% fewer GC allocations**).

## Bad

```nix
builtins.elem "network-online.target" (def.wants ++ def.requires ++ def.bindsTo)
```

## Good

```nix
builtins.elem "network-online.target" def.wants
  || builtins.elem "network-online.target" def.requires
  || builtins.elem "network-online.target" def.bindsTo
```

## How to fix

Split the consumer across the operands with `||`, `&&`, or `+`. `nixperf lint -fix` automatically rewrites `length (a ++ b)` and safe pure-atom `elem`/`any`/`all` calls.

## Related

[PERF037](#perf037), [PERF038](#perf038)
