# PERF066: `lib.overrideExisting a b` runs pure-Nix `mapAttrs` lookup instead of `a // builtins.intersectAttrs a b` {#perf066}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF066` |
| **Slug** | `lib-override-existing` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF066]` |

## Overview

`lib.overrideExisting a b` overrides only those attributes of `a` that also exist in `b`, implemented in pure Nix as `builtins.mapAttrs (name: value: b.${name} or value) a`.

## Why this is slow

Evaluating a Nix lambda with a dynamic lookup (`b.${name} or value`) for every key of `a` creates a lookup thunk per attribute and allocates a mapped attrset in pure Nix. `a // builtins.intersectAttrs a b` performs both the key intersection and right-biased override directly in C++.

**Evaluation impact:** Measured across n=5..500: **up to 54.5% less GC allocation** and **66.2% fewer thunks** on small sets, with zero regressions at larger sizes.

## Bad

```nix
lib.overrideExisting defaults overrides
```

## Good

```nix
defaults // builtins.intersectAttrs defaults overrides
```

## How to fix

Replace `lib.overrideExisting a b` with `a // builtins.intersectAttrs a b` (bind `a` in a `let` first if `a` is a complex expression so it is not evaluated twice). Safe deterministic rewrite via `nixperf lint -fix` when `a` is a simple identifier or static attribute path.

## Related

[PERF032](#perf032)
