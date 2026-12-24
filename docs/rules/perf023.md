# PERF023: Pure-Nix `lib.flatten` used where native `builtins.concatMap` or `builtins.concatLists` suffices {#perf023}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF023` |
| **Slug** | `lib-flatten-over-concat` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF023]` |

## Overview

`lib.flatten` recursively walks every element in pure Nix checking `isList`, whereas `builtins.concatMap` and `builtins.concatLists` are native C++ primops.

## Why this is slow

`lib.flatten` is implemented in pure Nix and recurses through every element, allocating thunks and testing `builtins.isList` at every leaf. When you only need to flatten one level (such as `lib.flatten (map (x: [ ... ]) xs)`), `builtins.concatMap` or `builtins.concatLists` runs natively in C++.

**Evaluation impact:** 10x–50x slower evaluation and far more thunks than `builtins.concatMap`/`builtins.concatLists`; contributes to [RT009](#rt009).

## Bad

```nix
lib.flatten (builtins.map (x: [ x (x + 1) ]) xs)
```

## Good

```nix
builtins.concatMap (x: [ x (x + 1) ]) xs
```

## How to fix

Replace `lib.flatten (map (x: [ ... ]) xs)` with `builtins.concatMap`, or single-level `lib.flatten listOfLists` with `builtins.concatLists`. Safe deterministic rewrite via `nixperf lint -fix` for provably single-level cases.

## Caveats

Only replace `lib.flatten` when the input is known to be at most 1 level nested (i.e. elements are not themselves arbitrary deeply-nested lists).

## Related

[PERF008](#perf008), [RT009](#rt009)
