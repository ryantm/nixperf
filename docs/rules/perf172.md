# PERF172 — `head`, `last`, or `elemAt` on a literal list {#perf172}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF172` |
| **Slug** | `static-literal-list-index` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF172]` |

## Why it hurts

Indexing directly into a literal list (`builtins.head [ a b ]`, `lib.last [ a b ]`, or `builtins.elemAt [ a b c ] 1`) allocates a contiguous `Value*` array for all elements, creates lazy thunks for every discarded sibling element, and performs a primop (or pure-Nix `lib.last`) call just to extract one statically known expression.

- **C++ Nix**: Referencing the indexed element directly eliminates the list allocation, discarded-element thunks, and primop/wrapper dispatch, cutting **68%–95% of GC allocations** and **98%–100% of thunks and lookups**.
- **`iets`**: Avoids allocating throwaway list storage and unforced sibling thunks in worker bump arenas, reducing IR node count and arena footprint.

## Before (slow)

```nix
{
  first = builtins.head [ "alpha" "beta" ];
  second = builtins.elemAt [ a b c ] 1;
}
```

## After (fast)

```nix
{
  first = "alpha";
  second = b;
}
```

## When to ignore / Edge cases

- **Laziness**: In Nix, `builtins.head [ a (throw "boom") ]` does not force the discarded elements, so replacing it with `a` is strictly semantics-preserving!
- **Out-of-bounds indices**: `PERF172` only fires when the index is a constant integer strictly within `[0, len - 1]`; invalid/out-of-bounds indices (such as negative tests) are untouched.
- **Unit tests**: If you are explicitly unit-testing `builtins.head`, `lib.last`, or `builtins.elemAt` on literal inputs, suppress with `# nixperf: ignore[PERF172]`.

## See also

[PERF059](#perf059), [PERF076](#perf076), [PERF188](#perf188), [RT027](#rt027)
