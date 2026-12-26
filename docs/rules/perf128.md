# PERF128: `length (lib.splitString sep s) > 1` runs double-pass regex splitting instead of `lib.hasInfix` {#perf128}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF128` |
| **Slug** | `length-split-string-infix-check` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF128]` |

## Why it hurts

`lib.splitString sep s` escapes `sep` into a POSIX extended regular expression, calls C++ `builtins.split` (which runs two regex scans over `s` and allocates an alternating list of unmatched substrings and match-capture lists), filters out the match lists in pure Nix, and copies string context via `addContextFrom` onto every fragment. Testing `builtins.length (lib.splitString sep s) > 1` (or `!= 1`, `>= 2`, `== 1`, `<= 1`, `< 2`) throws away the entire allocated list of substrings just to answer a boolean substring-presence question.

In **C++ Nix**, replacing this with `lib.hasInfix sep s` eliminates **86%–97% of GC allocations**, **85%–87% of thunks**, and **75%–80% of `Env` frames** (and avoids regex split storms surfaced by [RT011](#rt011)). In **`iets`**, avoiding the discarded split list prevents permanent worker-arena bloat, since bump arenas do not reclaim temporary lists mid-evaluation.

## Before (slow)

```nix
hasSlash = lib.length (lib.splitString "/" conf.privateKey) > 1;
noColon = builtins.length (lib.splitString ":" hostPort) == 1;
```

## After (fast)

```nix
hasSlash = lib.hasInfix "/" conf.privateKey;
noColon = !(lib.hasInfix ":" hostPort);
```

## When to ignore / Edge cases

- **Empty separator**: `nixperf` intentionally requires a static **non-empty** separator because `builtins.length (lib.splitString "" "") == 1` (`> 1` is `false`), whereas `lib.hasInfix "" ""` is `true`.
- **Hot loops with static literals**: Inside a tight traversal loop with a constant ASCII delimiter, `builtins.match ".*<escaped>.*" "${s}" != null` is even faster than `lib.hasInfix` (see [PERF165](#perf165)).
- **Coercion / string context**: Both `lib.splitString` and `lib.hasInfix` coerce path-like inputs via string interpolation (`"${s}"`), preserving semantics for strings and derivations.
- Suppress specific cases with `# nixperf: ignore[PERF128]`.

## See also

[PERF121](#perf121), [PERF143](#perf143), [PERF165](#perf165), [RT011](#rt011)
