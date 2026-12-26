# PERF158: `lib.range` or `lib.toInt` on constant literals computes static values at evaluation time {#perf158}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF158` |
| **Slug** | `static-lib-range-and-to-int` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF158]` |

## Why it hurts

- `lib.range first last` runs pure-Nix `if first > last then [] else builtins.genList (n: first + n) (last - first + 1)`, allocating curried closures, a `genList` lambda, and N addition thunks at evaluation time even when `first` and `last` are small constant integers (`<= 17` elements).
- `lib.toInt s` and `lib.toIntBase10 s` run C++ POSIX regex matching (`builtins.match`), list unpacking, and `builtins.fromJSON` in pure Nix on every evaluation even when `s` is already a constant decimal string literal like `"42"`.

Replacing small constant `lib.range` calls with literal integer lists and constant `lib.toInt` calls with integer literals eliminates **81%–98% of GC allocations**, **99.8%–100% of thunks**, and **100% of `Env` frames and Nix function calls** in **C++ Nix**. In **`iets`**, folding these constants avoids retaining dead `genList` thunks or regex/JSON-parse temporaries in bump-allocated worker arenas.

## Before (slow)

```nix
ports = lib.range 0 5;
timeout = lib.toInt "30";
```

## After (fast)

```nix
ports = [ 0 1 2 3 4 5 ];
timeout = 30;
```

## When to ignore / Edge cases

- **Large ranges (`> 17` elements)**: `nixperf` intentionally skips `lib.range` calls that would expand to more than 17 elements so source files stay readable; for large static ranges, `lib.range` (or `builtins.genList`) is fine.
- **Leading zeros in `lib.toInt` vs `lib.toIntBase10`**: `lib.toInt "08"` throws an error in Nixpkgs (to prevent octal confusion), whereas `lib.toIntBase10 "08"` returns `8`. `nixperf` only folds canonical decimal integers (`0` or `-?[1-9][0-9]*` within 64-bit signed integer range).
- **Negative numbers in lists**: Inside a Nix list literal, negative integers must be parenthesized (`[ (-2) (-1) 0 1 ]`) so Nix does not parse `-` as binary subtraction (`nixperf lint -fix` handles this automatically).
- **Unit tests**: Exclude or suppress test cases exercising `lib.range` / `lib.toInt` with `# nixperf: ignore[PERF158]`.

## See also

[PERF040](#perf040), [PERF143](#perf143), [PERF146](#perf146), [PERF148](#perf148)
