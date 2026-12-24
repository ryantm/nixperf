# PERF106: Empty `let in expr` allocates an unused zero-slot `Env` frame {#perf106}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF106` |
| **Slug** | `empty-let-in` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF106]` |

## Overview

An empty `let in expr` expression creates no variable bindings, yet C++ Nix still evaluates `ExprLet::eval` and allocates a zero-slot `Env` frame at runtime.

## Why this is slow

C++ Nix's thread-local `env1AllocCache` fast path (`eval-inline.hh:allocEnv`) only caches size-1 environments. A zero-slot `Env` from `let in expr` bypasses the cache and hits global `GC_MALLOC`, adding **18%–49% extra GC allocations** and **33% more `Env` frames** inside tight loops.

## Bad

```nix
let in { a = 1; }
```

## Good

```nix
{ a = 1; }
```

## How to fix

Remove the empty `let in` wrapper. Run `nixperf lint -fix` to remove uncommented empty `let in` wrappers automatically.

## Related

[PERF019](#perf019), [PERF095](#perf095)
