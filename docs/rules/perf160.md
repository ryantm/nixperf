# PERF160: `lib.concatLines` on an empty or small static string list allocates at evaluation time {#perf160}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF160` |
| **Slug** | `lib-concat-lines-small-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-Fixable** | Yes |
| **Suppress** | `# nixperf: ignore[PERF160]` |

## Overview

Calling `lib.concatLines` on `[ ]` or a small static list of string literals allocates a list, runs `builtins.concatStringsSep "\n"`, and appends a trailing newline on every evaluation.

## Why this is slow

Folding small constant `lib.concatLines [ "a" "b" ]` directly into `"a\nb\n"` eliminates **73%–96% of GC allocations**, **99.9%–100% of thunks**, and **75% of `Env` frames and Nix function calls**.

## Bad

```nix
lib.concatLines [ "line1" "line2" ]
```

## Good

```nix
"line1\nline2\n"
```

## How to fix

Run `nixperf lint -fix` or write the multi-line string literal directly.

## Related

[PERF099](#perf099), [PERF138](#perf138)
