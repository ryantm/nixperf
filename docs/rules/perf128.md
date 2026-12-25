# PERF128: `length (lib.splitString sep s) > 1` runs double-pass regex splitting instead of `lib.hasInfix` {#perf128}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF128` |
| **Slug** | `length-split-string-infix-check` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF128]` |

## Overview

Testing whether a non-empty delimiter `sep` appears inside `s` via `builtins.length (lib.splitString sep s) > 1` (or `!= 1`, `>= 2`, `== 1`, `<= 1`, `< 2`) splits the entire string only to discard every token.

## Why this is slow

`lib.splitString` invokes C++ `builtins.split`, which runs `std::regex_search` twice over the entire string, filters out match lists, and copies every segment with `addContextFrom`. Replacing with `lib.hasInfix sep s` (which checks a single `builtins.replaceStrings` / substring match) saves **86%–97% of GC allocations**, **85%–87% of thunks**, and **75%–80% of `Env` frames**.

## Bad

```nix
lib.length (lib.splitString "/" conf.privateKey) > 1
```

## Good

```nix
lib.hasInfix "/" conf.privateKey
```

## How to fix

Run `nixperf lint -fix` or replace `length (lib.splitString sep s) > 1` with `lib.hasInfix sep s` (and `== 1` with `!(lib.hasInfix sep s)`) for non-empty static separators.

## Related

[PERF121](#perf121), [RT011](#rt011)
