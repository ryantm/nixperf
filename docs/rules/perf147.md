# PERF147: `lib.lists.findFirstIndex` linearly scans a static string list instead of O(log n) attrset indexing {#perf147}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF147` |
| **Slug** | `find-first-index-static-enum` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF147]` |

## Why it hurts

`lib.lists.findFirstIndex` recursively walks its input list in pure Nix (via an internal recursive `go` helper or `foldl'`), allocating closure `Env` frames and invoking the predicate `(x: x == val)` on every element until a match is found. When the searched list is a static enumeration of distinct string literals (`[ "auto" "manual" "off" ... ]`), this does O(N) pure-Nix closure work on every lookup for a table that is known statically at parse time.

Replacing the scan with an attribute set index table `{ auto = 0; manual = 1; off = 2; }.${val} or default` turns an O(N) pure-Nix loop into a single O(log N) native C++ binary search on a parse-time sorted attrset. In **C++ Nix**, this cuts **46%–75% of GC allocations**, **99%–100% of thunks**, and **96% of `Env` frames and Nix function calls**. In **`iets`**, eliminating the recursive search frames prevents bump-arena accumulation when the lookup runs across many packages or modules.

## Before (slow)

```nix
modeIndex = lib.lists.findFirstIndex (x: x == mode) (-1) [ "auto" "manual" "off" ];
```

## After (fast)

```nix
modeIndex =
  if builtins.isString mode then
    { auto = 0; manual = 1; off = 2; }.${mode} or (-1)
  else
    (-1);
```

## When to ignore / Edge cases

- **Why the `builtins.isString` guard matters**: `lib.lists.findFirstIndex (x: x == val) default [ "a" "b" "c" ]` returns `default` if `val` is a non-string (e.g., `null` or an integer), whereas dynamic selection `{ ... }.${val} or default` throws a type error on non-strings! If `val` is already guaranteed to be a string (e.g., typed by a NixOS `types.enum` option), you can drop the `if builtins.isString` wrapper.
- **Duplicate entries or tiny lists**: `nixperf` skips lists with fewer than 3 elements and lists with duplicate strings (where `findFirstIndex` returns the first index while duplicate attrset keys are an error).
- **Expensive `val` expressions**: If `val` is not a cheap variable/selection, `nixperf` emits an advisory diagnostic rather than duplicating `val` in the auto-fix; bind `let v = ...; in` first.
- Suppress specific cases with `# nixperf: ignore[PERF147]`.

## See also

[PERF005](#perf005), [PERF086](#perf086), [PERF104](#perf104)
