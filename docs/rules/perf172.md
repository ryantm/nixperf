# PERF172: `head`, `last`, or `elemAt` on a literal list allocates the full list to extract one element {#perf172}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF172` |
| **Slug** | `static-literal-list-index` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF172]` |

## Overview

Indexing directly into a literal list (`builtins.head [ a b ]`, `lib.last [ a b ]`, or `builtins.elemAt [ a b c ] 1`) allocates the list and thunks for discarded elements.

## Why this is slow

Using the indexed element directly eliminates **68%–95% of GC allocations** and **98%–100% of thunks and lookups**.

## Bad

```nix
builtins.elemAt [ a b c ] 1
```

## Good

```nix
b
```

## How to fix

Run `nixperf lint -fix` or reference the indexed element directly.

## Related

[PERF059](#perf059), [PERF076](#perf076)
