# PERF137: Nested `builtins.removeAttrs (builtins.removeAttrs s a) b` copies the attrset multiple times {#perf137}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF137` |
| **Slug** | `nested-remove-attrs` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF137]` |

## Why it hurts

Attribute sets in Nix are immutable, sorted flat arrays of `(Symbol, Value*)` bindings. Every call to `builtins.removeAttrs s keys` allocates a brand-new binding array sized for the remaining attributes and copies all surviving entries out of `s`. Nesting `builtins.removeAttrs` K times copies the entire surviving attrset K times, allocating K - 1 full intermediate attrset arrays that are immediately discarded.

Merging the excluded key lists into a single `builtins.removeAttrs s [ ... ]` (or `builtins.removeAttrs s (a ++ b)` for dynamic lists) performs just one attrset copy. In **C++ Nix**, this cuts **33%–67% of GC allocations** and **up to 40% of thunks**. In **`iets`**, the savings are amplified because bump-allocated worker arenas do not reclaim the K - 1 discarded intermediate attrsets during evaluation, inflating peak RSS proportionally to `|s| * (K - 1)`.

## Before (slow)

```nix
builtins.removeAttrs (builtins.removeAttrs args [ "lib" ]) [ "stdenv" "pkgs" ]
```

## After (fast)

```nix
builtins.removeAttrs args [ "lib" "stdenv" "pkgs" ]
```

## When to ignore / Edge cases

- **Dynamic key lists**: When `a` or `b` are variables rather than list literals, `nixperf` rewrites to `builtins.removeAttrs s (a ++ b)`. This is faster whenever `|s|` is larger than `|a| + |b|` (the common case — e.g., removing a handful of keys from a large package/module set). If `s` is tiny (1–2 keys) and `a` and `b` are huge lists, `a ++ b` could copy more pointers than the attrset itself.
- **Duplicate keys**: `builtins.removeAttrs` ignores keys that are absent or listed multiple times, so merging lists preserves exact semantics even if `a` and `b` overlap.
- Suppress specific cases with `# nixperf: ignore[PERF137]`.

## See also

[PERF031](#perf031), [PERF053](#perf053)
