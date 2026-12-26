# PERF234 — Single-use `let` binding allocates an intermediate collection before a fusable consumer (cross-`let` deforestation) {#perf234}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF234` (`let-deforestation-fusion`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

Using demand/usage cardinality analysis (`0 | 1 | ω`, Sergey, Peyton Jones, Vytiniotis, POPL 2014) and shortcut deforestation, `PERF234` detects non-recursive `let` bindings used **exactly once** (linear cardinality `1`, outside lambdas) whose producer (`map`, `filter`, `attrNames`, `filterAttrs`, `unique`, `reverseList`) flows directly into a fusable consumer (`concatLists`, `elem`, `any`, `all`, `filter`, `length`, `== [ ]`, `attrNames`/`attrValues`). Splitting a producer and consumer across a single-use `let` variable does not stop Nix from materializing the entire intermediate list or attrset.

- **C++ Nix**: Deforesting the intermediate binding eliminates temporary list/attrset allocations (**-22.5% to -95% GC allocations**), reduces thunk and `Env` churn, and unlocks early short-circuiting (`any`/`all`) or `O(log n)` lookup (`hasAttr`).
- **`iets` (`iets-amplified`)**: Because `iets` never reclaims dead intermediate allocations mid-evaluation, every deforested single-use collection directly reduces permanent bump-arena bytes and peak RSS.

## Before (slow)

```nix
let
  mapped = builtins.map f xs;
in
builtins.concatLists mapped
```

```nix
let
  keys = builtins.attrNames attrs;
in
builtins.elem targetKey keys
```

## After (fast)

```nix
builtins.concatMap f xs
```

```nix
builtins.hasAttr targetKey attrs
```

## When to ignore / Edge cases

- **Multi-use bindings**: Bindings referenced more than once (`ω` cardinality) or captured inside a lambda are automatically skipped so work is never duplicated.
- **Readability / naming complex subexpressions**: If an intermediate `let` name serves primarily as documentation on a small cold collection, suppress with `# nixperf: ignore[PERF234]`.
- **Short-circuiting edge cases**: When fusing `filter` into `any`/`all`, elements after the first deciding element are no longer evaluated (faster, unless you relied on forcing errors in later elements).

## See also

[PERF006](#perf006), [PERF008](#perf008), [PERF009](#perf009), [PERF033](#perf033), [PERF239](#perf239), [RT031](#rt031)
