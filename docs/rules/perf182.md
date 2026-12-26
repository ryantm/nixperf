# PERF182 — Static `lib.trim` or empty string-builder helpers {#perf182}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF182` |
| **Slug** | `static-trim-and-empty-string-builders` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF182]` |

## Why it hurts

Calling `lib.trim` on a constant string literal executes a pure-Nix regex (`builtins.match "[[:space:]]*(.*[^[:space:]])[[:space:]]*"`) on every evaluation just to strip whitespace already known at write time. Likewise, passing an empty list `[ ]` to `lib.makeBinPath`, `lib.makeLibraryPath`, `lib.makeSearchPath sub`, or `lib.escapeShellArgs` invokes pure-Nix closures, `map`, and `concatStringsSep` only to return `""`.

- **C++ Nix**: Folding these calls directly to string literals eliminates regex compilation/execution and pure-Nix helper overhead, cutting **87%–98% of GC allocations**, **99.8%–100% of thunks**, and **100% of `Env` frames and Nix calls**.
- **`iets`**: Prevents allocating dead regex match lists and curried helper thunks in bump-allocated worker arenas.

## Before (slow)

```nix
{
  banner = lib.trim "  hello world  \n";
  extraPath = lib.makeBinPath [ ];
  extraFlags = lib.escapeShellArgs [ ];
}
```

## After (fast)

```nix
{
  banner = "hello world";
  extraPath = "";
  extraFlags = "";
}
```

## When to ignore / Edge cases

- **Multiline indented strings**: Occasionally `lib.trim ''...''` is written intentionally to remove the trailing newline of a Nix `''...''` multiline block for readability; in a cold top-level definition, keeping it and suppressing with `# nixperf: ignore[PERF182]` has negligible runtime cost.
- **Placeholder empty lists**: If `lib.makeBinPath [ ]` is a temporary placeholder soon to hold packages, keep it or write `""` until packages are added.
- **Dynamic arguments**: Only constant string literals (for `lib.trim`) and literal `[ ]` (for path/shell-arg builders) are flagged.

## See also

[PERF173](#perf173), [PERF189](#perf189), [PERF200](#perf200), [RT011](#rt011)
