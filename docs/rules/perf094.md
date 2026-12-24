# PERF094: Eta-reducible lambda `(x: f args... x)` inside `map`/`filter`/`any`/`all`/`concatMap` re-applies invariant arguments per element {#perf094}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF094` |
| **Slug** | `eta-reducible-loop-callback` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF094]` |

## Overview

Wrapping pure functions (`lib.hasPrefix`, `lib.hasSuffix`, `lib.removePrefix`, `lib.removeSuffix`, `lib.hasInfix`, `lib.splitString`, `builtins.replaceStrings`, `builtins.match`, `builtins.split`, `builtins.toString`, `builtins.isString`, `builtins.attrNames`, `lib.isDerivation`, or `builtins.elemAt x 0`) inside a per-element lambda `(x: f arg x)` re-evaluates partial application and allocates a closure `Env` on every list item.

## Why this is slow

Many `lib` functions precompute invariant work during partial application (e.g., `lib.hasPrefix prefix` computes `stringLength prefix` once before returning the string-matching closure), and native primops avoid a Nix lambda dispatch altogether when passed directly:
- `filter (s: lib.hasPrefix "foo" s) xs` → `builtins.filter (lib.hasPrefix "foo") xs`: **-43% to -83.5% GC Alloc, -68% to -98.9% Thunks, -60% Envs**.
- `map (s: lib.removePrefix "foo-" s) xs` → `builtins.map (lib.removePrefix "foo-") xs`: **-19% to -53.5% GC Alloc, -84% to -99.5% Thunks, -60% Envs**.
- `map (s: builtins.replaceStrings [ "a" ] [ "b" ] s) xs` → `builtins.map (builtins.replaceStrings [ "a" ] [ "b" ]) xs`: **-21% to -32.5% GC Alloc, -99.8% to -100% Thunks, -50% Envs**.
- `map (x: builtins.toString x) xs` / `map (x: builtins.elemAt x 0) xs` → `builtins.map builtins.toString xs` / `builtins.map builtins.head xs`: **-17% GC Alloc, -50% Envs**.

## Bad

```nix
builtins.filter (s: lib.hasPrefix "foo" s) items
builtins.map (x: builtins.elemAt x 0) rows
```

## Good

```nix
builtins.filter (lib.hasPrefix "foo") items
builtins.map builtins.head rows
```

## How to fix

Partially apply / eta-reduce once before passing to `map`, `filter`, `any`, `all`, or `concatMap`. Safe deterministic auto-fix via `nixperf lint -fix`.

## Related

[PERF048](#perf048), [PERF068](#perf068), [PERF098](#perf098)
