# PERF061: `lib.mergeAttrsList` on a 1–3 element literal list adds pure-Nix divide-and-conquer overhead over `//` {#perf061}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF061` |
| **Slug** | `merge-attrs-list-small-literal` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-Fixable** | Yes (`nixperf lint -fix`) |
| **Suppress** | `# nixperf: ignore[PERF061]` |

## Overview

`lib.mergeAttrsList` is designed to avoid O(n^2) quadratic copying when merging **many** attribute sets (`n >> 1`). Calling it on a static 1–3 element literal list (`[ a b ]` or `[ a b c ]`) pays pure-Nix divide-and-conquer recursion overhead where direct native `//` executes in a single C++ operator.

## Why this is slow

`lib.mergeAttrsList` inspects list length, slices indices, and constructs recursive binary-merge thunks in pure Nix. For 1–3 sets, `a // b` (or `a // b // c`) performs the exact same right-biased merge directly in C++ with zero intermediate thunks.

**Evaluation impact:** Measured across n=5..500 calls: **48%–89% less GC allocation** and **98%–99.9% fewer thunks**.

## Bad

```nix
lib.mergeAttrsList [ baseConfig extraConfig ]
```

## Good

```nix
baseConfig // extraConfig
```

## How to fix

Replace `lib.mergeAttrsList [ a ]` with `a`, `lib.mergeAttrsList [ a b ]` with `a // b`, and `lib.mergeAttrsList [ a b c ]` with `a // b // c`. Safe deterministic rewrite via `nixperf lint -fix`.

## Related

[PERF002](#perf002)
