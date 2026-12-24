# PERF026: Pure-Nix lazy `foldl` allocates an O(n) thunk chain {#perf026}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF026` |
| **Slug** | `lazy-foldl` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF026]` |

## Overview

`lib.foldl` (and legacy `lib.fold`, an alias for `lib.foldr`) is implemented in pure Nix using recursive indexing and builds an O(n) chain of nested thunks before forcing.

## Why this is slow

Unlike native C++ `builtins.foldl'`, `lib.foldl` is written in Nix and never forces the accumulator between steps. Evaluating `lib.foldl op nul xs` constructs `n` nested application thunks on the heap and walks them recursively when forced.

**Evaluation impact:** High thunk memory, stack-overflow risk on large lists, and pure-Nix dispatch overhead; contributes to [RT009](#rt009).

## Bad

```nix
lib.foldl (acc: x: acc + x) 0 xs
```

## Good

```nix
builtins.foldl' (acc: x: acc + x) 0 xs
```

## How to fix

Use strict native `builtins.foldl'` unless you specifically rely on lazy accumulator short-circuiting.

## Caveats

Some functions (such as `lib.attrsets.updateManyAttrsByPath`) intentionally use lazy `foldl` so intermediate update results are skipped when a later update ignores `old`. Suppress intentional cases with `# nixperf: ignore[PERF026]`.

## Related

[PERF013](#perf013), [RT009](#rt009)
