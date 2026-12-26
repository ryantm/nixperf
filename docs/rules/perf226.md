# PERF226 — Empty-list `zipLists`/`zipListsWith`/`imap0`/`imap1`/`concatImapStrings`/`mutuallyExclusive` invokes pure-Nix closures needlessly {#perf226}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF226` (`empty-indexed-and-zip-combinators`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.zipLists`, `lib.zipListsWith`, `lib.imap0`, `lib.imap1`, `lib.concatImapStrings`, `lib.concatImapStringsSep`, and `lib.mutuallyExclusive` are pure-Nix combinators built over `builtins.genList`, `builtins.length`, `lib.min`, and `builtins.concatStringsSep`. Invoking them when an input list is literally `[ ]` still allocates their pure-Nix closure `Env` frames, thunks, and helper arguments just to produce a known constant (`[ ]`, `""`, or `true`)—driving avoidable Boehm GC allocations in C++ Nix and uncollected bump-arena bytes in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **39%–71% extra GC allocations**, **99.6%–99.9% more thunks**, and **67%–80% more function calls**.

## Before (slow)

```nix
{
  zipped = lib.zipLists [ ] ys;
  indexed = lib.imap0 (i: x: "${toString i}:${x}") [ ];
  joined = lib.concatImapStringsSep "," (i: x: toString i) [ ];
  disjoint = lib.mutuallyExclusive [ ] ys;
}
```

## After (fast)

```nix
{
  zipped = [ ];
  indexed = [ ];
  joined = "";
  disjoint = true;
}
```

## When to ignore / Edge cases

- **Strictness note on `ys`**: In `lib.zipLists [ ] ys`, `lib.zipListsWith` computes `lib.min (length [ ]) (length ys)`, which forces the spine of `ys` to check its length. Rewriting to `[ ]` makes it lazily ignore `ys` (faster and avoids forcing `ys`, unless `ys` was expected to fail type-checking).
- **Unit tests**: Suppress with `# nixperf: ignore[PERF226]` in test suites testing empty-list behavior of these `lib` combinators.

## See also

[PERF200](#perf200), [PERF213](#perf213), [PERF218](#perf218), [PERF232](#perf232)
