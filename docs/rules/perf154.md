# PERF154: Directly applied `lib.id x` or `lib.const x y` runs pure-Nix combinators for a no-op {#perf154}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF154` |
| **Slug** | `lib-id-const-applied` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF154]` |

## Why it hurts

`lib.id` (`x: x`) and `lib.const` (`x: y: x`) exist as first-class combinators to pass into higher-order functions (such as `lib.mapAttrs` or `builtins.filter`). When called directly with all of their arguments (`lib.id x` or `lib.const x y`), Nix still performs a `lib` attribute lookup, allocates 1–2 curried `Env` frames, builds thunks for the arguments, and executes pure-Nix closure calls only to return `x` completely unchanged.

In **C++ Nix**, replacing saturated `lib.id x` or `lib.const x y` directly with `x` eliminates **69%–96% of GC allocations**, **99.8%–100% of wrapper thunks**, and **50%–100% of `Env` frames and Nix function calls**. In **`iets`**, removing the no-op closure indirection avoids retaining dead `Env` frames in bump-allocated worker arenas.

## Before (slow)

```nix
value = lib.const 42 unusedItem;
same = lib.id cfg.name;
```

## After (fast)

```nix
value = 42;
same = cfg.name;
```

## When to ignore / Edge cases

- **Unapplied higher-order callbacks**: Passing `lib.id` or `lib.const 42` as a function argument (for example, `builtins.filter lib.id flags` or `lib.genAttrs names (lib.const true)`) is not flagged by `PERF154` (though see [PERF076](#perf076) for `builtins.map lib.id xs`).
- **Laziness of discarded argument `y`**: Because Nix is call-by-need, `lib.const x y` never forces `y` (even if `y` would `throw`), so replacing `lib.const x y` with `x` preserves exact laziness and error behavior.
- **Unit tests**: Tests verifying `lib.id` or `lib.const` themselves should be excluded or suppressed with `# nixperf: ignore[PERF154]`.

## See also

[PERF076](#perf076), [PERF153](#perf153)
