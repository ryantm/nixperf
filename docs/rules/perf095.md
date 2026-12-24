# PERF095: Single-attribute `inherit (expr) a;` inside a loop allocates an extra `Env` frame and thunk {#perf095}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF095` |
| **Slug** | `single-attr-inherit-from-in-loop` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF095]` |

## Overview

In C++ Nix (`ExprAttrs::eval`), `inherit (expr) a;` allocates a dedicated `vInheritedFrom` closure environment (`Env`) and wrapper thunk to share `expr` across inherited attributes. When only a **single** attribute is inherited inside a traversal loop, direct selection `a = expr.a;` avoids that extra `Env` and thunk on every iteration.

*(Multi-attribute `inherit (expr) a b;` is intentionally NOT flagged because sharing `expr` avoids evaluating a computed `expr` multiple times.)*

## Why this is slow

Benchmarked across `n = 50..2000` iterations:
- `inherit (x.sub) a;` → `a = x.sub.a;`: **-10.6% GC Alloc, -36.8% to -53.5% Thunks, -33.4% to -36.2% Envs**.
- `inherit (x) a;` → `a = x.a;`: **-6.3% GC Alloc, -33.4% to -36.2% Envs**.

## Bad

```nix
builtins.map (def: {
  inherit (def) file;
  value = f def.value;
}) defs
```

## Good

```nix
builtins.map (def: {
  file = def.file;
  value = f def.value;
}) defs
```

## How to fix

Replace single-attribute `inherit (expr) a;` inside loops with `a = expr.a;`. Safe deterministic auto-fix via `nixperf lint -fix`.

## Related

[PERF019](#perf019), [PERF057](#perf057)
