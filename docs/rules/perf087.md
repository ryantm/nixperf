# PERF087 — `mapAttrsRecursive`/`filterAttrsRecursive`/`collect` on `pkgs`/`nixpkgs` descends into derivations {#perf087}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF087` (`unbounded-recursive-attrset-walk`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF087]` |

## Why it hurts

`lib.mapAttrsRecursive`, `lib.filterAttrsRecursive`, and `lib.collect` descend unconditionally into every nested attribute set. In Nixpkgs, top-level package sets (`pkgs`, `nixpkgs`, `final`, `prev`, `super`, `self`) contain tens of thousands of derivations, each of which is itself an attrset containing `passthru`, `override`, `drvAttrs`, `stdenv`, and cyclic references back into `pkgs` (such as `pkgs.pkgs` or `pkgs.stdenv.cc.pkgs`).

Walking `pkgs` without a stopping predicate forces huge swathes of the Nixpkgs fixpoint and can recurse infinitely into cyclic package-set references—triggering multi-gigabyte memory explosions or stack overflows in C++ Nix, and exhausting bump-allocated worker arenas in `iets`.

## Before (slow)

```nix
lib.mapAttrsRecursive (path: v: if lib.isDerivation v then v.name else v) pkgs
```

## After (fast)

```nix
lib.mapAttrsRecursiveCond
  (as: !(lib.isDerivation as) && (as.recurseForDerivations or false))
  (path: v: v.name)
  myPackageSet
```

## When to ignore / Edge cases

- **Use `Cond` variants or narrow subsets**: Prefer `lib.mapAttrsRecursiveCond (as: !(lib.isDerivation as))` (and check `recurseForDerivations or false` for package scopes) or run the traversal over a small, non-cyclic leaf attrset rather than `pkgs`/`final`/`prev`.
- **Shadowed variable names**: If a local parameter happens to be named `self` or `prev` but holds a small non-cyclic plain attrset (not a Nixpkgs fixpoint or flake), suppress with `# nixperf: ignore[PERF087]`.

## See also

[PERF070](#perf070), [PERF085](#perf085), [RT004](#rt004), [RT019](#rt019)
