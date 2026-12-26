# PERF221 — `lib.strings.sanitizeDerivationName` on a constant string literal runs regex splitting at eval time {#perf221}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF221` (`static-sanitize-derivation-name`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.strings.sanitizeDerivationName` runs a multi-stage `lib.pipe` pipeline in pure Nix: `builtins.unsafeDiscardStringContext`, `builtins.match` (stripping leading dots), `builtins.split` (double-pass POSIX ERE `std::regex_search` in C++ Nix), `lib.concatMapStrings`, length truncation to 207 characters, and empty-string fallback to `"unknown"`. Calling it on a constant ASCII literal allocates intermediate regex match lists, closures, thunks, and temporary strings on every evaluation—driving Boehm GC overhead in C++ Nix and permanent bump-arena growth in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **up to 92% extra GC allocations**, **100% more thunks**, and **95.8% more function calls**.

## Before (slow)

```nix
lib.strings.sanitizeDerivationName "my pkg+1.0"
```

## After (fast)

```nix
"my-pkg+1.0"
```

## When to ignore / Edge cases

- **Dynamic inputs**: Always keep `lib.strings.sanitizeDerivationName` when the name comes from a variable, branch name, or external JSON/TOML manifest that may contain spaces, leading dots, or non-ASCII bytes.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF221]` in tests validating derivation-name sanitization behavior.
- **Cold top-level call**: A single top-level call evaluated once has negligible wall-time cost, though replacing it with the clean literal also improves readability.

## See also

[PERF204](#perf204), [PERF220](#perf220), [RT011](#rt011), [RT016](#rt016)
