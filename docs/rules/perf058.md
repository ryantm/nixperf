# PERF058: `map (x: x.k) (filter (x: x ? k) xs)` runs two passes instead of native `builtins.catAttrs` {#perf058}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF058` |
| **Slug** | `map-attr-of-filter-has-attr` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Advisory only (`-fix -fix-unsafe`) |
| **Suppress** | `# nixperf: ignore[PERF058]` |

## Overview

Filtering a list of attrsets for `x ? k` and immediately mapping `x: x.k` runs two separate list traversals and allocates an intermediate filtered list where native C++ `builtins.catAttrs "k" xs` does both in one pass.

## Why this is slow

`builtins.filter (x: x ? k) xs` evaluates a Nix lambda for every element and allocates an intermediate list of matching attrsets, then `builtins.map (x: x.k)` invokes a second lambda on every match. `builtins.catAttrs "k" xs` performs both the attribute lookup and result collection inside a single C++ loop with zero Nix lambda dispatches.

**Evaluation impact:** Measured across n=5..2000: **up to 21% less GC allocation** with zero regressions at any size.

## Bad

```nix
builtins.map (dep: dep.dev) (builtins.filter (dep: dep ? dev) sharedLibInputs)
```

## Good

```nix
builtins.catAttrs "dev" sharedLibInputs
```

## How to fix

When all elements of `xs` are guaranteed to be attribute sets, replace with `builtins.catAttrs "k" xs` (available with `nixperf lint -fix -fix-unsafe`).

## Caveats

`builtins.catAttrs` requires every element of the input list to be an attribute set and throws a type error on non-attrsets (such as `null`), whereas `x ? k` silently evaluates to `false` on non-attrsets. For this reason, the auto-fix is marked advisory (`Safe: false`) and is not applied unless `-fix-unsafe` is passed.

## Related

[PERF045](#perf045)
