# PERF164: `lib.hasSuffix "lit" s` inside a traversal loop allocates curried closures per element {#perf164}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF164` |
| **Slug** | `lib-has-suffix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF164]` |

## Overview

`lib.hasSuffix suffix str` is a curried pure-Nix function that computes `stringLength` on both strings and slices with `substring` on every invocation. Inside a traversal loop with a static ASCII suffix, native C++ `builtins.match` avoids all pure-Nix closure allocations (and matches across newlines identically because Nix uses POSIX ERE without `REG_NEWLINE`).

## Why this is slow

Replacing loop-body `lib.hasSuffix ".nix" s` with `builtins.match ".*\\.nix" s != null` eliminates **69%–97% of GC allocations**, **99.9%–100% of thunks**, **80% of `Env` frames**, and **67% of Nix function calls**.

## Bad

```nix
builtins.map (s: if lib.hasSuffix ".nix" s then s else "") xs
```

## Good

```nix
builtins.map (s: if builtins.match ".*\\.nix" s != null then s else "") xs
```

## How to fix

Run `nixperf lint -fix` or replace loop-body static `lib.hasSuffix` with `builtins.match`.

## Related

[PERF094](#perf094), [PERF159](#perf159), [PERF165](#perf165)
