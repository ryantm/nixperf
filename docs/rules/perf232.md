# PERF232 — Empty-input `cartesianProduct`, `attrsToList { }`, or empty-dimension `crossLists` runs pure-Nix scaffolding needlessly {#perf232}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF232` (`empty-combinatorial-and-attr-helpers`) |
| **Severity** | `info` |
| **Category** | `memory` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

`lib.cartesianProduct`, `lib.attrsToList`, and `lib.crossLists` are pure-Nix combinators built over `foldl'`, `concatMap`, `mapAttrsToList`, and closure-allocating lambdas. Invoking `lib.cartesianProduct { }`, `lib.cartesianProduct` where any dimension is `[ ]`, `lib.attrsToList { }`, or `lib.crossLists` with an empty list dimension executes all of that pure-Nix setup only to produce the constant `[ { } ]` or `[ ]`—creating unnecessary Boehm GC allocations in C++ Nix and permanent bump-arena overhead in `iets`.

Measured with `NIX_SHOW_STATS=1 NIX_COUNT_CALLS=1`: **60%–76% extra GC allocations**, **86%–99.9% more thunks**, and **50%–83% more function calls**.

## Before (slow)

```nix
{
  unit = lib.cartesianProduct { };
  emptyMatrix = lib.cartesianProduct { arch = [ ]; os = [ "linux" ]; };
  pairs = lib.attrsToList { };
  crossed = lib.crossLists (a: b: "${a}-${b}") [ [ ] [ "x" "y" ] ];
}
```

## After (fast)

```nix
{
  unit = [ { } ];
  emptyMatrix = [ ];
  pairs = [ ];
  crossed = [ ];
}
```

## When to ignore / Edge cases

- **Note the identity element**: `lib.cartesianProduct { }` returns `[ { } ]` (a 1-element list containing the empty attrset), whereas `lib.cartesianProduct { a = [ ]; ... }` returns `[ ]` (the empty list). The auto-fixer preserves this distinction.
- **Unit tests**: In `nixpkgs`, both hits (`lib/tests/misc.nix`) unit-test `lib.cartesianProduct` on empty inputs. Suppress in tests with `# nixperf: ignore[PERF232]`.

## See also

[PERF213](#perf213), [PERF219](#perf219), [PERF226](#perf226), [RT016](#rt016)
