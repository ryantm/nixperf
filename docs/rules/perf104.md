# PERF104: Inline attrset dispatch `{ a = ...; b = ...; }.${x}` inside a lambda/loop allocates a fresh attrset per call {#perf104}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF104` |
| **Slug** | `inline-attrset-dispatch-in-lambda` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF104]` |

## Overview

Using an inline attribute set literal as a switch statement (`{ a = ...; b = ...; c = ...; }.${x}`) inside a lambda or traversal callback constructs a brand-new `Bindings` table and per-branch thunks on **every single call**.

## Why this is slow

Evaluating `{ a = ...; b = ...; }.${x}` inside a loop allocates an attrset plus `N` branch thunks on every iteration, only to discard `N - 1` of them immediately after binary-searching the key. Hoisting a constant lookup table outside the lambda or using an `if`/`else if` chain cuts GC allocations by **35%–72%** and lookups by **~50%**.

## Bad

```nix
builtins.map (x: { a = 1; b = 2; c = 3; d = 4; }.${x}) keys
```

## Good

```nix
let
  tbl = { a = 1; b = 2; c = 3; d = 4; };
in
builtins.map (x: tbl.${x}) keys
```

Or, when branch values depend on the lambda parameter:

```nix
builtins.map (
  x:
  if x == "a" then 1
  else if x == "b" then 2
  else if x == "c" then 3
  else 4
) keys
```

## How to fix

Hoist constant lookup tables to an enclosing `let` binding, or replace dynamic branch tables with `if`/`else if` when branch expressions reference lambda arguments.

## Related

[PERF086](#perf086), [PERF112](#perf112)
