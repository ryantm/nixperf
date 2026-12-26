# PERF156: `builtins.concatLists [ a b ]` allocates a wrapper list and thunks instead of `a ++ b` {#perf156}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF156` |
| **Slug** | `concat-lists-two-elem-literal` |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF156]` |

## Why it hurts

While `builtins.concatLists` is the right choice for flattening **three or more** lists (avoiding repeated intermediate copies from chained `++` operators), calling it on a **2-element** literal list `[ a b ]` does strictly more work than `a ++ b`: Nix must look up `concatLists`, allocate a 2-element outer list array, wrap `a` and `b` in list-element thunks, and dispatch the `concatLists` primop before performing the exact same single array copy that the native C++ `++` operator executes directly.

Replacing `builtins.concatLists [ a b ]` with `a ++ b` eliminates **55%–89% of GC allocations**, **99.3%–100% of wrapper thunks**, and **33% of lookups** in **C++ Nix**. In **`iets`**, avoiding the throwaway 2-element outer list and primop call keeps bump-allocated worker arenas cleaner.

## Before (slow)

```nix
allInputs = builtins.concatLists [ listA listB ];
```

## After (fast)

```nix
allInputs = listA ++ listB;
```

## When to ignore / Edge cases

- **3 or more lists**: Do **not** rewrite `builtins.concatLists [ a b c ... ]` into `a ++ b ++ c ++ ...` — for longer chains, `builtins.concatLists` avoids O(K) intermediate array copies and is actively recommended by [PERF038](#perf038). `nixperf` triggers `PERF156` *only* on exact 2-element list literals.
- **0 or 1 element**: `builtins.concatLists [ ]` (`[ ]`) and `builtins.concatLists [ a ]` (`a`) are simplified separately by [PERF076](#perf076).
- **Operator precedence**: `++` binds looser than function application, so `f (builtins.concatLists [ a b ])` becomes `f (a ++ b)` (`nixperf lint -fix` handles parenthesization automatically).
- Suppress specific cases (e.g., a list expected to grow to 3+ items) with `# nixperf: ignore[PERF156]`.

## See also

[PERF038](#perf038), [PERF061](#perf061), [PERF076](#perf076)
