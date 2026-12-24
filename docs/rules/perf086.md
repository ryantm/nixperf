# PERF086: `builtins.elem` linearly scans a large static string list (>=12 items) inside a loop {#perf086}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF086` |
| **Slug** | `elem-large-static-list-in-loop` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-Fixable** | Yes (`nixperf lint -fix` for direct `filter`/`any`/`all`) |
| **Suppress** | `# nixperf: ignore[PERF086]` |

## Overview

Calling `builtins.elem x [ "k0" "k1" ... ]` with 12 or more static string literals inside a traversal loop (`filter`, `any`, `all`, `map`, `foldl'`, etc.) performs an $O(m)$ linear scan on every iteration ($O(n \cdot m)$ overall).

## Why this is slow

Hoisting a static lookup attrset **once outside the loop** turns each lookup into an $O(\log m)$ zero-allocation C++ binary search (`set ? ${x}`):
- 12-item static list (`n = 500..2000`): **-40.0% to -43.9% GC allocations, -26.9% to -34.8% thunks**.
- 32-item static list: **-56.6% to -65.5% GC allocations**.
- 64-item static list: **-71.6% to -78.2% GC allocations**.

Important: **do not inline `{ ... } ? ${x}` inside the lambda** — Nix re-allocates inline attrset literals on every invocation (+23% to +61% allocation regression). Always hoist the attrset into a `let` outside the loop.

## Bad

```nix
builtins.filter (x: builtins.elem x [
  "k0" "k1" "k2" "k3" "k4" "k5"
  "k6" "k7" "k8" "k9" "k10" "k11"
]) xs
```

## Good

```nix
(let
  __nixperfSet = {
    "k0" = true; "k1" = true; "k2" = true; "k3" = true; "k4" = true; "k5" = true;
    "k6" = true; "k7" = true; "k8" = true; "k9" = true; "k10" = true; "k11" = true;
  };
in builtins.filter (x: builtins.isString x && (__nixperfSet ? ${x})) xs)
```

## How to fix

For direct `filter`/`any`/`all` predicates, `nixperf lint -fix` safely hoists the lookup attrset into a `let` binding outside the loop and guards with `builtins.isString x` so non-string elements behave identically to `builtins.elem`. When `elem` is nested deeper in a loop body, hoist the attrset manually outside the loop.

## Related

[PERF005](#perf005), [PERF009](#perf009), [PERF074](#perf074)
