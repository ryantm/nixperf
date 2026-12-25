# PERF233: `foldl'`/`foldlAttrs` container accumulator builds an O(n) unforced thunk tower (WHNF leak) {#perf233}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF233` |
| **Slug** | `foldl-strict-whnf-thunk-leak` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-Fixable** | Opt-in (`nixperf lint -fix -fix-unsafe`) |
| **Suppress** | `# nixperf: ignore[PERF233]` |

## Overview

`builtins.foldl'` and `lib.foldlAttrs` only force their accumulator to **Weak Head Normal Form (WHNF)** on each iteration — for an attrset `{ ... }` or list `[ ... ]`, that forces only the outer container shell, **not** its fields or elements. Updating container fields recursively from `acc` builds an $O(n)$-deep tower of unforced thunks.

## Why this is slow

Every iteration allocates a fresh thunk referencing the previous iteration's `Env` and `AttrSet`, keeping all $N$ intermediate environments alive in Boehm GC until the result field is finally demanded.

**Measured impact:**
- At **n = 8,000**: forcing fields with `builtins.seq` cuts CPU time by **39%–47%** (29.0 ms → 15.5 ms).
- At **n = 20,000**: the unforced fold **crashes with stack overflow**, while forcing with `builtins.seq` evaluates cleanly in $O(1)$ stack depth.

## Bad

```nix
builtins.foldl'
  (acc: x: { sum = acc.sum + x; count = acc.count + 1; })
  { sum = 0; count = 0; }
  xs
```

## Good

```nix
builtins.foldl'
  (acc: x: builtins.seq acc.sum (builtins.seq acc.count {
    sum = acc.sum + x;
    count = acc.count + 1;
  }))
  { sum = 0; count = 0; }
  xs
```

## How to fix

Force updated accumulator fields on each iteration using `builtins.seq` (or destructure `{ sum, count }:` and force `builtins.seq sum (builtins.seq count ...)`). For guaranteed-present attrset fields, `nixperf lint -fix -fix-unsafe` can insert the `builtins.seq` wrappers automatically.

## Caveats

Because forcing a field makes it strict even if the caller never reads that field (or if an element throws when evaluated), the automated rewrite is marked `Safe: false` and only applied when `-fix-unsafe` is explicitly passed.

## Related

[PERF013](#perf013), [PERF026](#perf026), [RT009](#rt009), [RT019](#rt019)
