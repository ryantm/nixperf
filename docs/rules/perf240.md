# PERF240 — Cross-file inter-procedural quadratic fold via imported step helper (`++`, `//`, `recursiveUpdate`) {#perf240}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF240` (`cross-file-interprocedural-quadratic-fold`) |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

When a quadratic fold step helper (`acc: x: acc // x`, `acc: x: acc ++ [ ... ]`, or `lib.recursiveUpdate`) lives in a shared utility file (`util.nix`) and is passed to `builtins.foldl'`, `lib.foldl`, or `lib.foldr` in another file, single-file linters cannot see inside the imported function. `PERF240` summarizes exported 2-argument helpers across all scanned `.nix` files and resolves `import ./path` bindings at fold call sites to catch hidden `O(n^2)` accumulation across module boundaries.

- **C++ Nix**: Each iteration reallocates and copies the growing accumulator (`O(n^2)` CPU and Boehm GC allocations, triggering [RT001](#rt001) / [RT002](#rt002)).
- **`iets` (`iets-amplified`)**: Without mid-evaluation GC, every intermediate copied list or attrset from the `O(n^2)` fold remains resident in the worker bump arena until exit, causing quadratic peak RSS growth ([RT031](#rt031)).

## Before (slow)

```nix
# util.nix
{
  mergeStep = acc: x: acc // x;
}
```

```nix
# default.nix
let
  util = import ./util.nix;
in
builtins.foldl' util.mergeStep { } attrsets
```

## After (fast)

```nix
# default.nix — O(n log n) binary merge instead of O(n^2) fold
lib.mergeAttrsList attrsets
```

## When to ignore / Edge cases

- **Constant tiny lists (`n <= 3`)**: If the caller only ever passes a fixed 2–3 element list, copying is `O(1)` in practice; suppress with `# nixperf: ignore[PERF240]`.
- **Custom conflict resolution**: If the imported helper performs custom conflict merging beyond plain `//` (for example, merging nested lists or checking keys), replace the fold with a binary divide-and-conquer merge (`O(n log n)`) or `lib.mkMerge` / `builtins.zipAttrsWith` rather than raw `lib.mergeAttrsList`.

## See also

[PERF001](#perf001), [PERF002](#perf002), [PERF004](#perf004), [PERF237](#perf237), [RT001](#rt001), [RT002](#rt002), [RT031](#rt031)
