# PERF131: `lib.isDerivation` inside a traversal loop adds per-element function call overhead {#perf131}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF131` |
| **Slug** | `lib-is-derivation-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | C++ Nix & iets |
| **Suppress** | `# nixperf: ignore[PERF131]` |

## Why it hurts

`lib.isDerivation` is defined in Nixpkgs as `value: value.type or null == "derivation"`. Nix's attribute-selection-with-default operator (`x.type or null`) is a single native C++ bytecode/AST check that safely returns `null` even when `x` is not an attribute set. Wrapping that check in `lib.isDerivation` inside a hot traversal (`map`, `filter`, `foldl'`, `mapAttrs`, `concatMap`, etc.) forces the evaluator to look up `isDerivation`, allocate an `Env` frame, bind `value`, and execute a Nix closure call on every single element (22 hits across `nixpkgs`).

In **C++ Nix**, inlining `(x.type or null) == "derivation"` inside loops cuts **up to 29% of GC allocations** and **50% of `Env` frames and Nix function calls** (helping relieve `Env`-allocation hot spots surfaced by [RT016](#rt016)). In **`iets`**, avoiding per-element `Env` allocations directly reduces permanent worker-arena memory usage over large package sets.

## Before (slow)

```nix
builtins.filter (x: lib.isDerivation x) items
```

## After (fast)

```nix
builtins.filter (x: (x.type or null) == "derivation") items
```

## When to ignore / Edge cases

- **Non-attrset elements**: `(x.type or null) == "derivation"` has the **exact same semantics** as `lib.isDerivation x` for every Nix value — including `null`, integers, strings, lists, and functions — because `.type or null` returns `null` when `x` is not an attrset.
- **Outside loops & point-free usage**: `nixperf` only flags `lib.isDerivation` when called inside a traversal loop body. Top-level one-off checks and point-free `builtins.filter lib.isDerivation items` are left alone.
- **Readability**: As an `info` rule, suppress in non-hot loops if you prefer the named helper: `# nixperf: ignore[PERF131]`.

## See also

[PERF068](#perf068), [PERF126](#perf126), [PERF127](#perf127), [RT016](#rt016)
