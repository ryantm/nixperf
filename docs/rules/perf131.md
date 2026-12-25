# PERF131: `lib.isDerivation` inside a traversal loop adds per-element function call overhead {#perf131}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF131` |
| **Slug** | `lib-is-derivation-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF131]` |

## Overview

`lib.isDerivation value` is defined in Nixpkgs as `value: value.type or null == "derivation"`.

## Why this is slow

Calling `lib.isDerivation` inside a traversal callback (`map`, `filter`, `mapAttrs`, `filterAttrs`, `foldl'`, `any`, `all`) dispatches a pure-Nix function call and allocates an `Env` frame on every element. Inlining `(x.type or null) == "derivation"` is semantically identical for all Nix values (including non-attrsets such as `null`, integers, strings, lists, and functions) while saving **up to 29% of GC allocations** and **50% of `Env` frames and function calls**.

## Bad

```nix
builtins.filter (x: lib.isDerivation x) items
```

## Good

```nix
builtins.filter (x: (x.type or null) == "derivation") items
```

## How to fix

Run `nixperf lint -fix` or inline `(x.type or null) == "derivation"` inside hot traversal callbacks.

## Related

[PERF068](#perf068), [PERF126](#perf126), [PERF127](#perf127), [RT016](#rt016)
