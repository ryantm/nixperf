# PERF073 — `lib.findFirst pred null xs != null` scans via pure-Nix `foldl'` instead of short-circuiting `builtins.any`/`builtins.elem` {#perf073}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF073` (`find-first-null-check`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix` when `null` cannot match `pred`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF073]` |

## Why it hurts

Testing list membership or existence by checking `lib.findFirst pred null xs != null` (or `== null`) invokes a pure-Nix `foldl'` traversal that inspects the entire list instead of short-circuiting in C++.

- **C++ Nix:** `lib.findFirst` wraps `builtins.foldl'` (which strictly walks every element of `xs`), allocating a closure `Env` and conditional thunks for every item even after a match has already been found. Native `builtins.elem target xs` and `builtins.any pred xs` execute directly in a C++ loop and return immediately on the first match.
- **`iets`:** Eliminates the pure-Nix `foldl'` thunk chain and all post-match predicate evaluations from bump-allocated worker arenas.

Measured across `n = 5..2000`: **32%–92% fewer GC allocations** and **91%–99.6% fewer thunks**. Occurs **6 times** across `nixpkgs` with 100% precision.

## Before (slow)

```nix
{
  noSlash = lib.findFirst (c: "/" == c) null chars == null;
  hasSilent = lib.findFirst ({ supportedFeatures, ... }: supportedFeatures == [ "silent" ]) null scripts != null;
}
```

## After (fast)

```nix
{
  noSlash = !(builtins.elem "/" chars);
  hasSilent = builtins.any ({ supportedFeatures, ... }: supportedFeatures == [ "silent" ]) scripts;
}
```

## When to ignore / Edge cases

- **`null` matching `pred`:** If `xs` can contain `null` *and* `pred null` evaluates to `true`, then `lib.findFirst pred null xs` returns `null` (indistinguishable from the default `null`), so `!= null` would return `false` whereas `builtins.any pred xs` returns `true`. `nixperf lint -fix` therefore marks the fix safe only when `pred` provably cannot match `null` (e.g., equality with a non-null literal or attrset-destructuring formal parameters `{ foo, ... }:`).
- **Actual value needed:** When you actually need the matched element itself (not just a boolean presence check), `lib.findFirst` is appropriate and this rule does not fire. Suppress edge cases with `# nixperf: ignore[PERF073]`.

## See also

[PERF006](#perf006), [PERF007](#perf007), [PERF036](#perf036), [PERF051](#perf051), [RT016](#rt016)
