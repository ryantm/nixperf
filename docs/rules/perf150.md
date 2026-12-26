# PERF150: Nested duplicate call to idempotent `lib` function (`flatten`, `toLower`, `toUpper`, `trim`, `cleanSource`) {#perf150}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF150` |
| **Slug** | `redundant-double-idempotent-call` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF150]` |

## Why it hurts

The Nixpkgs helpers `lib.flatten`, `lib.toLower`, `lib.toUpper`, `lib.trim`, and `lib.cleanSource` are all idempotent (`f (f x) == f x`), yet none of them are free:
- `lib.flatten` recursively walks every element of the list and rebuilds it;
- `lib.toLower` / `lib.toUpper` run 26-entry `builtins.replaceStrings` scans;
- `lib.trim` executes regex matching via `builtins.match`;
- `lib.cleanSource` wraps a path in a pure-Nix `cleanSourceWith` filter callback that runs on every directory entry during store copying.

Nesting a duplicate outer call repeats that entire pure-Nix traversal and allocates a redundant copy of the output. In **C++ Nix**, removing the redundant outer layer cuts **8%–46% of GC allocations** and **33%–99.8% of thunks**. In **`iets`**, skipping the redundant pass avoids allocating a second copy of the list, string, or filtered-source thunk graph in bump-allocated worker arenas.

## Before (slow)

```nix
flat = lib.flatten (lib.flatten xs);
clean = lib.trim (lib.trim rawInput);
src = lib.cleanSource (lib.cleanSource ./.);
```

## After (fast)

```nix
flat = lib.flatten xs;
clean = lib.trim rawInput;
src = lib.cleanSource ./.;
```

## When to ignore / Edge cases

- **Arbitrary nesting depth**: `nixperf` peels any nesting depth (`f (f (f x))`) down to a single `f x` in one rewrite.
- **Locally shadowed functions**: `nixperf` matches qualified `lib.*` calls (and unqualified names only inside `with` scopes); if a local `with` binding shadows one of these names with a non-idempotent custom function, suppress with `# nixperf: ignore[PERF150]`.
- **Single-level lists**: If `xs` is already guaranteed to be a list of lists (depth 2), prefer `builtins.concatLists xs` over even a single `lib.flatten xs` (see [PERF023](#perf023)).

## See also

[PERF023](#perf023), [PERF076](#perf076), [PERF148](#perf148)
