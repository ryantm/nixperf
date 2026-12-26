# PERF206 — Trivial `builtins.partition`/`groupBy` on `[ ]` or `builtins.sort` on 0–1 element literals {#perf206}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF206` (`empty-builtin-partition-sort-groupby`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Calling `builtins.partition p [ ]`, `builtins.groupBy f [ ]`, or `builtins.sort cmp` on `[ ]` or `[ x ]` dispatches through the C++ primop layer and allocates argument thunks, closure references, and temporary containers only to return a statically known result. In C++ Nix, repeated calls inside generated code or hot lambdas add unnecessary `Value` and `Env` allocations to Boehm GC; in `iets`, those transient thunk and wrapper allocations sit permanently in the worker bump arena until exit.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` subtracting pre-forced input baselines across `n ∈ {50, 500, 2000}`: **-34.9% to -89.1% GC allocations** (at `n=500`/`2000`) and **-98.0% to -100.0% thunks and lookups**.

## Before (slow)

```nix
{
  split = builtins.partition (x: x > 0) [ ];
  grouped = builtins.groupBy (x: x.kind) [ ];
  ordered = builtins.sort builtins.lessThan [ item ];
}
```

## After (fast)

```nix
{
  split = { right = [ ]; wrong = [ ]; };
  grouped = { };
  ordered = [ item ];
}
```

## When to ignore / Edge cases

- **Semantic note on `builtins.sort`**: `builtins.sort cmp [ x ]` does not invoke `cmp` or force `x` (returning a 1-element list with `x` still lazy), so replacing it with `[ x ]` preserves laziness identically. However, if the predicate/comparator expression itself is intentionally evaluated for error checking (not normally the case, since Nix does not force unused callback arguments on empty/singleton lists), keep it explicit.
- **Unit tests**: Tests verifying the behavior of `builtins.partition`, `builtins.groupBy`, or `builtins.sort` on empty or singleton inputs should suppress this rule with `# nixperf: ignore[PERF206]`.
- Outside hot loops, a single top-level occurrence has negligible wall-time cost.

## See also

[PERF101](#perf101), [PERF212](#perf212), [PERF218](#perf218), [RT022](#rt022)
