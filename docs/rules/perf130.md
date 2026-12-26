# PERF130: `lib.compareLists lib.compare` runs O(n^2) pure-Nix `tail` recursion instead of native list comparison {#perf130}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF130` |
| **Slug** | `compare-lists-with-compare` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF130]` |

## Why it hurts

`lib.compareLists` recursively traverses both lists in pure Nix using `builtins.head` and `builtins.tail` on each step. Because Nix lists are contiguous pointer arrays rather than linked cons-cells, every `builtins.tail` call allocates a fresh array of length `k - 1` and copies all remaining pointers. Comparing two lists of length N with a long shared prefix copies `O(N^2)` pointers and spawns `O(N)` recursive Nix closure frames and `lib.compare` thunks.

Meanwhile, Nix's built-in C++ comparison operators (`<`, `>`, `<=`, `>=`, `==`, `!=`) already compare lists lexicographically in O(N) time with zero list copies and zero Nix function calls! In **C++ Nix**, switching to native operators eliminates **99.5%–100% of GC allocations**, **97%–99.8% of thunks**, and **100% of Nix calls** (and avoids recursive-tail churn flagged by [RT019](#rt019)). In **`iets`**, the quadratic `tail` copies are permanently retained in bump-allocated worker arenas until evaluation ends, turning a simple comparison into O(N^2) peak RSS growth.

## Before (slow)

```nix
isOlder = lib.compareLists lib.compare verA verB < 0;
isSame = lib.compareLists lib.compare pathA pathB == 0;
```

## After (fast)

```nix
isOlder = verA < verB;
isSame = pathA == pathB;
```

## When to ignore / Edge cases

- **Custom element comparators**: `lib.compareLists customCmp a b` (where `customCmp` is *not* `lib.compare`, e.g., `builtins.compareVersions`) is not flagged because native `<` cannot substitute a custom ordering.
- **Three-way integer result (`-1` / `0` / `1`)**: Bare calls not directly compared against `0` (e.g., passing `lib.compareLists lib.compare` as a comparator to another function) receive an advisory diagnostic without an auto-fix; refactor callers to use `<` / `==` where possible.
- **Mixed element types**: Native `<` requires comparable elements at the first differing index (same as `lib.compare`, which delegates to `<` and `>`).
- Suppress specific cases with `# nixperf: ignore[PERF130]`.

## See also

[PERF025](#perf025), [PERF101](#perf101), [RT019](#rt019)
