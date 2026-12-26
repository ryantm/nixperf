# PERF160: `lib.concatLines` on an empty or small static string list allocates at evaluation time {#perf160}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF160` |
| **Slug** | `lib-concat-lines-small-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF160]` |

## Why it hurts

`lib.concatLines` is a pure-Nix helper that calls `builtins.concatStringsSep "\n"` and appends a trailing `"\n"` (returning `""` for `[ ]`). Passing `[ ]` or a small literal list of constant strings (`<= 8` elements) allocates a list array, invokes pure-Nix `lib.concatLines`, allocates an `Env` frame, and concatenates the strings on every evaluation to construct a completely static string.

Writing the constant string directly (either `"line1\nline2\n"` or an indented multi-line `''...''` string) constructs the value at parse time with zero runtime allocations. In **C++ Nix**, this eliminates **73%–96% of GC allocations**, **99.9%–100% of thunks**, and **75% of `Env` frames and Nix function calls**. In **`iets`**, skipping the runtime list and string concatenation avoids retaining temporary buffers in bump-allocated worker arenas.

## Before (slow)

```nix
header = lib.concatLines [ "line1" "line2" ];
empty = lib.concatLines [ ];
```

## After (fast)

```nix
header = "line1\nline2\n";
empty = "";
```

Or, for multi-line readability with the exact same zero runtime overhead:

```nix
header = ''
  line1
  line2
'';
```

## When to ignore / Edge cases

- **Empty list vs non-empty trailing newline**: `lib.concatLines [ ]` evaluates to `""` (no newline), whereas `lib.concatLines [ "a" ]` evaluates to `"a\n"` (trailing newline included).
- **Larger or dynamic lists**: Lists with more than 8 elements or any dynamic/interpolated expression are not flagged by `PERF160` (for `lib.concatLines (map ...)` see [PERF138](#perf138)).
- **Readability**: As an `info` rule, suppress with `# nixperf: ignore[PERF160]` if you prefer keeping a list of lines for diff ergonomics.

## See also

[PERF099](#perf099), [PERF138](#perf138), [PERF143](#perf143)
