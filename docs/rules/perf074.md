# PERF074 — `builtins.elem x [ a ]` or `builtins.elem x [ ]` invokes list membership primop for a 0–1 element literal {#perf074}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF074` (`elem-singleton-or-empty-list`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF074]` |

## Why it hurts

Testing `builtins.elem x [ a ]` allocates a 1-element list array and dispatches the `prim_elem` primop on every evaluation where native equality `x == a` compiles directly to `ExprOpEq`; similarly `builtins.elem x [ ]` allocates an empty list check to always return `false`.

- **C++ Nix:** Inside `filter`, `map`, or `any` callbacks, `[ a ]` allocates a fresh 1-element `Value*` array and thunk on every iteration, followed by a primop call into `prim_elem`. Direct `x == a` avoids list allocation and primop dispatch completely.
- **`iets`:** Eliminates repeated 1-element list allocations and `elem` primop call frames from bump-allocated worker arenas inside hot loops.

Measured across `n = 5..2000`: **17%–45% fewer GC allocations** and **71%–99.9% fewer thunks**. Occurs **13 times** across `nixpkgs`.

## Before (slow)

```nix
{
  isUnsupported = builtins.elem reason [ "unsupported" ];
  neverMatches = builtins.elem item [ ];
}
```

## After (fast)

```nix
{
  isUnsupported = reason == "unsupported";
  neverMatches = false;
}
```

## When to ignore / Edge cases

- **Strictness of `x` on empty list:** `builtins.elem x [ ]` does not force `x` (returning `false` immediately), and `false` also does not force `x` — 100% semantically identical. Likewise `builtins.elem x [ a ]` and `x == a` perform the exact same Nix structural equality comparison (`eqValues`).
- **Placeholder lists:** If `[ "unsupported" ]` is intentionally kept as a list because additional items are frequently added/commented out, or in unit tests for `elem` (like `lib/tests/misc.nix`), suppress with `# nixperf: ignore[PERF074]`.

## See also

[PERF005](#perf005), [PERF036](#perf036), [PERF086](#perf086), [RT014](#rt014)
