# PERF211 — Static `lib.take`/`lib.drop`/`lib.init` on a literal list runs `genList`/`elemAt` at eval time {#perf211}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF211` (`static-literal-list-slice`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.take`, `lib.drop`, and `lib.init` are pure-Nix wrappers around `lib.lists.sublist`, which uses `builtins.genList` and `builtins.elemAt` to allocate a brand-new list copy element-by-element. When applied to a literal list `[ a b c d ]`, the evaluator allocates the full source list, computes index bounds in pure Nix, allocates closure `Env` frames for `genList`, and copies pointers into a second list—all to produce a slice that is statically known. In C++ Nix this creates avoidable thunk and Boehm GC pressure; in `iets`, both the discarded full list and the sliced copy remain allocated in the bump arena.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-72.7% to -99.1% GC allocations**, **-99.9% to -100.0% thunks**, and **-50.0% to -84.0% `Env` frames and function calls**.

## Before (slow)

```nix
{
  firstTwo = lib.take 2 [ a b c d ];
  rest = lib.drop 1 [ a b c d ];
  withoutLast = lib.init [ a b c ];
}
```

## After (fast)

```nix
{
  firstTwo = [ a b ];
  rest = [ b c d ];
  withoutLast = [ a b ];
}
```

## When to ignore / Edge cases

- **Laziness preserved**: Nix list elements are lazy thunks; slicing a literal list never forces dropped elements, so omitting dropped elements in the rewritten literal preserves exact evaluation semantics (including avoiding errors in dropped expressions).
- **Empty `lib.init [ ]`**: `lib.init [ ]` intentionally throws an error in Nixpkgs; the rule only rewrites valid non-empty literal slices.
- **Unit tests**: Suppress with `# nixperf: ignore[PERF211]` in tests verifying `lib.take`, `lib.drop`, or `lib.init`.

## See also

[PERF040](#perf040), [PERF215](#perf215), [RT027](#rt027)
