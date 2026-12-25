# PERF126: `lib.boolToString` wraps a trivial `if` expression in a pure-Nix function call {#perf126}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF126` |
| **Slug** | `lib-bool-to-string-over-if` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF126]` |

## Overview

`lib.boolToString b` is implemented in pure Nix as `b: if b then "true" else "false"`.

## Why this is slow

Every call to `lib.boolToString` performs a Nix function dispatch and allocates an `Env` closure frame around a single native `if` expression. Inlining `if b then "true" else "false"` cuts **up to 29% of GC allocations** and **50% of `Env` frames and function calls** in repeated evaluations with identical semantics.

## Bad

```nix
lib.boolToString cfg.enable
```

## Good

```nix
if cfg.enable then "true" else "false"
```

## How to fix

Run `nixperf lint -fix` or inline `if b then "true" else "false"`.

## Related

[PERF068](#perf068), [PERF120](#perf120), [PERF127](#perf127)
