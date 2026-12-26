# PERF007: `head (filter pred xs)` evaluates entire list instead of short-circuiting {#perf007}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF007` |
| **Slug** | `head-of-filter` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF007]` |

## Why it hurts

Because Nix lists are strict in their spine (contiguous `Value*` arrays), `builtins.filter` cannot produce elements lazily on demand. Calling `builtins.head (builtins.filter pred xs)` evaluates `pred` across all `n` elements and allocates a fresh array holding every match solely to read index `0`:

- **C++ Nix**: Wastes `O(n)` predicate invocations and allocates the entire match list on the Boehm GC heap, even when the first element matches.
- **`iets`**: Every discarded match array and excess predicate thunk stays permanently in the bump-allocated arena ([RT031](#rt031)).

Observed across 9 sites in `nixpkgs` (100% sampled precision).

## Before (slow)

```nix
# Evaluates expensiveCheck on every item and allocates all matches
builtins.head (builtins.filter (x: expensiveCheck x) items)
```

## After (fast)

```nix
# Skips evaluating expensiveCheck once the first match is found
lib.findFirst (x: expensiveCheck x) (throw "not found") items

# For zero-overhead early exit on huge lists without scanning the tail:
let
  len = builtins.length items;
  go =
    i:
    if i == len then
      throw "not found"
    else
      let
        x = builtins.elemAt items i;
      in
      if expensiveCheck x then x else go (i + 1);
in
go 0
```

## When to ignore / Edge cases

- **Cheap predicates vs `lib.findFirst`**: In Nixpkgs, `lib.lists.findFirst` is implemented with `builtins.foldl'`, which skips calling `pred` after finding a match but still steps through the remaining list in pure Nix checking `acc.found`. For trivial `O(1)` predicates (e.g., `x: x.name == target`) on lists with few matches, native C++ `builtins.filter` can allocate *less* than `lib.findFirst`. Benchmark with `nixperf compare` before rewriting cheap-predicate hot paths, or use the indexed helper above.
- **Empty-match error message**: `builtins.head [ ]` throws `"cannot take head of an empty list"`; supply an explicit default or `throw` to `lib.findFirst`. Suppress intentional cases with `# nixperf: ignore[PERF007]`.

## See also

[RT031](#rt031), [PERF006](#perf006), [PERF028](#perf028)
