# PERF232: Empty-input `cartesianProduct`, `attrsToList { }`, or empty-dimension `crossLists` runs pure-Nix scaffolding needlessly {#perf232}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF232` |
| **Slug** | `empty-combinatorial-and-attr-helpers` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF232]` |

## Overview

Calling `lib.cartesianProduct { }`, `lib.cartesianProduct` with an empty list dimension (`{ a = [ ]; ... }`), `lib.attrsToList { }`, or `lib.crossLists f [ ... [ ] ... ]` invokes pure-Nix folding and concatenation helpers only to return `[ { } ]` or `[ ]`.

## Why this is slow

These pure-Nix helpers set up `foldl'`/`concatMap` closures before discovering the empty input — causing **60%–76% extra GC allocations**, **86%–99.9% more thunks**, and **50%–83% more function calls**.

## Bad

```nix
lib.cartesianProduct { }
lib.attrsToList { }
lib.crossLists (a: b: a + b) [ [ ] [ 1 2 ] ]
```

## Good

```nix
[ { } ]
[ ]
[ ]
```

## How to fix

Run `nixperf lint -fix` or replace directly with `[ { } ]` or `[ ]`.

## Related

[PERF213](#perf213), [PERF219](#perf219), [PERF226](#perf226)
