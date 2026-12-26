# PERF173 — Static `substring`, `replaceStrings`, or `fixedWidthString` on constant literals {#perf173}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF173` |
| **Slug** | `static-string-primop-fold` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF173]` |

## Why it hurts

Calling `builtins.substring`, `builtins.replaceStrings`, or `lib.fixedWidthString` when every argument is a constant literal allocates argument lists/thunks and runs primop string scanning (or pure-Nix padding loops for `lib.fixedWidthString`) on every evaluation to compute a string that is completely fixed at write time.

- **C++ Nix**: Folding constant string calls into direct string literals eliminates primop dispatch, temporary string buffers, and pure-Nix padding closures, saving **67%–99% of GC allocations** and **98%–100% of thunks and lookups** (especially when executed inside a loop or repeated module evaluation).
- **`iets`**: Removes dead intermediate string buffers and list/thunk allocations from worker bump arenas.

## Before (slow)

```nix
{
  replaced = builtins.replaceStrings [ "a" ] [ "b" ] "banana";
  prefix = builtins.substring 0 3 "nixpkgs";
  padded = lib.fixedWidthString 5 "0" "42";
}
```

## After (fast)

```nix
{
  replaced = "bbnbnb";
  prefix = "nix";
  padded = "00042";
}
```

## When to ignore / Edge cases

- **Escaped & indented (`''...''`) strings**: Watch out when folding strings containing escape sequences (`\n`, `\t`, `\"`) or multiline indented strings (`''...''`), where Nix strips common leading indentation — verify the resulting literal matches runtime behavior if rewriting manually.
- **Readability for formatted templates**: Occasionally authors write `builtins.replaceStrings [ "\n" ] [ " " ] ''...''` to wrap a long single-line argument across lines in source code for readability; in a cold one-shot expression, keeping it readable and suppressing with `# nixperf: ignore[PERF173]` is completely reasonable.
- **String context**: Only plain context-free string literals are matched; interpolated strings carrying derivation store-path context are never folded.

## See also

[PERF024](#perf024), [PERF076](#perf076), [PERF143](#perf143), [PERF179](#perf179), [PERF189](#perf189), [PERF193](#perf193)
