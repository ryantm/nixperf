# PERF212 — `lib.naturalSort` / `lib.sortOn` on a 0–1 element literal list {#perf212}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF212` (`trivial-natural-sort-and-sort-on`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.naturalSort` and `lib.sortOn` are pure-Nix Schwarzian-transform wrappers: `lib.naturalSort` invokes `builtins.split` regex tokenization and `lib.toIntBase10` on every element, while `lib.sortOn f` maps every element into `{ key = f x; value = x; }` pairs before calling `builtins.sort` and projecting `.value`. Even on `[ ]` or a singleton `[ item ]`, Nix still allocates all intermediate closures, thunks, and wrapper lists—causing avoidable Boehm GC allocations in C++ Nix and permanent bump-arena growth in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-91.6% to -99.1% GC allocations**, **-99.9% to -100.0% thunks**, and **-75.0% to -84.0% `Env` frames and function calls**.

## Before (slow)

```nix
{
  empty = lib.naturalSort [ ];
  single = lib.naturalSort [ "v1.0" ];
  byName = lib.sortOn (x: x.name) [ pkg ];
}
```

## After (fast)

```nix
{
  empty = [ ];
  single = [ "v1.0" ];
  byName = [ pkg ];
}
```

## When to ignore / Edge cases

- **Strictness caveat on singletons**: On a 1-element list `[ x ]`, `builtins.sort` never calls the comparator, so `lib.sortOn f [ x ]` does not force `f x` and `lib.naturalSort [ x ]` does not force the tokenized key unless evaluated—making `[ x ]` semantically identical when `x` is valid. Note that if code relied on `lib.naturalSort` type-checking `x` only when forced via comparison, no check occurs on a singleton anyway.
- **Generated lists & tests**: Suppress with `# nixperf: ignore[PERF212]` in unit tests of `lib.naturalSort`/`lib.sortOn` or in templates where the list literal is expected to grow to multiple items later.

## See also

[PERF088](#perf088), [PERF101](#perf101), [PERF206](#perf206), [RT022](#rt022)
