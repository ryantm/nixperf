# PERF135: `elem val (map f xs)` allocates the entire mapped list before scanning instead of short-circuiting `builtins.any` {#perf135}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF135` |
| **Slug** | `elem-of-map-over-any` |
| **Severity** | `warning` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | iets-amplified (C++ Nix & iets) |
| **Suppress** | `# nixperf: ignore[PERF135]` |

## Why it hurts

`builtins.map f xs` eagerly allocates an N-element `Value*` array and N thunk closures (one per element of `xs`) before `builtins.elem` inspects even the first element. Even if `val` matches the very first item in `xs`, the entire mapped list and all N thunks have already been allocated and immediately become garbage.

Replacing this with `builtins.any (x: f x == val) xs` fuses the projection and equality test into a single short-circuiting loop with zero intermediate list allocation. In **C++ Nix**, this cuts **100% of GC allocations and 50% of thunks** on early hits, and **33%–100% of GC allocations and 67% of thunks** even on a full miss. In **`iets`**, this is amplified because bump-allocated worker arenas never reclaim the discarded mapped list or unused element thunks mid-evaluation.

## Before (slow)

```nix
builtins.elem pname (builtins.map (pkg: pkg.pname) buildInputs)
```

## After (fast)

```nix
builtins.any (pkg: pkg.pname == pname) buildInputs
```

## When to ignore / Edge cases

- **Expensive `val` expressions**: In `elem val (map f xs)`, `val` is evaluated once; in `any (x: f x == val) xs`, `val` appears inside the lambda body. `nixperf` only auto-fixes when `val` is a cheap atomic expression (variable, literal, or simple attribute selection). If `val` is an expensive computation, bind it once with `let target = ...; in builtins.any (x: f x == target) xs`.
- **Shadowed lambda parameter**: If `f` uses a parameter name that shadows a variable referenced inside `val` (e.g. `elem x (map (x: x.name) xs)`), rename the lambda parameter (`y: y.name == x`) before rewriting; `nixperf` skips auto-fix when shadowing is detected.
- **Repeated checks over the same `xs`**: If you test membership for many different `val`s against the same `map f xs`, hoist the mapped result (or build an attrset) outside the loop rather than re-scanning with `any`.
- Suppress specific cases with `# nixperf: ignore[PERF135]`.

## See also

[PERF006](#perf006), [PERF037](#perf037), [PERF102](#perf102), [PERF134](#perf134)
