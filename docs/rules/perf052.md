# PERF052 — `lib.reverseList (builtins.sort ...)` allocates an extra reversed copy instead of inverting the comparator {#perf052}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF052` (`reverse-list-of-sort`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF052]` |

## Why it hurts

Sorting a list ascending and immediately wrapping it in `lib.reverseList` runs a second full O(N) pass in pure Nix just to reverse the output array.

- **C++ Nix:** `lib.reverseList xs` is implemented in pure Nix as `builtins.genList (i: builtins.elemAt xs (l - i - 1)) l`. After `builtins.sort` allocates the sorted `N`-element pointer array, `reverseList` allocates a second `N`-element array plus `N` index-arithmetic `elemAt` thunks and closure `Env` frames on the Boehm GC heap. Inverting the comparator sorts directly into descending order with a single C++ allocation.
- **`iets`:** The discarded ascending list and all `N` `genList`/`elemAt` thunks remain permanently allocated in `iets`'s bump-allocated worker arena, doubling peak list RSS.

Measured across `n = 5..2000`: **43%–95% fewer GC allocations** and **96%–99.9% fewer thunks**.

## Before (slow)

```nix
{
  newestFirst = lib.reverseList (builtins.sort (a: b: a < b) versions);
  topScores = lib.reverseList (builtins.sort builtins.lessThan scores);
}
```

## After (fast)

```nix
{
  newestFirst = builtins.sort (a: b: a > b) versions;
  topScores = builtins.sort (a: b: a > b) scores;
}
```

## When to ignore / Edge cases

- **Tie-breaking stability:** `builtins.sort` uses a stable sort (`std::stable_sort`). Reversing an ascending sort flips the relative order of equal-key elements, whereas sorting with `>` keeps equal-key elements in their original input order. For primitive scalars (strings, numbers) equal elements are indistinguishable, so `nixperf lint -fix` safely rewrites direct `builtins.lessThan`, `a: b: a < b`, and `a: b: a > b` comparators. For attrsets sorted by a projected key (`a.prio < b.prio`), verify whether tie order matters before changing manually.
- **`builtins.lessThan` fast path note:** For ascending sorts, keep `builtins.lessThan` (see [PERF101](#perf101)); for descending sorts, `a: b: a > b` still beats `reverseList (sort builtins.lessThan xs)` by a wide margin.
- Suppress exceptions with `# nixperf: ignore[PERF052]`.

## See also

[PERF041](#perf041), [PERF088](#perf088), [PERF101](#perf101), [RT022](#rt022), [RT031](#rt031)
