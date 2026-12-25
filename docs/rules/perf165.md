# PERF165: `lib.hasInfix "lit" s` inside a traversal loop re-runs `escapeRegex` and curried closures per element {#perf165}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF165` |
| **Slug** | `lib-has-infix-static-in-loop` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF165]` |

## Overview

In Nixpkgs, `lib.hasInfix` is implemented as `match ".*${escapeRegex infix}.*" "${content}" != null`. Calling it on a static ASCII literal inside a hot traversal loop repeats `escapeRegex`, `isPath`, and curried closure allocations on every element.

## Why this is slow

Replacing loop-body `lib.hasInfix "pool" s` with `builtins.match ".*pool.*" "${s}" != null` eliminates **62%–96% of GC allocations**, **70%–93% of thunks**, **75%–78% of `Env` frames**, and **67%–70% of Nix function calls**.

## Bad

```nix
builtins.map (s: if lib.hasInfix "pool" s then "pool" else "server") xs
```

## Good

```nix
builtins.map (s: if builtins.match ".*pool.*" "${s}" != null then "pool" else "server") xs
```

## How to fix

Run `nixperf lint -fix` or inline the pre-escaped `builtins.match` call.

## Related

[PERF094](#perf094), [PERF159](#perf159), [PERF164](#perf164)
