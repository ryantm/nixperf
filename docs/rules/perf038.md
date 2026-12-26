# PERF038: Long chained list concatenation (`++`) copies intermediate arrays repeatedly {#perf038}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF038` |
| **Slug** | `chained-list-concat` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF038]` |

## Why it hurts

In Nix, `++` is right-associative (`a ++ (b ++ (c ++ ...))`), and lists are contiguous `Value*` arrays. Each `++` allocates a new array and copies both operands, so chaining `k` lists copies elements up to `k - 1` times in `O(k² * m)` instead of computing total length once:

- **C++ Nix**: Measured on 10-list chains (`n = 1..100` elements/list), replacing with single-pass native C++ `builtins.concatLists [ ... ]` reduces **GC allocations by 45%–80%** and **CPU by up to 17%** ([RT002](#rt002)).
- **`iets`**: Every intermediate suffix array `f ++ g`, `e ++ (f ++ g)`, ... stays permanently allocated in worker bump arenas without mid-eval GC, multiplying permanent RSS on large `buildInputs` or `configureFlags` chains ([RT031](#rt031)).

Very common in real codebases: 365 hits across `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Right-associative chain allocates 6 intermediate arrays and re-copies suffix elements
baseInputs
  ++ lib.optionals withGui guiInputs
  ++ lib.optionals withAudio audioInputs
  ++ lib.optionals withVideo videoInputs
  ++ lib.optionals withNet netInputs
  ++ lib.optionals withDocs docInputs
  ++ extraInputs
```

## After (fast)

```nix
# Sums total length in one native pass and copies every element exactly once
builtins.concatLists [
  baseInputs
  (lib.optionals withGui guiInputs)
  (lib.optionals withAudio audioInputs)
  (lib.optionals withVideo videoInputs)
  (lib.optionals withNet netInputs)
  (lib.optionals withDocs docInputs)
  extraInputs
]
```

## When to ignore / Edge cases

- **Short chains**: Only flags chains of **6 or more `++` operators (`>= 7` operands)**; short 2–5 operand concatenations have minimal overhead and are left untouched.
- **Parenthesization & inline comments**: Remember to parenthesize function applications inside `[ ... ]` (`(lib.optionals ...)`). Review `nixperf lint -fix` diffs if operands have interleaved explanatory `#` comments you want preserved; suppress intentional formatting with `# nixperf: ignore[PERF038]`.

## See also

[RT002](#rt002), [RT031](#rt031), [PERF001](#perf001), [PERF008](#perf008)
