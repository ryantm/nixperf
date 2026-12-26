# PERF192 — Trivial `lib.fileset.unions` on 0 or 2 elements {#perf192}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF192` |
| **Slug** | `fileset-unions-trivial` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF192]` |

## Why it hurts

`lib.fileset.unions` validates that its argument is a list, wraps each element with error-context metadata, and folds them with internal tree-merging machinery. Calling `lib.fileset.unions [ ]` or `lib.fileset.unions [ a b ]` pays that list allocation, validation, and fold scaffolding overhead when `lib.fileset.empty` and binary `lib.fileset.union a b` already construct the exact same fileset directly.

- **C++ Nix**: Switching to `lib.fileset.empty` or `lib.fileset.union a b` eliminates the list allocation and `unions` fold wrapper, cutting **23%–35% of GC allocations**, **12%–17% of thunks**, and **26%–30% of `Env` frames and Nix calls**.
- **`iets`**: Avoids allocating dead list and fold-wrapper thunks in bump-allocated worker arenas during source-tree filtering.

## Before (slow)

```nix
src = lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.unions [
    ./src
    ./Cargo.toml
  ];
};
```

## After (fast)

```nix
src = lib.fileset.toSource {
  root = ./.;
  fileset = lib.fileset.union ./src ./Cargo.toml;
};
```

## When to ignore / Edge cases

- **3 or more filesets**: `lib.fileset.unions [ a b c ... ]` is the right API for 3+ entries (it avoids nested binary `union` chains and produces clean error messages) and is not flagged.
- **1-element list**: Note that `lib.fileset.unions [ ./src ]` coerces a path into a fileset object (so stripping `unions` to bare `./src` can fail if the caller expects a fileset rather than a path, unless passed to `toSource` or `fromSource`); `PERF192` intentionally only rewrites 0- and 2-element calls.
- **Expanding lists**: If you frequently add/remove paths in a 2-element `unions [ ... ]` list in a cold package expression, the one-shot cost is tiny; suppress with `# nixperf: ignore[PERF192]`.

## See also

[PERF016](#perf016), [PERF168](#perf168), [PERF200](#perf200), [RT024](#rt024)
