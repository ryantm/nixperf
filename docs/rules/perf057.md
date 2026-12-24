# PERF057: `lib.nameValuePair` inside `listToAttrs (map ...)` or `lib.mapAttrs'` adds per-element closure overhead {#perf057}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF057` |
| **Slug** | `list-to-attrs-name-value-pair` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF057]` |

## Overview

Calling `lib.nameValuePair k v` inside `builtins.listToAttrs (builtins.map (x: ...) xs)` or `lib.mapAttrs' (k: v: ...)` invokes a curried 2-argument pure-Nix helper on every element instead of constructing `{ name = k; value = v; }` directly.

## Why this is slow

`lib.nameValuePair` is defined in pure Nix as `name: value: { inherit name value; }`. Each invocation allocates two curried function-application thunks and an intermediate closure environment before producing the 2-key attrset. An inline `{ name = k; value = v; }` literal is constructed directly by the evaluator with zero function dispatch overhead.

**Evaluation impact:** Measured across n=5..2000: **13%–72% less GC allocation** and **up to 85% fewer thunks**.

## Bad

```nix
builtins.listToAttrs (builtins.map (x: lib.nameValuePair x.name x.val) items)
```

## Good

```nix
builtins.listToAttrs (builtins.map (x: { name = x.name; value = x.val; }) items)
```

## How to fix

Replace `lib.nameValuePair k v` with `{ name = k; value = v; }`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF010](#perf010), [PERF034](#perf034)
