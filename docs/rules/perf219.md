# PERF219 — Recursive attrset helpers on empty literals (`updateManyAttrsByPath [ ]`, `filterAttrsRecursive`/`mapAttrsRecursive` on `{ }`) {#perf219}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF219` (`empty-recursive-attrset-ops`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.updateManyAttrsByPath`, `lib.filterAttrsRecursive`, `lib.mapAttrsRecursive`, and `lib.mapAttrsRecursiveCond` are pure-Nix recursive combinators that allocate helper closures (`recurse`, `foldl'`, `mapAttrs`, `filterAttrs`) and `Env` frames before discovering that the update list or target attrset is empty. In C++ Nix, this creates bursts of short-lived thunks and `Env` objects for Boehm GC; in `iets`, those transient recursive closures stay allocated in the bump arena for the rest of evaluation.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **73%–79% extra GC allocations**, **99.9%–100% more thunks**, and **75%–83% more function calls**.

## Before (slow)

```nix
{
  unchanged = lib.updateManyAttrsByPath [ ] baseSet;
  filtered = lib.filterAttrsRecursive (_: v: v != null) { };
  mapped = lib.mapAttrsRecursive (_: v: toString v) { };
  condMapped = lib.mapAttrsRecursiveCond (as: !(as ? _type)) (_: v: v) { };
}
```

## After (fast)

```nix
{
  unchanged = baseSet;
  filtered = { };
  mapped = { };
  condMapped = { };
}
```

## When to ignore / Edge cases

- **No semantic difference**: On literal `[ ]` / `{ }`, none of these functions invoke their user callback or force `baseSet` (for `updateManyAttrsByPath [ ] baseSet`), so returning `baseSet` or `{ }` is exact.
- **Unit tests**: In `nixpkgs`, the sole hit (`lib/tests/misc.nix`) unit-tests `updateManyAttrsByPath` with an empty update list. Suppress in test suites with `# nixperf: ignore[PERF219]`.

## See also

[PERF076](#perf076), [PERF085](#perf085), [PERF213](#perf213), [RT016](#rt016)
