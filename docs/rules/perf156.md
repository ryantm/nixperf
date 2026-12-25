# PERF156: `builtins.concatLists [ a b ]` allocates a wrapper list and thunks instead of `a ++ b` {#perf156}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF156` |
| **Slug** | `concat-lists-two-elem-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF156]` |

## Overview

Calling `builtins.concatLists [ a b ]` (or `lib.concatLists [ a b ]`) on a 2-element list literal allocates an outer 2-element list, two element thunks, and a primop lookup instead of running C++ `a ++ b` directly.

## Why this is slow

Replacing `builtins.concatLists [ a b ]` with `a ++ b` eliminates **55%–89% of GC allocations**, **99.3%–100% of thunks**, and **33% of lookups** (note: for 3+ lists, `concatLists` avoids repeated copying of earlier elements and remains preferred).

## Bad

```nix
builtins.concatLists [ listA listB ]
```

## Good

```nix
listA ++ listB
```

## How to fix

Run `nixperf lint -fix` or replace 2-element `concatLists [ a b ]` with `a ++ b`.

## Related

[PERF038](#perf038), [PERF061](#perf061), [PERF076](#perf076)
