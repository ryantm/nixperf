# PERF068: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` inside traversal loop adds curried closure churn {#perf068}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF068` |
| **Slug** | `optional-helper-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF068]` |

## Overview

Calling curried pure-Nix helpers (`lib.optional`, `lib.optionals`, `lib.optionalAttrs`, `lib.optionalString`) inside hot traversal callbacks (`map`, `filter`, `concatMap`, `foldl'`, `mapAttrs`, `mapAttrsToList`, `genList`, `genAttrs`) allocates extra function-application thunks and closure environments on every element.

## Why this is slow

In live `nixperf profile` traces of NixOS and Home Manager evaluations, `lib.optionalAttrs` and `lib.optionals` are among the top most-invoked functions in the entire evaluator (tens of thousands of calls per eval). Each helper is a 2-argument curried pure-Nix wrapper around a single `if cond then x else empty` expression. Writing native `if ... then ... else ...` directly inside loops avoids the curried closure dispatch completely.

**Evaluation impact:** Measured across n=5..2000: **30%–95% less GC allocation** and **50%–93% fewer thunks**.

## Bad

```nix
builtins.map (x: lib.optionalAttrs x.enable { name = x.name; }) items
builtins.map (x: lib.optionals x.enable [ x.pkg ]) items
```

## Good

```nix
builtins.map (x: if x.enable then { name = x.name; } else { }) items
builtins.map (x: if x.enable then [ x.pkg ] else [ ]) items
```

## How to fix

Replace `lib.optional` / `lib.optionals` / `lib.optionalAttrs` / `lib.optionalString` inside loop callbacks with native `if cond then ... else ...`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF048](#perf048), [PERF057](#perf057)
