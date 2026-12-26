# PERF213 — `lib.zipAttrs [ ]` / `lib.zipAttrsWith f [ ]` / `lib.toShellVars { }` on empty literals {#perf213}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF213` (`empty-zip-attrs-and-shell-vars`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.zipAttrs`, `lib.zipAttrsWith`, and `lib.toShellVars` are pure-Nix library helpers that set up curried closures, `mapAttrsToList`, and `concatStringsSep` scaffolding before delegating to builtins. Calling them on an empty literal `[ ]` or `{ }` still pays for function-dispatch `Env` frames, thunks, and empty intermediate containers—contributing to Boehm GC churn in C++ Nix and uncollected arena bytes in `iets` when executed inside loops or per-package builders.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1` across `n ∈ {50, 500, 2000}`: **-46.8% to -99.1% GC allocations**, **-99.8% to -100.0% thunks**, and **up to -77.1% `Env` frames and function calls**.

## Before (slow)

```nix
{
  merged = lib.zipAttrs [ ];
  combined = lib.zipAttrsWith (name: vals: vals) [ ];
  shellEnv = lib.toShellVars { };
}
```

## After (fast)

```nix
{
  merged = { };
  combined = { };
  shellEnv = "";
}
```

## When to ignore / Edge cases

- **No semantic difference**: On literal `[ ]` or `{ }`, none of these helpers invoke their callback or produce string context, so `{ }` and `""` are exact drop-in replacements.
- **Unit tests / documentation examples**: Suppress with `# nixperf: ignore[PERF213]` in tests verifying empty-input handling of `lib.zipAttrs*` or `lib.toShellVars`.

## See also

[PERF219](#perf219), [PERF226](#perf226), [PERF232](#perf232), [RT016](#rt016)
