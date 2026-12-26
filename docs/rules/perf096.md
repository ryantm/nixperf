# PERF096 — Chained `//` updates of adjacent plain attrset literals allocate intermediate attrsets {#perf096}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF096` (`chained-literal-attrset-update`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` |
| **Suppress** | `# nixperf: ignore[PERF096]` |

## Why it hurts

Because `//` is left-associative, `base // { a = 1; } // { b = 2; }` evaluates `(base // { a = 1; })`, allocating a full intermediate `Bindings` array and copying every binding from `base` plus `a`, and then immediately evaluates `... // { b = 2; }`, allocating a second full `Bindings` array and copying everything again. Even without `base`, `{ a = 1; } // { b = 2; } // { c = 3; }` allocates and merges every intermediate literal attrset at runtime instead of constructing one sorted attrset directly.

In C++ Nix, merging adjacent disjoint literals into one `{ a = 1; b = 2; }` eliminates 15%–38% of GC allocations and `nrOpUpdateValuesCopied`. In `iets`, the savings are amplified because bump-allocated worker arenas never reclaim dead intermediate attrsets during evaluation, so every eliminated `//` step permanently reduces peak RSS.

## Before (slow)

```nix
base // { enable = true; } // { port = 8080; } // { host = "127.0.0.1"; }
```

## After (fast)

```nix
base // {
  enable = true;
  port = 8080;
  host = "127.0.0.1";
}
```

## When to ignore / Edge cases

- **Duplicate keys**: If two adjacent literals define the same key (`{ a = 1; } // { a = 2; }`), merging them directly into `{ a = 1; a = 2; }` is a Nix syntax error; `PERF096` only merges plain non-recursive literals with provably disjoint single-segment static keys.
- **Comments between operands**: Check the diff after `nixperf lint -fix` if inline comments separate the chained attrset literals.
- **Conditional `optionalAttrs`**: Chained `lib.optionalAttrs` updates are handled separately by [PERF149](#perf149).
- Suppress with `# nixperf: ignore[PERF096]`.

## See also

[PERF002](#perf002), [PERF061](#perf061), [PERF084](#perf084), [PERF149](#perf149), [RT001](#rt001), [RT031](#rt031)
