# PERF139: `builtins.listToAttrs` on a static list of `{ name; value; }` literals instead of an attrset literal {#perf139}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF139` |
| **Slug** | `static-list-to-attrs-literal` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF139]` |

## Overview

Calling `builtins.listToAttrs` on a static list of `{ name = "k"; value = v; }` or `lib.nameValuePair "k" v` entries with distinct constant keys builds a list, N temporary attrsets, and sorts keys at runtime instead of using a direct attrset literal.

## Why this is slow

Nix parses static attrset literals `{ a = 1; b = 2; }` into pre-sorted binding tables at parse time. Replacing static `builtins.listToAttrs` with an attrset literal eliminates **65%–85% of GC allocations**, **62% of thunks**, and **94%–99.9% of lookups**.

## Bad

```nix
builtins.listToAttrs [
  (lib.nameValuePair "a" 1)
  (lib.nameValuePair "b" 2)
]
```

## Good

```nix
{ a = 1; b = 2; }
```

## How to fix

Run `nixperf lint -fix` or write the attrset literal directly.

## Related

[PERF057](#perf057), [PERF117](#perf117), [PERF129](#perf129)
