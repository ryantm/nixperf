# PERF216 — `builtins.attrValues` on a plain static attrset literal allocates a throwaway attrset {#perf216}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF216` (`static-attr-values-literal`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Calling `builtins.attrValues` on a plain, non-recursive attrset literal with static keys allocates a full `Bindings` array, interns and sorts its attribute keys lexicographically, and then copies the value pointers into a brand-new list—throwing away the attrset immediately. In C++ Nix this pays for `Bindings` allocation, symbol interning, sorting, and Boehm GC overhead; in `iets`, the throwaway attrset occupies worker bump-arena memory for the rest of evaluation.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-77.5% to -94.5% GC allocations** and **-98.0% to -100.0% thunks and lookups**.

## Before (slow)

```nix
# Allocates an attrset only to extract values sorted by key ("a", then "b")
builtins.attrValues {
  b = 2;
  a = x;
}
```

## After (fast)

```nix
[ x 2 ]
```

## When to ignore / Edge cases

- **Key-order subtlety**: `builtins.attrValues` always returns values in **lexicographical order of keys**, not source declaration order. The auto-fixer sorts keys accordingly; if you refactor manually, double-check key ordering (e.g., `"a"` precedes `"b"`).
- **Recursive (`rec { ... }`) or dynamic keys (`${k} = v`)**: Excluded from this rule because bindings may reference each other or have runtime-determined key order.
- **Named documentation / readability**: If an attrset literal was written solely as labeled documentation for a cold top-level list (never inside a loop), consider comments on list elements or suppress with `# nixperf: ignore[PERF216]`.

## See also

[PERF009](#perf009), [PERF217](#perf217), [RT014](#rt014)
