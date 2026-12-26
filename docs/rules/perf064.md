# PERF064 — `lib.remove val xs` wraps `builtins.filter` in pure Nix {#perf064}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF064` (`lib-remove-over-filter`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF064]` |

## Why it hurts

`lib.remove` in `nixpkgs/lib/lists.nix` is a tiny curried pure-Nix wrapper (`e: builtins.filter (x: x != e)`). Calling `lib.remove val xs` resolves `lib.remove`, allocates a curried closure capturing `val`, and then dispatches into `builtins.filter`, adding avoidable wrapper and environment overhead on every invocation.

- **C++ Nix:** Pays an attribute lookup on `lib`, two curried function applications, and an extra outer `Env` frame wrapping the inner predicate closure before `builtins.filter` runs. Writing `builtins.filter (x: x != val) xs` directly compiles straight to the C++ primop with a single closure.
- **`iets`:** Eliminates the intermediate curried `lib.remove` closure frame and `lib` selection thunk from bump-allocated worker arenas, especially noticeable when `lib.remove` is called inside hot loops or module transforms.

Measured across `n = 5..2000`: **55%–94% fewer GC allocations** and **40%–83% fewer thunks** on small/medium lists (`n = 5..50`), with zero regressions at large sizes. Appears **40 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
lib.remove "" pieces
```

## After (fast)

```nix
builtins.filter (x: x != "") pieces
```

## When to ignore / Edge cases

- **Non-trivial `val` expressions:** If `val` is an expensive computation rather than a literal or variable, `builtins.filter (x: x != val) xs` would re-evaluate `val` on each element unless bound once in a `let` (whereas `lib.remove val` creates a shared thunk for `val` in its closure `Env`). Bind complex `val` expressions in a `let` before filtering.
- **Variable capture:** `nixperf lint -fix` automatically picks a fresh lambda parameter (e.g., `x1`) if `x` appears free in `val`.
- **Cold call sites / readability:** Marked `info` because one-shot calls save only microseconds; suppress with `# nixperf: ignore[PERF064]` if you prefer `lib.remove` for readability outside hot paths.

## See also

[PERF043](#perf043), [PERF060](#perf060), [PERF098](#perf098), [RT016](#rt016)
