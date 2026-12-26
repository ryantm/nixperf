# PERF121 — `head`/`last`/`elemAt N` over `lib.splitString` runs double-pass regex splitting to extract one segment {#perf121}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF121` (`head-or-last-of-split-string`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF121]` |

## Why it hurts

`lib.splitString sep s` escapes `sep` into a regex, invokes `builtins.split` (which in C++ Nix runs `std::regex_search` across the **entire** string twice—once to count segments and once to materialize them), filters out the interleaved regex capture lists via `builtins.filter builtins.isString`, and copies every resulting substring with `addContextFrom`. Calling `builtins.head`, `lib.last`, or `builtins.elemAt ... 0` on that result discards every other allocated token immediately.

Extracting the first or last segment with a single-pass `builtins.match` regex eliminates 82%–97% of Boehm GC allocations, ~86% of thunks, and 33%–48% of CPU time in C++ Nix—and avoids permanently allocating all discarded split substrings and match lists in `iets`'s bump arenas.

## Before (slow)

```nix
builtins.map (entry: builtins.head (lib.splitString ":" entry)) entries
```

## After (fast)

```nix
builtins.map (
  entry:
  let
    m = builtins.match "([^:]*):.*" entry;
  in
  if m == null then entry else builtins.head m
) entries
```

## When to ignore / Edge cases

- **Cold one-shot expressions**: Outside loops (e.g. splitting a single `version` string once in a package recipe—common across Nixpkgs), `builtins.head (lib.splitString "." version)` runs once in microseconds and is significantly more readable than `builtins.match`. Prioritize fixing hits inside loops or library helpers.
- **Newlines in input**: Remember that `.` in POSIX extended regex (`builtins.match`) matches newlines in C++ Nix, and `builtins.match` anchors the entire string (`^...$`). Handle `m == null` (when the delimiter is absent) explicitly so behavior matches `splitString`.
- **Testing delimiter presence**: If you are checking `builtins.length (lib.splitString sep s) > 1`, use `lib.hasInfix sep s` instead (see [PERF128](#perf128)). Suppress cold one-shots with `# nixperf: ignore[PERF121]`.

## See also

[PERF088](#perf088), [PERF105](#perf105), [PERF128](#perf128), [RT011](#rt011)
