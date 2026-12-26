# PERF184 — `lib.filterAttrs ... s == { }` allocates an attrset just to test emptiness {#perf184}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF184` |
| **Slug** | `filter-attrs-empty-check` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF184]` |

## Why it hurts

Testing whether any entry matches a predicate via `lib.filterAttrs (k: _: pred) s == { }` (or `!= { }`, or value-only `lib.filterAttrs (_: v: pred) s == { }`) forces `lib.filterAttrs` to visit *every* entry in `s` without short-circuiting, construct `{ name; value; }` pairs for all matching entries, and rebuild a complete filtered attrset via `builtins.listToAttrs` — only to compare it against `{ }` and throw it away.

- **C++ Nix**: Replacing it with `!(builtins.any (k: pred) (builtins.attrNames s))` (or `builtins.attrValues s` for value-only predicates, omitting `!` for `!= { }`) short-circuits on the very first matching entry and allocates zero attrsets, cutting **61%–97% of GC allocations** (even in the worst case with zero matches), **99.7%–99.9% of thunks**, and **67%–100% of `Env` frames and Nix calls**.
- **`iets` (amplified)**: Eliminates both the throwaway `{ name; value; }` pairs and the discarded filtered attrset that would otherwise stay permanently resident in `iets`'s bump-allocated worker arenas ([RT031](#rt031)).

## Before (slow)

```nix
{
  noTarget = lib.filterAttrs (k: _: k == "target") attrs == { };
  hasEnabled = lib.filterAttrs (_: v: v.enable) services != { };
}
```

## After (fast)

```nix
{
  noTarget = !(builtins.any (k: k == "target") (builtins.attrNames attrs));
  hasEnabled = builtins.any (v: v.enable) (builtins.attrValues services);
}
```

## When to ignore / Edge cases

- **Direct key existence**: For `k == "target"`, `!(attrs ? target)` is even faster ($O(\log n)$ binary search instead of $O(n)$ scan)!
- **Strictness on throwing values/predicates**: Because `builtins.any` short-circuits on the first `true` match, subsequent entries that would have thrown an error inside `lib.filterAttrs` are no longer evaluated. That is almost always desirable, but suppress with `# nixperf: ignore[PERF184]` if you deliberately rely on forcing the predicate over every key.
- **Both key and value used**: When the predicate uses both `k` and `v`, `PERF184` does not auto-rewrite; you can still write `builtins.any (k: pred k s.${k}) (builtins.attrNames s)` manually.

## See also

[PERF006](#perf006), [PERF011](#perf011), [PERF033](#perf033), [PERF181](#perf181), [RT031](#rt031)
