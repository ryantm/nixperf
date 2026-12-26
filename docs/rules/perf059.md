# PERF059 — `head (tail xs)` / `head (drop n xs)` / `last (reverseList xs)` copies the list just to index one element {#perf059}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF059` (`head-of-tail-or-drop`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF059]` |

## Why it hurts

Nix lists are contiguous C++ arrays of `Value*` pointers, **not** linked cons-cells. Slicing or reversing a list to read a single element copies an O(N) pointer array on the heap just to perform what should be an O(1) array index.

- **C++ Nix:**
  - `builtins.tail xs` allocates and copies an `N - 1` pointer array.
  - `lib.drop n xs` runs pure-Nix `builtins.genList` + `builtins.elemAt`, allocating an `N - n` array plus `N - n` index thunks.
  - `lib.reverseList xs` allocates an `N`-element reversed array of `elemAt` thunks.
  Replacing with `builtins.elemAt xs 1`, `builtins.elemAt xs n`, or `builtins.head xs` reads the single pointer in O(1) time with zero list allocation.
- **`iets`:** In bump-allocated worker arenas without mid-eval GC, the copied slice/reversed array and all its `genList` thunks permanently bloat arena RSS even though `N - 1` elements are immediately discarded.

Measured across `n = 5..2000`:
- `head (tail xs)` → `builtins.elemAt xs 1`: **40%–50% fewer GC allocations**, **33% fewer thunks**.
- `head (drop n xs)` → `builtins.elemAt xs n`: **50%–97% fewer GC allocations**, **95% fewer thunks**.

Occurs 4 times across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  second = builtins.head (builtins.tail parts);
  third = builtins.head (lib.drop 2 items);
  first = lib.last (lib.reverseList items);
}
```

## After (fast)

```nix
{
  second = builtins.elemAt parts 1;
  third = builtins.elemAt items 2;
  first = builtins.head items;
}
```

## When to ignore / Edge cases

- **Out-of-bounds errors:** Both `head (tail xs)` and `builtins.elemAt xs 1` throw on lists with fewer than 2 elements; error message wording differs slightly (`'tail' called on an empty list` vs `list index 1 is out of bounds`), which only matters in tests asserting exact Nix error text.
- **Negative `n` in `lib.drop`:** `lib.drop (-1) xs` returns `xs` rather than throwing, whereas `builtins.elemAt xs (-1)` throws. `nixperf lint -fix` therefore only auto-fixes `lib.drop n` when `n` is a non-negative integer literal.
- Suppress exceptions with `# nixperf: ignore[PERF059]`.

## See also

[PERF025](#perf025), [PERF041](#perf041), [RT027](#rt027), [RT031](#rt031)
