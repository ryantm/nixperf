# PERF233 — `foldl'`/`foldlAttrs` container accumulator builds an O(n) unforced thunk tower (WHNF leak) {#perf233}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF233` (`foldl-strict-whnf-thunk-leak`) |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (opt-in via `nixperf lint -fix -fix-unsafe`) |
| **Evaluator impact** | `iets-amplified` |

## Why it hurts

`builtins.foldl'` and `lib.foldlAttrs` only force their accumulator to **Weak Head Normal Form (WHNF)** on each iteration. When the accumulator is an attrset `{ sum = ...; count = ...; }` or list `[ ... ]`, WHNF forces only the outer container shell—**never** its fields or elements. Updating a field from the previous accumulator (`sum = acc.sum + x`) therefore builds an `O(n)`-deep chain of unforced thunks (`((0 + x_1) + x_2) + ... + x_n`).

- **C++ Nix**: Each thunk retains a pointer to the previous iteration's `Env` and `AttrSet`, keeping all `N` intermediate environments pinned in Boehm GC until the field is finally demanded. At `n = 8,000` (Nix 2.35), forcing fields with `builtins.seq` cuts CPU time by **39%–47%** (`29.0 ms -> 15.5 ms`); at `n = 20,000–40,000`, the unforced fold **crashes with stack overflow**, while `builtins.seq` runs in `O(1)` stack depth.
- **`iets` (`iets-amplified`)**: At `n = 40,000` (`iets 0.4.1`), 256 MiB fiber stacks prevent a crash, and `seq` wrappers add `+47%` bump-arena bytes (`5.45 -> 8.01 MB`), yet forcing fields still cuts wall time by **-28.6%** (`17.1 -> 12.2 ms`) and peak RSS by **-27.5%** (`39.3 -> 28.5 MB`) by avoiding ~11 MB of deep fiber-stack page faults.

## Before (slow)

```nix
builtins.foldl'
  (acc: x: {
    sum = acc.sum + x;
    count = acc.count + 1;
  })
  { sum = 0; count = 0; }
  xs
```

## After (fast)

```nix
builtins.foldl'
  (acc: x:
    builtins.seq acc.sum (
      builtins.seq acc.count {
        sum = acc.sum + x;
        count = acc.count + 1;
      }
    )
  )
  { sum = 0; count = 0; }
  xs
```

## When to ignore / Edge cases

- **Strictness change (why auto-fix is opt-in `-fix-unsafe`)**: Adding `builtins.seq` makes the accumulator fields strict on every iteration. If a caller intentionally ignores one field whose computation might `throw` (or is expensive and rarely read), forcing it changes semantics. Only force fields that are unconditionally needed in the final result.
- **Small inputs (`n < 100`)**: For small lists, the thunk chain is shallow and won't overflow the stack; suppress with `# nixperf: ignore[PERF233]` if laziness on individual fields is intentional.

## See also

[PERF013](#perf013), [PERF026](#perf026), [RT009](#rt009), [RT019](#rt019), [RT031](#rt031)
