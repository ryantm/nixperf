# PERF028: `foldl'` with `||`/`&&` evaluates all elements instead of short-circuiting {#perf028}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF028` |
| **Slug** | `foldl-boolean-or-and` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF028]` |

## Why it hurts

`builtins.foldl'` always iterates through every element of a list from index `0` to `n - 1`. Folding `||` (`lib."or"`) or `&&` (`lib.and`) inside `foldl'` (or `foldr`) keeps invoking the Nix lambda on all remaining elements even after `acc` has already become `true` (for `||`) or `false` (for `&&`):

- **C++ Nix**: Pays `O(n)` closure invocations, `Env` frame allocations, and strict accumulator forcing instead of `O(1)` best-case short-circuiting in native C++ `builtins.any` / `builtins.all`.
- **`iets`**: Evaluates `O(n)` redundant fold-step thunks in worker bump arenas instead of returning immediately on the first deciding element.

Observed across 14 sites in `nixpkgs` (100% sampled precision; all 14 auto-fixes parse cleanly).

## Before (slow)

```nix
# Continues invoking the lambda for all remaining items after the first `true`
builtins.foldl' (acc: x: acc || x.enabled) false services

builtins.foldl' (acc: x: acc && x.valid) true checks
```

## After (fast)

```nix
# Native C++ / iets short-circuiting: stops at the first deciding element
builtins.any (x: x.enabled) services

builtins.all (x: x.valid) checks
```

## When to ignore / Edge cases

- **Strictness & type checking on trailing elements**: Because `builtins.any`/`builtins.all` stop at the first `true`/`false`, trailing elements are never forced. With `foldl' (acc: x: acc || pred x) false xs`, Nix's `||` already skips evaluating `pred x` once `acc == true`, *except* when the operand order is reversed (`pred x || acc`) or when using `lib.or`/`lib.and` — in those cases `any`/`all` is strictly lazier and avoids forcing trailing elements.
- **Suppressing**: If you intentionally want to force a boolean check across every element for validation side effects (e.g., triggering `throw`), suppress with `# nixperf: ignore[PERF028]`.

## See also

[PERF006](#perf006), [PERF013](#perf013), [PERF026](#perf026), [PERF036](#perf036)
