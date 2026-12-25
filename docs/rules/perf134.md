# PERF134: `any (x: x == val) xs` / `all (x: x != val) xs` dispatches a Nix closure per element instead of C++ `builtins.elem` {#perf134}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF134` |
| **Slug** | `any-eq-or-all-neq-over-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF134]` |

## Overview

Checking whether a value appears in a list via `builtins.any (x: x == val) xs` (or does not appear via `builtins.all (x: x != val) xs`) allocates a closure `Env` and dispatches a Nix lambda on every list item.

## Why this is slow

C++ `builtins.elem val xs` iterates the list pointer array directly in native code with **zero Nix function calls** and **zero closure `Env` allocations**, cutting **up to 100% of GC allocations** and **100% of Nix calls/Envs** while preserving identical laziness on empty lists (`builtins.elem val [ ] == false`).

## Bad

```nix
builtins.any (role: role == "master") machine.roles
builtins.all (cmd: cmd != "quit") commands
```

## Good

```nix
builtins.elem "master" machine.roles
!(builtins.elem "quit" commands)
```

## How to fix

Run `nixperf lint -fix` or replace with `builtins.elem val xs` / `!(builtins.elem val xs)`.

## Related

[PERF005](#perf005), [PERF074](#perf074), [PERF135](#perf135)
