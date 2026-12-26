# PERF237 — Inter-procedural quadratic fold via `let`-bound step helper (`++`, `//`, `+`, or `recursiveUpdate`) {#perf237}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF237` (`interprocedural-quadratic-fold`) |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

Extracting a fold's step function into a named `let` helper (`merge = acc: x: acc // x;`) hides quadratic accumulation from single-expression linters, but the evaluator still executes the exact same `O(n^2)` loop. On step `k`, `acc ++ [ x ]`, `acc // x`, `acc + str`, or `lib.recursiveUpdate acc x` allocates a brand-new `O(k)` list, `Bindings` array, or string buffer and copies every prior element/binding into it—copying `1 + 2 + ... + n = O(n^2)` data in total.

- **C++ Nix**: Triggers `O(n^2)` copying CPU and Boehm GC thrashing (surfacing as [RT001](#rt001) or [RT002](#rt002)).
- **`iets` (`iets-amplified`)**: Because `iets` never garbage-collects dead intermediate arrays or attrsets during evaluation, all `O(n^2)` intermediate copies remain permanently live in the bump-allocated worker arena, turning a quadratic time bug into an `O(n^2)` peak-RSS blowup ([RT031](#rt031)).
- **Real-world `nixpkgs` audit**: All 4 hits (100% precision, including `xserver.nix` and `neovim/plugin-submodule.nix`) were genuine inter-procedural quadratic `++` folds.

## Before (slow)

```nix
let
  merge = acc: x: acc // x;
  append = acc: x: acc ++ [ (f x) ];
in
{
  merged = builtins.foldl' merge { } attrsets;
  items = builtins.foldl' append [ ] xs;
}
```

## After (fast)

```nix
{
  merged = lib.mergeAttrsList attrsets;
  items = builtins.map f xs;
}
```

## When to ignore / Edge cases

- **Fixed tiny inputs (`n <= 3`)**: Folding `//` or `++` over a constant 2–3 element list does `O(1)` work; if the list is guaranteed to stay tiny, suppress with `# nixperf: ignore[PERF237]`.
- **Stateful folds**: If the helper reads previous keys of `acc` to compute the next update (so `lib.mergeAttrsList` cannot drop in directly), restructure as a divide-and-conquer binary merge (`O(n log n)`) or accumulate in a list and merge once at the end.

## See also

[PERF001](#perf001), [PERF002](#perf002), [PERF003](#perf003), [PERF004](#perf004), [PERF240](#perf240), [RT001](#rt001), [RT002](#rt002), [RT031](#rt031)
