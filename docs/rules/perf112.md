# PERF112 — Repeated `lib.*` attribute lookups inside a loop callback {#perf112}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF112` (`unhoisted-lib-selects-in-loop`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF112]` |

## Why it hurts

Nixpkgs' `lib` attrset contains hundreds of bindings (plus nested sub-attrsets like `lib.strings`, `lib.lists`, `lib.attrsets`). Every `lib.foo` or `lib.strings.hasPrefix` expression inside a loop callback (`map`, `filter`, `foldl'`, `mapAttrs`, etc.) executes one or two runtime binary searches (`nrLookups`) against `lib` on **every single iteration** instead of reading a pre-resolved O(1) lexical slot from an enclosing `let` environment.

In C++ Nix, hoisting `let inherit (lib.strings) hasPrefix hasSuffix; in` outside hot loops eliminates up to 99.9% of those repeated lookups—delivering measurable real-world wins (e.g. -33.7% lookups, -2.7% thunks, and -3.2% heap in Nixpkgs `make-derivation.nix`). In `iets`, hoisted lexical bindings similarly avoid repeated attrset lookups and thunk graph indirection across iterations.

## Before (slow)

```nix
builtins.filter (
  x:
  lib.strings.hasPrefix "lib" x
  && lib.strings.hasSuffix ".so" x
  && !(lib.strings.hasInfix "debug" x)
) files
```

## After (fast)

```nix
let
  inherit (lib.strings) hasPrefix hasSuffix hasInfix;
in
builtins.filter (
  x: hasPrefix "lib" x && hasSuffix ".so" x && !(hasInfix "debug" x)
) files
```

## When to ignore / Edge cases

- **Cold or lazy error/assertion branches**: If the `lib.*` calls sit inside a rarely-evaluated assertion message (`assert cond; ...` or `throw (lib.concatStringsSep ...)`), they are never forced on the fast path, so hoisting adds little value.
- **Small lists**: For loops over 2–10 items evaluated once, readability may outweigh micro-saving a few attribute lookups.
- **Threshold**: `PERF112` fires when a loop callback contains ≥ 3 `lib.*` selects or ≥ 2 nested `lib.sub.fn` selects. Suppress with `# nixperf: ignore[PERF112]`.

## See also

[PERF094](#perf094), [PERF104](#perf104), [RT008](#rt008), [RT018](#rt018)
