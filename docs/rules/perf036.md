# PERF036: `any (x: x == target)` invokes Nix lambdas instead of native `builtins.elem` {#perf036}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF036` |
| **Slug** | `any-eq-or-all-neq-over-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF036]` |

## Why it hurts

Testing list membership with `builtins.any (x: x == target) xs` forces the evaluator to allocate a closure environment and dispatch a Nix lambda on every single element until a match is found, whereas `builtins.elem target xs` runs the equality loop natively:

- **C++ Nix**: Measured across `n = 5..500`, switching to `builtins.elem` saves **45%–75% GC allocations** and up to **38% CPU** by eliminating per-element `Env` frame creation and lambda dispatch ([RT016](#rt016)). When scanning `builtins.attrNames s`, replacing with `builtins.hasAttr target s` further improves `O(n)` to `O(log n)` with zero list allocation.
- **`iets`**: Eliminates `O(n)` closure-call thunks from worker bump arenas and avoids per-element IR lambda dispatch overhead.

Observed across 7 sites in `nixpkgs` (100% sampled precision; all 7 auto-fixes parse cleanly). See [PERF134](#perf134) for the complementary `builtins.all (x: x != target) xs` pattern.

## Before (slow)

```nix
# Invokes a Nix lambda closure on every element
builtins.any (x: x == target) items

# Allocates all keys AND invokes a lambda per key
builtins.any (k: k == "debug") (builtins.attrNames cfg)
```

## After (fast)

```nix
# Native C++ / iets equality loop with zero lambda invocations
builtins.elem target items

# Zero-allocation O(log n) attribute check
builtins.hasAttr "debug" cfg
```

## When to ignore / Edge cases

- **Semantic equivalence**: `builtins.elem target xs` has identical Nix structural equality semantics and short-circuiting behavior to `builtins.any (x: x == target) xs`.
- **`hasAttr` on non-strings**: When rewriting `any (k: k == target) (attrNames s)` to `builtins.hasAttr target s`, `target` must be a string (otherwise guard with `builtins.isString target && builtins.hasAttr target s`). Suppress edge cases with `# nixperf: ignore[PERF036]`.

## See also

[RT016](#rt016), [PERF006](#perf006), [PERF009](#perf009), [PERF028](#perf028), [PERF037](#perf037), [PERF134](#perf134)
