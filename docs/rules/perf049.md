# PERF049 — `concatMapStringsSep`/`concatMapStrings` with identity function instead of `builtins.concatStringsSep` {#perf049}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF049` (`identity-concat-map-strings`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF049]` |

## Why it hurts

`lib.concatMapStringsSep sep f xs` is implemented in pure Nix as `builtins.concatStringsSep sep (builtins.map f xs)` (and `lib.concatMapStrings` calls it with `""`). Passing an identity function (`x: x` or `lib.id`) performs a complete no-op `map` pass before joining.

- **C++ Nix:** `builtins.map` allocates a brand-new `N`-element list array and wraps every element in an identity application thunk; `builtins.concatStringsSep` then immediately forces every one of those `N` thunks, allocating and discarding `N` closure `Env` frames on the Boehm GC heap for zero transformation.
- **`iets`:** Allocates the duplicate mapped list and `N` identity thunks permanently in the bump-allocated worker arena before joining.

Measured across `n = 5..2000`: **30%–93% fewer GC allocations** and **~98% fewer thunks**. Occurs in `nixpkgs` (e.g., `wg-quick.nix`).

## Before (slow)

```nix
{
  joined = lib.concatMapStringsSep "\n" (line: line) lines;
  flat = lib.concatMapStrings lib.id chunks;
}
```

## After (fast)

```nix
{
  joined = builtins.concatStringsSep "\n" lines;
  flat = builtins.concatStringsSep "" chunks;
}
```

## When to ignore / Edge cases

- **Semantic equivalence:** `builtins.concatStringsSep sep xs` produces identical strings, string context, and type errors on non-string elements as `lib.concatMapStringsSep sep (x: x) xs`.
- **Non-identity callbacks:** If the callback coerces or formats elements (e.g., `x: toString x` or `x: "${x}\n"`), `concatMapStringsSep` is appropriate and this rule does not fire. Suppress edge cases with `# nixperf: ignore[PERF049]`.

## See also

[PERF042](#perf042), [PERF047](#perf047), [PERF076](#perf076), [RT023](#rt023)
