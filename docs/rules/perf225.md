# PERF225 — Emptiness check on `map`/`reverseList`/`sort`/`unique`/`listToAttrs`/`mapAttrs` allocates a throwaway container {#perf225}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF225` (`length-preserving-transform-empty-cmp`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

None of `map`, `reverseList`, `sort`, `unique`, `listToAttrs`, or `mapAttrs` can turn an empty container into a non-empty one or vice versa. Comparing their output against `[ ]` or `{ }` forces the evaluator to allocate the entire transformed list or attrset—and for `sort`/`unique`, even run `O(n log n)` or `O(n^2)` comparisons—only to check whether its size is zero and immediately throw it away.

- **C++ Nix**: Cuts **13%–96% of GC allocations** and **up to 99.7% of thunks**, turning `O(n)` / `O(n log n)` work into an `O(1)` length check.
- **`iets` (`iets-amplified`)**: Because `iets` does not run mid-evaluation garbage collection, every discarded transformed list or attrset permanently bloats the worker bump arena and peak RSS.

## Before (slow)

```nix
{
  none = builtins.map (x: x + 1) items == [ ];
  hasSome = lib.reverseList items != [ ];
  noPairs = builtins.listToAttrs pairs == { };
  noAttrs = builtins.mapAttrs (_: v: v.enable) services == { };
}
```

## After (fast)

```nix
{
  none = items == [ ];
  hasSome = items != [ ];
  noPairs = pairs == [ ];
  noAttrs = services == { };
}
```

## When to ignore / Edge cases

- **Strictness difference on `sort` / `unique` / `listToAttrs`**: `builtins.listToAttrs pairs == { }` forces `.name` on every element of `pairs` (throwing if an element is malformed), and `sort`/`unique` force elements when `length >= 2`. Replacing with `pairs == [ ]` avoids forcing elements—almost always desirable, unless you intentionally used the transform to assert element validity.
- **Type checks**: `map f xs == [ ]` throws if `xs` is not a list, whereas `xs == [ ]` returns `false` if `xs` is, say, `null`. Keep explicit type checks if `xs` is untyped, or suppress with `# nixperf: ignore[PERF225]`.

## See also

[PERF011](#perf011), [PERF027](#perf027), [PERF076](#perf076), [RT031](#rt031)
