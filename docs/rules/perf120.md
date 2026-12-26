# PERF120 — `lib.singleton x` invokes a pure-Nix function call instead of `[ x ]` {#perf120}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF120` (`lib-singleton-over-list-literal`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF120]` |

## Why it hurts

In Nixpkgs `lib/lists.nix`, `lib.singleton` is defined in pure Nix as `x: [ x ]`. Calling `lib.singleton x` performs an attribute lookup on `lib` (if unqualified via `lib.`), allocates a closure `Env` frame for `x`, and dispatches a Nix lambda call solely to evaluate the literal `[ x ]`.

Inside loops (`map`, `concatMap`, `foldl'`), replacing `lib.singleton x` with `[ x ]` eliminates ~22% of GC allocations and 50% of `Env` frames and function calls in C++ Nix, and avoids allocating useless closure frames in `iets`'s bump arenas.

## Before (slow)

```nix
builtins.concatMap (p: if p.enable then lib.singleton p.pkg else [ ]) plugins
```

## After (fast)

```nix
builtins.concatMap (p: if p.enable then [ p.pkg ] else [ ]) plugins
```

## When to ignore / Edge cases

- **Higher-order function argument**: Passing `lib.singleton` unapplied as a callback (e.g. `builtins.map lib.singleton xs` or inside `lib.pipe`) is valid functional style and is **not** flagged—only saturated calls `lib.singleton x` are flagged.
- **Notice downstream fusion**: In the example above, `concatMap (p: if cond then [ p.pkg ] else [ ])` can often be simplified further to `builtins.map`/`builtins.filter` (see [PERF048](#perf048)).
- Suppress with `# nixperf: ignore[PERF120]`.

## See also

[PERF048](#perf048), [PERF068](#perf068), [PERF098](#perf098), [RT016](#rt016)
