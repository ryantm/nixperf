# PERF098: `lib.forEach xs f` wraps `builtins.map` in a pure-Nix curried closure {#perf098}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF098` |
| **Slug** | `lib-foreach-over-map` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF098]` |

## Overview

`lib.forEach xs f` is implemented in pure Nix as `xs: f: map f xs` — a two-stage curried argument-flipping wrapper around the native C++ `builtins.map` primop.

## Why this is slow

Benchmarked across `n = 5..2000`:
- **-21.8% to -99.9% GC Alloc**
- **-13.6% to -92.3% Envs** on small/medium lists

## Bad

```nix
lib.forEach items (x: x + 1)
```

## Good

```nix
builtins.map (x: x + 1) items
```

## How to fix

Replace `lib.forEach xs f` with `builtins.map f xs`. Safe deterministic auto-fix via `nixperf lint -fix`.

## Related

[PERF023](#perf023), [PERF062](#perf062), [PERF064](#perf064)
