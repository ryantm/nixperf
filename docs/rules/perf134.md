# PERF134: `all (x: x != val) xs` dispatches a Nix closure per element instead of negated C++ `builtins.elem` {#perf134}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF134` |
| **Slug** | `all-neq-over-not-elem` |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF134]` |

## Why it hurts

`builtins.all (x: x != val) xs` invokes a Nix lambda for every element of `xs`: on each iteration, the evaluator allocates an `Env` frame, binds `x`, enters the closure body, and runs the `!=` comparison. Worse, when `xs` is `builtins.attrNames s`, it also allocates a full N-element list of key strings just to scan them linearly in O(N) time.

Replacing this with `!(builtins.elem val xs)` moves the entire scan into C++ with zero Nix closure calls or `Env` allocations (eliminating **up to 100% of GC allocations, `Env` frames, and Nix function calls**). On `builtins.attrNames s`, `!(builtins.hasAttr val s)` turns an O(N) allocation + linear scan into an O(log N) binary search over the sorted attrset with zero list allocation. In **`iets`**, eliminating the per-element `Env` allocations keeps worker arenas clean and avoids creating unnecessary thunk-evaluation frames.

## Before (slow)

```nix
isWorker = builtins.all (role: role != "master") machine.roles;
missingKey = builtins.all (k: k != target) (builtins.attrNames cfg);
```

## After (fast)

```nix
isWorker = !(builtins.elem "master" machine.roles);
missingKey = !(builtins.hasAttr target cfg);
```

## When to ignore / Edge cases

- **Non-string `val` on `builtins.attrNames s`**: `builtins.all (k: k != val) (builtins.attrNames s)` returns `true` if `val` is a non-string (e.g., `null` or an integer), whereas `builtins.hasAttr val s` throws a type error if `val` is not a string. Ensure `val` is a string when converting the `attrNames` variant (or guard with `builtins.isString val`).
- **Dependent right-hand side**: Predicates where the compared value depends on `x` (e.g., `all (x: x != f x) xs`) cannot be expressed with `elem` and are not flagged.
- **Repeated membership tests**: If you check `!(builtins.elem val xs)` inside another loop, convert `xs` to an attrset once for O(log N) lookups (see [PERF005](#perf005)).
- Suppress specific cases with `# nixperf: ignore[PERF134]`.

## See also

[PERF005](#perf005), [PERF009](#perf009), [PERF036](#perf036), [PERF135](#perf135)
