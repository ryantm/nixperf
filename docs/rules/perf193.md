# PERF193 — Static `lib.versions.pad` or `lib.fixedWidthNumber` on constants {#perf193}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF193` |
| **Slug** | `static-versions-pad-and-fixed-width` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF193]` |

## Why it hurts

In Nixpkgs, `lib.versions.pad n ver` splits the version with `builtins.splitVersion`, appends `"0"` elements via `lib.genList`, takes `n` items, and rejoins with `builtins.concatStringsSep "."`. Likewise, `lib.fixedWidthNumber width n` converts `n` to a string, computes padding length, generates `"0"` characters in pure Nix, and concatenates them. Calling either helper on constant literals runs all of that pure-Nix list and string machinery on every evaluation for a fixed output string.

- **C++ Nix**: Folding constant calls into direct string literals eliminates **96%–99.7% of GC allocations**, **99.9%–100% of thunks**, and **92%–95% of `Env` frames and Nix calls**.
- **`iets`**: Prevents dead version-component lists, padding lists, and helper thunks from occupying permanent space in worker bump arenas.

## Before (slow)

```nix
{
  paddedVersion = lib.versions.pad 3 "1.2";
  paddedIndex = lib.fixedWidthNumber 4 7;
}
```

## After (fast)

```nix
{
  paddedVersion = "1.2.0";
  paddedIndex = "0007";
}
```

## When to ignore / Edge cases

- **Unit tests**: In Nixpkgs, the only 2 occurrences of `PERF193` are inside `lib/tests/misc.nix` unit-testing `lib.versions.pad` itself! Always suppress with `# nixperf: ignore[PERF193]` in test suites validating the helper.
- **Dynamic inputs**: Calls with a variable (`lib.versions.pad 3 version` or `lib.fixedWidthNumber 4 idx`) are never flagged.

## See also

[PERF173](#perf173), [PERF179](#perf179), [PERF194](#perf194), [PERF205](#perf205)
