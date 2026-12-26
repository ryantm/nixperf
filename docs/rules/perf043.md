# PERF043 — Nested `filter p (filter q xs)` allocates an intermediate filtered list {#perf043}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF043` (`filter-of-filter`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF043]` |

## Why it hurts

Applying `builtins.filter` twice back-to-back runs two separate traversals over the elements and allocates a throwaway intermediate `Value*` pointer array for every item passing the inner predicate `q`.

- **C++ Nix:** Each `builtins.filter` allocates a temporary vector, evaluates a predicate closure per element, and copies surviving pointers into a Boehm-GC-allocated Nix list. Fusing into a single `builtins.filter (x: q x && p x) xs` traverses `xs` once, allocates only the final list, and short-circuits `p x` whenever `q x` is `false`.
- **`iets`:** The discarded intermediate list cannot be reclaimed mid-evaluation in `iets`'s bump-allocated worker arenas, permanently inflating peak RSS proportional to the inner pass's survival rate.

Measured across `n = 5..500`: **28%–38% fewer GC allocations** and up to **20% fewer thunks** when fusing inline lambdas.

## Before (slow)

```nix
builtins.filter (x: x < 100) (builtins.filter (x: x > 0) numbers)
```

## After (fast)

```nix
builtins.filter (x: (x > 0) && (x < 100)) numbers
```

## When to ignore / Edge cases

- **Short-circuit order matters:** Always keep the inner predicate `q` on the left of `&&` so `p` is never evaluated on elements that `q` would have rejected (for example, `x != null && x.enable` or `builtins.isAttrs x && x ? foo`).
- **Named function predicates:** Fusing two already-defined function variables (`filter p (filter q xs)` → `filter (x: q x && p x) xs`) introduces a new lambda `Env` per element and can slightly regress CPU/allocations on very small lists when `q` is highly selective; inline lambda fusion (also handled by [PERF136](#perf136)) is where the clear win lies.
- Suppress intentionally staged filters with `# nixperf: ignore[PERF043]`.

## See also

[PERF006](#perf006), [PERF067](#perf067), [PERF069](#perf069), [PERF136](#perf136), [RT031](#rt031)
