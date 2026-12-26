# PERF214 — `lib.strings.charToInt` on a constant ASCII character literal {#perf214}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF214` (`static-char-to-int`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Nix has no native byte/ord primop, so `lib.strings.charToInt` is implemented in pure Nix as a dynamic attribute lookup into a 128-entry `asciiTable` attrset. Calling `lib.strings.charToInt "A"` forces the pure-Nix wrapper, hashes/interns the character into the `SymbolTable`, binary-searches `asciiTable`, and returns the integer `65`. Repeating this on constant character literals inside parsers or encoders allocates unnecessary thunks and lookups in C++ Nix and wastes bump-arena space in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-61.8% to -97.1% GC allocations**, **-99.8% thunks**, and **-99.3% to -100.0% lookups**.

## Before (slow)

```nix
let
  asciiZero = lib.strings.charToInt "0";
  asciiA = lib.strings.charToInt "A";
in
code >= asciiZero && code <= asciiA
```

## After (fast)

```nix
let
  asciiZero = 48; # '0'
  asciiA = 65;    # 'A'
in
code >= asciiZero && code <= asciiA
```

## When to ignore / Edge cases

- **Readability on cold constants**: If `let asciiA = lib.strings.charToInt "A"; in ...` is evaluated once at module top level (never inside a loop) and you prefer self-documenting character constants over numeric ASCII codes, hoisting it outside loops is already `O(1)`; suppress with `# nixperf: ignore[PERF214]`.
- **Unit tests**: In `nixpkgs`, the sole occurrence is `lib/tests/misc.nix` unit-testing `strings.charToInt`; suppress in test files.

## See also

[PERF207](#perf207), [PERF220](#perf220), [RT008](#rt008)
