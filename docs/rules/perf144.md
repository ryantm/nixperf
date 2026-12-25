# PERF144: `lib.toList` on a literal list or provably non-list literal adds unnecessary pure-Nix branching {#perf144}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF144` |
| **Slug** | `lib-to-list-known-type` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF144]` |

## Overview

`lib.toList x` is implemented in pure Nix as `x: if builtins.isList x then x else [ x ]`. Calling it on a value whose type is already a static literal (a list `[ ... ]`, attrset `{ ... }`, string, number, or path) pays function dispatch, `Env`, and `isList` overhead for a known result.

## Why this is slow

Unwrapping `lib.toList [ ... ]` to `[ ... ]` or rewriting `lib.toList lit` to `[ lit ]` eliminates **up to 36% of GC allocations** and **50% of thunks, `Env` frames, and Nix function calls**.

## Bad

```nix
lib.toList { name = "watchlist"; path = file; }
lib.toList [ a b ]
```

## Good

```nix
[ { name = "watchlist"; path = file; } ]
[ a b ]
```

## How to fix

Run `nixperf lint -fix` or replace with `[ ... ]` directly.

## Related

[PERF076](#perf076), [PERF120](#perf120)
