# PERF121: `head`/`last`/`elemAt N` over `lib.splitString` runs double-pass regex splitting to extract one segment {#perf121}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF121` |
| **Slug** | `head-or-last-of-split-string` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF121]` |

## Overview

`lib.splitString sep s` escapes `sep` into a regex, runs C++ `builtins.split` (which executes `std::regex_search` **twice** across the entire string: once via `std::distance` to pre-size the list, then again to populate it), filters out match lists, and runs `addContextFrom s` on every token — only for `head`, `last`, or `elemAt ... N` to throw away all other segments.

## Why this is slow

Extracting the first segment with a single-pass `builtins.match` reduces GC allocations by **82%–97%**, thunks by **~86%**, closure `Env` frames by **~67%**, and CPU by **33%–48%**.

## Bad

```nix
builtins.head (lib.splitString ":" entry)
```

## Good

```nix
let
  m = builtins.match "([^:]*):.*" entry;
in
if m == null then entry else builtins.head m
```

## How to fix

In hot paths, replace `head (lib.splitString sep s)` or `last (lib.splitString sep s)` with a single-pass `builtins.match` regex (keeping the regex string static so C++ Nix's `RegexCache` compiles it once).

## Related

[PERF105](#perf105), [RT011](#rt011)
