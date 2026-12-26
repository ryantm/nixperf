# PERF196 — Pure-Nix `lib.boolToYesNo`, `lib.mapNullable`, or `lib.concat` wrapper overhead {#perf196}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF196` |
| **Slug** | `lib-trivial-inline-helpers` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF196]` |

## Why it hurts

`lib.boolToYesNo b`, `lib.mapNullable f x`, and `lib.concat a b` are trivial 1-line pure-Nix functions (`b: if b then "yes" else "no"`, `f: a: if a == null then a else f a`, `a: b: a ++ b`). Every call performs an attribute lookup on `lib`, dispatches one or two curried Nix closures, and allocates `Env` frames and thunks — whereas native Nix syntax (`if ... then ... else ...` and `++`) evaluates directly in C++ without allocating any closures.

- **C++ Nix**: Inlining these wrappers removes the pure-Nix curried function calls and `Env` allocations, cutting **61%–99% of GC allocations**, **99.8%–100% of thunks**, **50%–76% of `Env` frames and Nix calls**, and **98%–100% of lookups** (102 sites across Nixpkgs: 94 `boolToYesNo`, 8 `mapNullable`).
- **`iets`**: Eliminates dead curried `Env` frames and thunk wrappers from bump-allocated worker arenas and lets the IR compiler emit direct conditional / concat instructions.

## Before (slow)

```nix
{
  opt = lib.boolToYesNo cfg.enable;
  nextPort = lib.mapNullable (p: p + 1) cfg.port;
  combined = lib.concat baseArgs extraArgs;
}
```

## After (fast)

```nix
{
  opt = if cfg.enable then "yes" else "no";
  nextPort = if cfg.port == null then null else cfg.port + 1;
  combined = baseArgs ++ extraArgs;
}
```

## When to ignore / Edge cases

- **Complex `mapNullable` expressions**: `PERF196` only matches `lib.mapNullable f x` when `x` is `null` or a pure identifier / simple attribute selection (e.g., `cfg.port`) so repeating `x` in `if x == null then null else f x` never evaluates an expensive function call twice. For a complex expression, keep `let x = ...; in if x == null then null else f x`.
- **Higher-order usage**: Passing `lib.boolToYesNo` or `lib.concat` as a first-class function argument (e.g., `builtins.map lib.boolToYesNo flags` or `builtins.foldl' ...`) is not flagged.
- **Cold one-shot config files**: Outside loops, `lib.boolToYesNo` in a single NixOS module has small absolute cost; suppress with `# nixperf: ignore[PERF196]` if you prefer the helper style.

## See also

[PERF126](#perf126), [PERF175](#perf175), [PERF191](#perf191), [PERF203](#perf203), [RT016](#rt016)
