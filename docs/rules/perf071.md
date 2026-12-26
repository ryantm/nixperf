# PERF071 — Checking list uniqueness via `length (lib.unique xs) == length xs` runs in O(n^2) {#perf071}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF071` (`length-unique-duplicate-check`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF071]` |

## Why it hurts

Validating that a list has no duplicates via `builtins.length (lib.unique xs) == builtins.length xs` (or `lib.allUnique xs`, which uses the same O(n^2) algorithm) runs pure-Nix quadratic deduplication just to compute a boolean.

- **C++ Nix:** `lib.unique` folds over `xs` with linear `builtins.elem` scans and `acc ++ [ e ]` array copies — **O(n^2)** comparisons and **O(n^2)** pointer copies on the Boehm GC heap. For lists of strings (or values with a unique `toString` representation), `builtins.groupBy (x: x) xs` partitions elements into a sorted C++ attrset in **O(n log n)** time, and comparing `builtins.length (builtins.attrNames ...)` to `builtins.length xs` checks uniqueness without quadratic copying.
- **`iets`:** Eliminates O(n^2) dead `acc ++ [ e ]` intermediate lists that would otherwise permanently occupy `iets`'s bump-allocated worker arenas (`RT031`).

Measured across `n = 5..500` strings: **77%–90% fewer GC allocations** (9.5x less memory at `n = 500`) and **~90% fewer thunks**. Occurs **6 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
assert builtins.length (lib.unique serviceNames) == builtins.length serviceNames;
serviceNames
```

## After (fast)

```nix
assert builtins.length (builtins.attrNames (builtins.groupBy (x: x) serviceNames)) == builtins.length serviceNames;
serviceNames
```

## When to ignore / Edge cases

- **Non-string elements:** `builtins.groupBy` requires its key function to return a string (with no string context if keys may carry store-path contexts — strip context or use `toString` cautiously). For integers or paths, `builtins.groupBy toString ports` works cleanly; for arbitrary nested attrsets/lists without a canonical string key, `lib.unique` (or sorting on a key) is required.
- **Very small lists (`n <= 10`):** On tiny constant-size lists, O(n^2) `lib.unique` is cheap in absolute terms; suppress when elements are non-strings or `n` is trivially bounded with `# nixperf: ignore[PERF071]`.

## See also

[PERF054](#perf054), [PERF055](#perf055), [PERF060](#perf060), [RT002](#rt002), [RT031](#rt031)
