# PERF025: Recursive `tail` copies the remaining list array on every step {#perf025}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF025` |
| **Slug** | `recursive-tail` |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF025]` |

## Why it hurts

Unlike Haskell or Lisp, Nix lists are contiguous arrays of `Value*` pointers, not linked cons-cells. Every call to `builtins.tail xs` (or `lib.drop 1 xs` / `lib.init xs`) allocates a fresh array of length `n - 1` and copies `n - 1` pointers. Recursing via `go (builtins.tail xs)` copies `(n - 1) + (n - 2) + ... + 1 = O(n²)` pointers and pushes `O(n)` call frames:

- **C++ Nix**: Massive `O(n²)` allocation churn and deep recursion stack ([RT002](#rt002), [RT019](#rt019), [RT027](#rt027)). In `nixpkgs`, switching `lib.lists.compareLists` from `tail` recursion to indexed `elemAt` on a 5,000-element list cut memory from **192 MiB down to 1.2 MiB (-99.4%)**.
- **`iets`**: Every discarded `n - k` tail slice remains permanently allocated in bump worker arenas ([RT031](#rt031)), causing quadratic permanent RSS blowup.

Observed across 6 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# O(n^2) memory copies: each `builtins.tail` allocates and copies the remaining array
let
  sum = xs: if xs == [ ] then 0 else builtins.head xs + sum (builtins.tail xs);
in
sum list
```

## After (fast)

```nix
# Prefer native O(n) foldl' / map / genList whenever possible
builtins.foldl' (acc: x: acc + x) 0 list

# When custom recursion with early exit is needed, pass an integer index:
let
  len = builtins.length list;
  go = i: acc: if i == len then acc else go (i + 1) (acc + builtins.elemAt list i);
in
go 0 0
```

## When to ignore / Edge cases

- **Early-exit hot paths on index 0**: In list comparators called inside `builtins.sort`, most pairs differ at index `0`. Compare `builtins.head a` and `builtins.head b` first before binding `length` and entering the indexed helper so tiny/early-exit comparisons stay fast.
- **Bounded tiny recursion**: Recursing over a guaranteed 2–5 element path list has negligible cost; suppress with `# nixperf: ignore[PERF025]`.

## See also

[RT002](#rt002), [RT019](#rt019), [RT027](#rt027), [RT031](#rt031), [PERF001](#perf001), [PERF012](#perf012), [PERF041](#perf041)
