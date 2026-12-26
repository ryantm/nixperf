# PERF118 — `lib.foldAttrs` uses lazy pure-Nix `lib.foldr` per key instead of `builtins.zipAttrsWith` {#perf118}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF118` (`lib-fold-attrs-lazy-foldr`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix` for `++`, `+`, `*`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF118]` |

## Why it hurts

In Nixpkgs `lib/attrsets.nix`, `lib.foldAttrs op nul listOfAttrsets` first groups values per key using `builtins.zipAttrsWith`, and then reduces each key's value list using **pure-Nix lazy `lib.foldr`**. For every key present across `k` attrsets, `lib.foldr` recurses `k` levels deep in Nix, building an O(k) nested thunk chain (risking stack overflow on large inputs) and—when `op` is `++`—re-copying lists quadratically instead of flattening in one C++ pass.

Replacing `lib.foldAttrs` with `builtins.zipAttrsWith (_: builtins.concatLists)` (for `++`) or `builtins.zipAttrsWith (_: builtins.foldl' op nul)` (for strict reductions like `builtins.add`/`builtins.mul`) eliminates 77%–99% of GC allocations, 97%–99.9% of thunks, and ~99.9% of `Env` frames in C++ Nix, while avoiding massive per-key thunk chains in `iets`'s bump arenas.

## Before (slow)

```nix
lib.foldAttrs (item: acc: item ++ acc) [ ] listOfAttrsets
```

## After (fast)

```nix
builtins.zipAttrsWith (_: builtins.concatLists) listOfAttrsets
```

## When to ignore / Edge cases

- **Right-associative or short-circuiting `op`**: `lib.foldAttrs` uses right-to-left lazy `foldr`, whereas `builtins.foldl'` is left-to-right and strict in the accumulator. For non-associative operators (like `//` where left-most vs right-most precedence matters, or lazy short-circuiting operators that skip later attrsets), verify associativity before switching to `foldl'`. For `++`, `builtins.concatLists` preserves exact left-to-right order identically to `foldr (a: b: a ++ b) []`.
- **Auto-fix scope**: `nixperf lint -fix` emits automatic rewrites for `++` (to `builtins.concatLists`) and numeric `+`/`*` (to `builtins.foldl' builtins.add`/`builtins.mul`); other operators are advisory.
- Suppress intentional lazy right-folds with `# nixperf: ignore[PERF118]`.

## See also

[PERF001](#perf001), [PERF013](#perf013), [PERF026](#perf026), [PERF115](#perf115), [RT009](#rt009), [RT019](#rt019)
