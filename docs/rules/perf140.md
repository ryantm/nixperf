# PERF140: `(lib.partition p xs).right` / `.wrong` builds two lists and discards half instead of `builtins.filter` {#perf140}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF140` |
| **Slug** | `partition-single-side-over-filter` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF140]` |

## Why it hurts

`lib.partition` (re-exporting `builtins.partition`) evaluates the predicate on every element of `xs`, allocates **two** separate result lists (`right` and `wrong`), and wraps them in a 2-key `{ right; wrong; }` attribute set. Immediately selecting only `.right` or `.wrong` discards the other list and the wrapper attrset right after construction.

Replacing single-side projections with `builtins.filter` constructs only the requested list with no discarded sibling array or wrapper attrset. In **C++ Nix**, this eliminates **21%–82% of GC allocations** for `.right` and **40%–95% of GC allocations** for `.wrong`. In **`iets`**, the savings are amplified because bump-allocated worker arenas never reclaim the discarded half of the partition mid-evaluation, keeping those dead list pointers in RSS until evaluation finishes.

## Before (slow)

```nix
positives = (lib.partition (x: x > 0) items).right;
nonPositives = (lib.partition (x: x > 0) items).wrong;
```

## After (fast)

```nix
positives = builtins.filter (x: x > 0) items;
nonPositives = builtins.filter (x: !(x > 0)) items;
```

## When to ignore / Edge cases

- **When you need BOTH halves**: If you consume both `.right` and `.wrong` of the same list, bind `let parts = builtins.partition (x: x > 0) items; in ...` once instead of running two separate `builtins.filter` passes (which would evaluate the predicate twice per element). `nixperf` only flags immediate `(lib.partition ...).right` / `.wrong` selections where the other half is unreachable.
- **Named predicate functions on `.wrong`**: For `(lib.partition isOk items).wrong`, negating requires a tiny wrapper lambda `builtins.filter (x: !(isOk x)) items`, which `nixperf lint -fix` generates automatically while avoiding parameter capture.
- Suppress specific cases with `# nixperf: ignore[PERF140]`.

## See also

[PERF033](#perf033), [PERF076](#perf076), [PERF136](#perf136)
