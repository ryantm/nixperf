# PERF069 — Redundant 0–1 stage `lib.pipe` or fusable adjacent stages inside `lib.pipe` {#perf069}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF069` (`redundant-or-fusable-pipe`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF069]` |

## Why it hurts

`lib.pipe val functions` is implemented in pure Nix as `builtins.foldl' (x: f: f x) val functions`. Using `lib.pipe` with 0 or 1 stage pays list allocation and `foldl'` dispatch for a trivial expression, while multi-stage pipelines frequently place adjacent fusable stages back-to-back, hiding intermediate collection allocations:

- `(filter p) (filter q)` → single fused `builtins.filter`
- `(filterAttrs p) (filterAttrs q)` → single fused `lib.filterAttrs`
- `unique (filter p)` → filter first before O(n^2) `unique`
- `(sort cmp) reverseList` → single descending `builtins.sort`
- `(mapAttrs (_: v: body)) attrValues` → `builtins.attrValues` followed by `builtins.map`
- `(map f) flatten` (for 1-level lists) → `builtins.concatMap`

- **C++ Nix:** Each extra pipeline stage allocates a closure thunk in the stage list, dispatches through `foldl'`, and materializes a full throwaway intermediate list or attrset on the Boehm GC heap.
- **`iets`:** Every intermediate collection created between fusable pipeline stages remains permanently allocated in `iets`'s bump-allocated worker arena (`RT031`).

Measured benchmarks: unwrapping 0–1 stage `lib.pipe` saves **30%–98% GC allocations** and **71%–99.9% thunks**; fusing adjacent stages saves **15%–48% GC allocations**. Appears **19 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  filtered = lib.pipe xs [
    (builtins.filter (x: x > 0))
    (builtins.filter (x: x < 100))
  ];
  single = lib.pipe raw [ normalize ];
}
```

## After (fast)

```nix
{
  filtered = builtins.filter (x: (x > 0) && (x < 100)) xs;
  single = normalize raw;
}
```

## When to ignore / Edge cases

- **Multi-stage pipelines & E-Graph fusion:** For 3+ stage chains with deeper algebraic collapses (like `pipe xs [ (map ...) reverseList (filter ...) length ] > 0`), see [PERF239](#perf239) (`egraph-multi-step-fusion`).
- **Inline comments between stages:** Check diffs when running `nixperf lint -fix` on heavily commented pipelines to verify stage comments are preserved where expected.
- **Work-in-progress / extensible pipelines:** If a 1-stage `lib.pipe` is intentionally structured to match adjacent multi-stage pipelines for readability, suppress with `# nixperf: ignore[PERF069]`.

## See also

[PERF023](#perf023), [PERF030](#perf030), [PERF043](#perf043), [PERF052](#perf052), [PERF060](#perf060), [PERF067](#perf067), [PERF239](#perf239), [RT031](#rt031)
