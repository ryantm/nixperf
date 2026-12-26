# PERF066 — `lib.overrideExisting a b` runs pure-Nix `mapAttrs` lookup instead of `a // builtins.intersectAttrs a b` {#perf066}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF066` (`lib-override-existing`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix` when `a` is a simple variable/path) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF066]` |

## Why it hurts

`lib.overrideExisting a b` replaces only those keys in `a` that also appear in `b`. In `nixpkgs/lib/attrsets.nix`, it is implemented in pure Nix as:

```nix
builtins.mapAttrs (name: value: b.${name} or value) a
```

- **C++ Nix:** `builtins.mapAttrs` allocates a curried lookup thunk (`b.${name} or value`) and closure `Env` for every attribute of `a`; forcing each attribute executes a dynamic binary search on `b`. In contrast, `a // builtins.intersectAttrs a b` runs a single C++ two-pointer sorted-array intersection (`prim_intersectAttrs`) followed by a C++ `//` merge (`ExprOpUpdate`), with zero Nix lambda dispatches or per-key lookup thunks.
- **`iets`:** Eliminates the `N` per-key closure `Env` frames and dynamic select thunks from bump-allocated worker arenas, doing the entire intersection and override in native Rust/C++ array loops.

Measured across `n = 5..500`: **up to 54.5% fewer GC allocations** and **66.2% fewer thunks** on small sets, with zero regressions at larger sizes. Occurs in `nixpkgs` (e.g., `fetchtangled/default.nix`).

## Before (slow)

```nix
lib.overrideExisting defaults overrides
```

## After (fast)

```nix
defaults // builtins.intersectAttrs defaults overrides
```

## When to ignore / Edge cases

- **Complex `a` expressions:** Do not duplicate a non-trivial expression for `a` (`(expensiveCall x) // builtins.intersectAttrs (expensiveCall x) b`); bind it once in `let a' = expensiveCall x; in a' // builtins.intersectAttrs a' b`. For this reason, `nixperf lint -fix` only auto-rewrites when `a` is a simple identifier or static attribute path.
- **Strictness of `b`:** `builtins.intersectAttrs a b` forces the *spine* (attribute names, not values) of `b` immediately when the merged attrset is demanded, whereas `lib.overrideExisting a b` only forces `b` when a specific attribute of the result is forced. If `b` is a circular or throwing expression whose keys are never forced unless a specific key is accessed, keep `lib.overrideExisting`.
- **Library unit tests:** Tests explicitly exercising `lib.overrideExisting` (e.g., `lib/tests/misc.nix`) should suppress with `# nixperf: ignore[PERF066]`.

## See also

[PERF032](#perf032), [PERF061](#perf061), [RT008](#rt008), [RT028](#rt028)
