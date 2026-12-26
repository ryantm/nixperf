# PERF143: `lib.splitString` on static string literals runs double-pass regex splitting at evaluation time {#perf143}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF143` |
| **Slug** | `static-split-string-literal` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF143]` |

## Why it hurts

`lib.splitString sep str` escapes `sep` with pure-Nix `escapeRegex`, calls C++ `builtins.split` (which compiles a POSIX extended regex and runs two scans over `str`), filters out alternating match-capture sublists in pure Nix, and propagates string context onto every output element. Calling it on constant string literals — or mapping `lib.splitString sep` over a literal list of constant strings — repeats that entire regex compilation, scanning, and list-filtering pipeline on every evaluation just to construct a fixed list of strings.

Writing the resulting literal list directly eliminates **80%–98% of GC allocations**, **99%–100% of thunks**, and **86%–88% of `Env` frames and Nix function calls** in **C++ Nix** (and avoids regex split churn tracked by [RT011](#rt011)). In **`iets`**, skipping runtime splitting avoids leaving discarded regex-match lists and `escapeRegex` intermediates permanently parked in bump-allocated worker arenas.

## Before (slow)

```nix
parts = lib.splitString "." "ui.border.active";
paths = builtins.map (lib.splitString ".") [ "ui.border" "ui.title" ];
```

## After (fast)

```nix
parts = [ "ui" "border" "active" ];
paths = [ [ "ui" "border" ] [ "ui" "title" ] ];
```

## When to ignore / Edge cases

- **Unit tests of `lib.splitString` itself**: In the `nixpkgs` audit, all 7 hits occurred in `lib/tests/misc.nix` testing `strings.splitString` behavior. Exclude test suites via `.nixperf.toml` or annotate intentional test assertions with `# nixperf: ignore[PERF143]`.
- **Empty separator**: `nixperf` skips `sep == ""` because `lib.splitString "" s` splits between every byte and has distinct edge behavior on `""`.
- **Readability of long delimited tables**: If a single long static string is intentionally stored compactly for readability and evaluated once at top level, you can suppress it with `# nixperf: ignore[PERF143]`.

## See also

[PERF121](#perf121), [PERF128](#perf128), [PERF146](#perf146), [RT011](#rt011)
