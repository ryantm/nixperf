# PERF143: `lib.splitString` on static string literals runs double-pass regex splitting at evaluation time {#perf143}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF143` |
| **Slug** | `static-split-string-literal` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF143]` |

## Overview

Calling `lib.splitString "." "a.b.c"` or `builtins.map (lib.splitString ".") [ "ui.border" "ui.title" ]` splits constant string literals at evaluation time to produce a constant list.

## Why this is slow

`lib.splitString` invokes C++ `builtins.split`, which escapes the delimiter, compiles/looks up a regex, runs `std::regex_search` twice across the string, filters out match lists, and copies string context for every token. Replacing static splits with literal lists cuts **80%–98% of GC allocations**, **99%–100% of thunks**, and **86%–88% of `Env` frames and Nix function calls**.

## Bad

```nix
builtins.map (lib.splitString ".") [
  "ui.border"
  "ui.title"
]
```

## Good

```nix
[
  [ "ui" "border" ]
  [ "ui" "title" ]
]
```

## How to fix

Run `nixperf lint -fix` or write the literal string lists directly.

## Related

[PERF121](#perf121), [PERF128](#perf128), [RT011](#rt011)
