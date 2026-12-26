# PERF176 — Counting list length with `foldl'` instead of `builtins.length` {#perf176}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF176` |
| **Slug** | `foldl-count-length` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF176]` |

## Why it hurts

Nix lists are contiguous length-prefixed arrays, not singly-linked lists. Counting elements with `builtins.foldl' (acc: _: acc + 1) 0 xs` (or with a non-zero initial offset `init`) turns an $O(1)$ header read into an $O(n)$ traversal that allocates $n$ closure `Env` frames, dispatches $n$ pure-Nix lambda calls, and executes $n$ integer additions.

- **C++ Nix**: `builtins.length xs` reads `v.listSize()` directly in C++ in $O(1)$ time with zero closure dispatches, zero `Env` allocations, and zero Boehm GC pressure.
- **`iets`**: Replaces an $O(n)$ sequential fold chain in the thunk graph and $n$ arena-allocated `Env` frames with a single $O(1)$ primop read.

## Before (slow)

```nix
{
  total = builtins.foldl' (acc: _: acc + 1) 0 items;
  withOffset = builtins.foldl' (acc: _: acc + 1) baseCount items;
}
```

## After (fast)

```nix
{
  total = builtins.length items;
  withOffset = baseCount + builtins.length items;
}
```

## When to ignore / Edge cases

- **Strictness on `init`**: `builtins.foldl'` forces `init` to WHNF even on `[ ]`; `init + builtins.length xs` also forces `init` (as an integer/float), preserving strictness for numeric initial values.
- **Conditional counting**: Counting only elements matching a predicate (`acc: x: if pred x then acc + 1 else acc`) is not matched by `PERF176` — for that, see [PERF103](#perf103) and [PERF115](#perf115).
- **Empty-list check**: If you only compare the count to `0` (`builtins.length xs == 0`), prefer `xs == [ ]` ([PERF027](#perf027)). Suppress with `# nixperf: ignore[PERF176]`.

## See also

[PERF027](#perf027), [PERF103](#perf103), [PERF115](#perf115), [RT016](#rt016)
