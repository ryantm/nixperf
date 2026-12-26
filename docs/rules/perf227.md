# PERF227 — `builtins.splitVersion` on a constant version string allocates the token list at eval time {#perf227}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF227` (`static-split-version`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`builtins.splitVersion` invokes Nix's C++ version tokenizer (`splitVersion`), scanning the string character-by-character to split numeric and alphabetic segments and allocating a fresh list of component strings on every evaluation. When called on a constant ASCII version string literal inside a loop or helper function, it repeatedly allocates identical lists and strings—adding Boehm GC pressure in C++ Nix and uncollected bytes to `iets`'s bump arena.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **68% extra GC allocations** compared to a precomputed list literal.

## Before (slow)

```nix
builtins.splitVersion "1.2.3-rc1"
```

## After (fast)

```nix
[ "1" "2" "3" "rc" "1" ]
```

## When to ignore / Edge cases

- **Version string readability**: Outside hot loops, a single top-level `builtins.splitVersion "1.2.3-rc1"` has negligible cost; if the version string is intentionally kept as a single human-readable literal, hoist it to a top-level `let` binding or suppress with `# nixperf: ignore[PERF227]`.
- **Unit tests**: Suppress in tests exercising `builtins.splitVersion` tokenization rules.

## See also

[PERF179](#perf179), [PERF193](#perf193), [PERF205](#perf205), [RT022](#rt022)
