# PERF046: `lib.foldlAttrs` ignores the attribute key instead of folding `builtins.attrValues` {#perf046}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF046` |
| **Slug** | `foldl-attrs-unused-key` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF046]` |

## Overview

`lib.foldlAttrs (acc: _: v: body) init s` ignores the attribute name argument (`_`) while paying the overhead of pure-Nix `foldlAttrs`.

## Why this is slow

`lib.foldlAttrs` is implemented in pure Nix as `builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set)`. When the key is unused, it allocates an `attrNames` key list and performs N binary-search attribute lookups (`set.${name}`) plus an extra curried lambda application per attribute. Calling `builtins.foldl'` directly on `builtins.attrValues s` reads all values in a single C++ pass with zero key lookups.

**Evaluation impact:** Measured across n=5..2000: **19%–84% less GC allocation** and **51%–91% fewer thunks**.

## Bad

```nix
lib.foldlAttrs (acc: _: v: acc + v) 0 attrs
```

## Good

```nix
builtins.foldl' (acc: v: acc + v) 0 (builtins.attrValues attrs)
```

## How to fix

Replace with `builtins.foldl' (acc: v: body) init (builtins.attrValues s)`. Safe deterministic rewrite via `nixperf lint -fix`.

## Caveats

`builtins.attrValues` visits attributes in sorted attribute-name order, identical to `lib.foldlAttrs`. If the fold body also accumulates with `++` or `//`, see [PERF001](#perf001) and [PERF002](#perf002).

## Related

[PERF001](#perf001), [PERF002](#perf002), [PERF030](#perf030)
