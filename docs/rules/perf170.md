# PERF170: Nested inline-lambda `map (y: ...) (map (x: ...) xs)` allocates an intermediate list {#perf170}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF170` |
| **Slug** | `nested-inline-map` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF170]` |

## Overview

Nesting two inline-lambda `map` calls (`builtins.map (y: body1) (builtins.map (x: body2) xs)`) where `y` is referenced at most once allocates an intermediate list and dispatches twice as many closures per element.

## Why this is slow

Fusing both inline lambdas into a single `builtins.map` pass eliminates **50%–90% of GC allocations** and **50% of thunks, `Env` frames, Nix function calls, and lookups** (note: function-identifier chains `map f (map g xs)` are intentionally left untouched because wrapping them in a lambda adds closure overhead).

## Bad

```nix
builtins.map (y: y + 1) (builtins.map (x: x * 2) xs)
```

## Good

```nix
builtins.map (x: (x * 2) + 1) xs
```

## How to fix

Run `nixperf lint -fix` or fuse both inline lambdas into one `builtins.map`.

## Related

[PERF008](#perf008), [PERF136](#perf136), [PERF171](#perf171)
