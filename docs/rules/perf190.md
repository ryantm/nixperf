# PERF190 — Constant-predicate `any`/`all`/`count` or zero-count `lib.sublist` {#perf190}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF190` |
| **Slug** | `constant-predicate-list-quantifier` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF190]` |

## Why it hurts

Passing a constant boolean predicate `(_: true)` or `(_: false)` to `builtins.all`, `builtins.any`, or `lib.count` forces list traversal and allocates closure `Env` frames to compute a trivial result (`true`, `false`, `xs == [ ]`, `xs != [ ]`, `builtins.length xs`, or `0`). Similarly, `lib.sublist start 0 xs` invokes pure-Nix `builtins.genList` scaffolding and length/bounds arithmetic only to return `[ ]`.

- **C++ Nix**: Replacing constant-predicate quantifiers and zero-count `lib.sublist` with direct constants, `xs == [ ]` / `xs != [ ]`, or $O(1)$ `builtins.length xs` eliminates **98%–100% of GC allocations**, **99.8%–100% of thunks**, and **76%–100% of `Env` frames and Nix calls**.
- **`iets`**: Removes dead traversal thunks and $O(n)$ closure-frame allocations from worker bump arenas (and turns $O(n)$ `all (_: true)` / `any (_: false)` / `count` traversals into $O(1)$).

## Before (slow)

```nix
{
  total = lib.count (_: true) items;
  hasAny = builtins.any (_: true) items;
  isEmpty = builtins.all (_: false) items;
  none = lib.sublist 2 0 items;
}
```

## After (fast)

```nix
{
  total = builtins.length items;
  hasAny = items != [ ];
  isEmpty = items == [ ];
  none = [ ];
}
```

## When to ignore / Edge cases

- **Strictness on `xs` spine**: Note that `builtins.all (_: true) xs`, `builtins.any (_: false) xs`, `lib.count (_: false) xs`, and `lib.sublist start 0 xs` force `xs` to be a list (and `sublist` forces `start >= 0`), whereas simplifying to `true`, `false`, `0`, or `[ ]` becomes lazy in `xs` and won't throw if `xs` is a `throw` or non-list.
- **Shadowed `true`/`false` parameter**: `nixperf` guards against lambdas like `(true: true)` where `true` is a shadowed parameter name rather than the boolean constant.
- **Unit tests / placeholder predicates**: Suppress with `# nixperf: ignore[PERF190]` in test suites or stub predicates.

## See also

[PERF027](#perf027), [PERF103](#perf103), [PERF176](#perf176), [PERF200](#perf200), [RT016](#rt016)
