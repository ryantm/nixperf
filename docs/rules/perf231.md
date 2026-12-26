# PERF231 — `head`/`last`/`elemAt` over `map` allocates an entire mapped list only to extract one element {#perf231}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF231` (`index-of-map-allocates-full-list`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

Nix's `builtins.map` is spine-strict: evaluating `builtins.head (builtins.map f xs)`, `lib.last (builtins.map f xs)`, or `builtins.elemAt (builtins.map f xs) i` allocates a brand-new `N`-element pointer array and creates `N` lazy application thunks (`f x_0`, ..., `f x_{N-1}`) just to read **one** slot and throw away the other `N - 1` thunks.

- **C++ Nix**: Indexing `xs` first and applying `f` solely to the selected element cuts **88%–94% of GC allocations**, **up to 98% of thunks**, and **32%–49% of function calls**.
- **`iets` (`iets-amplified`)**: Because `iets` uses a bump-allocator arena without mid-eval GC, the discarded `N`-element mapped list and all `N - 1` unused thunks stay permanently allocated in peak RSS until evaluation exits.

## Before (slow)

```nix
{
  firstName = builtins.head (builtins.map (x: x.name) items);
  lastLabel = lib.last (builtins.map (x: x.label) items);
  nthString = builtins.elemAt (builtins.map builtins.toString xs) idx;
}
```

## After (fast)

```nix
{
  firstName = (builtins.head items).name;
  lastLabel = (lib.last items).label;
  nthString = builtins.toString (builtins.elemAt xs idx);
}
```

## When to ignore / Edge cases

- **Auto-fix coverage**: `nixperf lint -fix` safely auto-fixes strict attribute-select lambdas (`x: x.attr`) and strict unary builtins (`builtins.toString`, `builtins.baseNameOf`, etc.). For arbitrary user functions `f` (which might be lazy in their argument, e.g., `_: 1` on an empty list where `head (map (_: 1) [])` throws on `head` either way, or non-trivial lambdas), refactor manually.
- **Shared mapped list**: Only fuse when `map` is used solely for single-element indexing. If the mapped list is bound in a `let` and accessed multiple times, keep the shared binding.
- **Suppression**: Use `# nixperf: ignore[PERF231]` for tiny fixed lists where clarity of a pipeline matters more.

## See also

[PERF037](#perf037), [PERF121](#perf121), [PERF135](#perf135), [RT027](#rt027), [RT031](#rt031)
