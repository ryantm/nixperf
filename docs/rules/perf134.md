# PERF134: `all (x: x != val) xs` dispatches a Nix closure per element instead of negated C++ `builtins.elem` {#perf134}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF134` |
| **Slug** | `all-neq-over-not-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF134]` |

## Overview

Checking that a value does not appear in a list via `builtins.all (x: x != val) xs` allocates a closure `Env` and dispatches a Nix lambda on every list item. (See [PERF036](#perf036) for `builtins.any (x: x == val) xs`.)

## Why this is slow

Negated C++ `!(builtins.elem val xs)` iterates the list pointer array directly in native code with **zero Nix function calls** and **zero closure `Env` allocations**, cutting **up to 100% of GC allocations** and **100% of Nix calls/Envs** while preserving identical laziness on empty lists (`!(builtins.elem val [ ]) == true`). On `builtins.attrNames s`, it rewrites directly to O(log n) `!(builtins.hasAttr val s)`.

## Bad

```nix
builtins.all (cmd: cmd != "quit") commands
builtins.all (k: k != "debug") (builtins.attrNames cfg)
```

## Good

```nix
!(builtins.elem "quit" commands)
!(builtins.hasAttr "debug" cfg)
```

## How to fix

Run `nixperf lint -fix` or replace with `!(builtins.elem val xs)` (or `!(builtins.hasAttr val s)` on `attrNames`).

## Related

[PERF005](#perf005), [PERF036](#perf036), [PERF074](#perf074), [PERF135](#perf135)
