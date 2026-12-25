# PERF234: Single-use `let` binding allocates an intermediate collection before a fusable consumer (cross-`let` deforestation) {#perf234}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF234` |
| **Slug** | `let-deforestation-fusion` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF234]` |

## Overview

Using **demand/usage cardinality analysis** (`0 | 1 | ω`, Sergey, Peyton Jones, Vytiniotis, POPL 2014) and **shortcut deforestation** (Gill, Launchbury, Peyton Jones, FPCA 1993), `PERF234` identifies non-recursive `let` bindings used **exactly once** (linear cardinality `1`, outside lambdas/loops) that allocate an intermediate collection (`map`, `filter`, `attrNames`, `filterAttrs`, `unique`, `reverseList`) directly consumed by a fusable operation (`concatLists`, `elem`, `any`, `all`, `filter`, `length`, `== [ ]`, `attrNames`/`attrValues`).

## Why this is slow

Unlike directly nested expressions, splitting a producer and consumer across a single-use `let` binding hides fusion opportunities from naive AST rules while still allocating the entire intermediate list or attrset (-22.5% to -95% allocations when fused).

## Bad

```nix
let
  mapped = builtins.map f xs;
in
builtins.concatLists mapped
```

```nix
let
  keys = builtins.attrNames s;
in
builtins.elem k keys
```

## Good

```nix
builtins.concatMap f xs
```

```nix
builtins.hasAttr k s
```

## How to fix

Run `nixperf lint -fix` (auto-fixes clean single-binding `let` pipelines) or fuse the producer and consumer directly.

## Related

[PERF006](#perf006), [PERF008](#perf008), [PERF009](#perf009), [PERF033](#perf033), [PERF060](#perf060)
