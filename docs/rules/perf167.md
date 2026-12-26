# PERF167 — `lib.genAttrs` on a small static string list {#perf167}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF167` |
| **Slug** | `gen-attrs-small-static-list` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF167]` |

## Why it hurts

`lib.genAttrs names f` is implemented as `builtins.listToAttrs (builtins.map (n: { name = n; value = f n; }) names)`. When `names` is an empty or small static list of distinct string literals (`<= 8` keys), calling `lib.genAttrs` allocates the key list, maps it into a temporary list of `{ name; value; }` attrsets, dispatches pure-Nix closures, and sorts/inserts them via `builtins.listToAttrs` — all to construct an attrset whose keys are already statically known at parse time.

- **C++ Nix**: A direct attrset literal `{ k1 = f "k1"; k2 = f "k2"; }` is lowered directly to a single sorted `AttrSet` allocation with lazily evaluated value thunks and zero intermediate lists or `{ name; value; }` wrappers, cutting **67%–93% of GC allocations**, **36%–100% of thunks**, and **60%–91% of `Env` frames and Nix calls**.
- **`iets`**: Eliminates the dead key list and `{ name; value; }` pair allocations that would otherwise persist in bump-allocated worker arenas, and exposes static attribute structure directly to the IR compiler.

## Before (slow)

```nix
lib.genAttrs [ "x86_64-linux" "aarch64-linux" ] mkPkgs
```

## After (fast)

```nix
{
  x86_64-linux = mkPkgs "x86_64-linux";
  aarch64-linux = mkPkgs "aarch64-linux";
}
```

## When to ignore / Edge cases

- **Expensive non-constant values**: `nixperf` only auto-inlines `lib.genAttrs [ ... ] (_: val)` when `val` is a cheap constant (or there is only 1 key) and `lib.genAttrs [ ... ] fn` when `fn` is a direct identifier/attrpath, so complex expressions are never duplicated.
- **Non-trivial inline lambdas**: If the body is a large multi-line expression shared across 5–8 keys, keeping `let f = k: ...; in { ... }` or suppressing with `# nixperf: ignore[PERF167]` avoids code duplication while staying fast.
- **Cold top-level definitions**: Evaluated once per flake (e.g., `forAllSystems`), the absolute savings are small unless called inside a loop or per-package builder.

## See also

[PERF035](#perf035), [PERF133](#perf133), [PERF139](#perf139), [PERF200](#perf200), [RT016](#rt016)
