# PERF146: `lib.stringToCharacters` on a static ASCII string allocates `genList` + N `substring` thunks {#perf146}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF146` |
| **Slug** | `static-string-to-characters` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF146]` |

## Overview

Calling `lib.stringToCharacters` on a constant ASCII string literal (e.g., `lib.stringToCharacters "0123456789abcdef"`) runs `builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s)` on every evaluation to construct a constant character list.

## Why this is slow

Replacing static ASCII `lib.stringToCharacters` with a literal character list eliminates **77%–96% of GC allocations**, **96%–99.9% of thunks**, and **92% of `Env` frames and Nix function calls**. Non-ASCII strings are intentionally left untouched because Nix's `builtins.substring` slices bytes rather than Unicode code points.

## Bad

```nix
hexChars = lib.stringToCharacters "0123456789abcdef";
```

## Good

```nix
hexChars = [ "0" "1" "2" "3" "4" "5" "6" "7" "8" "9" "a" "b" "c" "d" "e" "f" ];
```

## How to fix

Run `nixperf lint -fix` or replace with a literal list of single-character strings.

## Related

[PERF076](#perf076), [PERF124](#perf124), [PERF143](#perf143)
