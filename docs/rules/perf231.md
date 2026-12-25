# PERF231: `head`/`last`/`elemAt` over `map` allocates an entire mapped list only to extract one element {#perf231}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF231` |
| **Slug** | `index-of-map-allocates-full-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF231]` |

## Overview

Calling `builtins.head (builtins.map f xs)`, `lib.last (builtins.map f xs)`, or `builtins.elemAt (builtins.map f xs) i` allocates an N-element thunk array for `map` even though only a single element is ever accessed.

## Why this is slow

Indexing `xs` first and applying `f` solely to the selected element avoids allocating the N-element intermediate list — eliminating **88%–94% of GC allocations**, **up to 98% of thunks**, and **32%–49% of function calls**.

## Bad

```nix
builtins.head (builtins.map (x: x.name) items)
builtins.elemAt (builtins.map builtins.toString xs) 0
```

## Good

```nix
(builtins.head items).name
builtins.toString (builtins.elemAt xs 0)
```

## How to fix

Run `nixperf lint -fix` (auto-fixes strict attribute-select lambdas and strict unary builtins) or index the input list before transforming the element.

## Related

[PERF037](#perf037), [PERF121](#perf121), [PERF135](#perf135)
