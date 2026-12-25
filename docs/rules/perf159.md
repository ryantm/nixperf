# PERF159: `lib.hasPrefix "lit" s` inside a traversal loop allocates curried closures per element {#perf159}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF159` |
| **Slug** | `lib-has-prefix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF159]` |

## Overview

`lib.hasPrefix pref str` is a curried pure-Nix function that checks `isPath`, binds `getGivenPrefix`, and computes `builtins.stringLength pref`. Calling it on a static string literal inside a hot traversal loop repeats that work on every item.

## Why this is slow

Replacing loop-body `lib.hasPrefix "lit" s` with `builtins.substring 0 <len> s == "lit"` eliminates **68%–94% of GC allocations**, **99.9%–100% of thunks**, **75% of `Env` frames**, and **67% of Nix function calls** (and matches `lib.hasPrefix`'s exact byte-length semantics).

## Bad

```nix
builtins.map (s: if lib.hasPrefix "foo" s then s else "") xs
```

## Good

```nix
builtins.map (s: if builtins.substring 0 3 s == "foo" then s else "") xs
```

## How to fix

Run `nixperf lint -fix` or inline the prefix check with `builtins.substring 0 <len> s == "lit"`.

## Related

[PERF094](#perf094), [PERF111](#perf111), [PERF141](#perf141)
