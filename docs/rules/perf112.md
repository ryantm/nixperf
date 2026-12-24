# PERF112: Repeated `lib.*` attribute lookups inside a loop callback {#perf112}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF112` |
| **Slug** | `unhoisted-lib-selects-in-loop` |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF112]` |

## Overview

Every `lib.foo` or `lib.strings.hasPrefix` expression inside a `map`, `filter`, `concatMap`, `mapAttrs`, or `foldl'` callback performs a binary search on the `lib` attribute set (and sub-attrsets) on **every single iteration** instead of reading an $O(1)$ lexical scope slot.

## Why this is slow

Hoisting `lib` helpers into lexical scope with `inherit (lib) ...;` replaces repeated binary searches with direct lexical slot reads and allows C++ Nix's `maybeThunk` optimization (`nrAvoided`) to skip allocating thunks for those lookups. In Nixpkgs (`pkgs/stdenv/generic/make-derivation.nix`, commit `c3c31aa7`), hoisting `inherit (lib)` eliminated **33.7% of all attribute lookups**, **2.7% of thunks**, and **3.2% of GC heap** across full Nixpkgs evaluation; microbenchmarks confirm up to **99.9% fewer lookups** inside tight loops.

## Bad

```nix
builtins.map (x: lib.strings.hasPrefix "foo_" x && lib.strings.hasSuffix "_bar" x) items
```

## Good

```nix
let
  inherit (lib.strings) hasPrefix hasSuffix;
in
builtins.map (x: hasPrefix "foo_" x && hasSuffix "_bar" x) items
```

## How to fix

Bind frequently called `lib` functions once outside the loop via `let inherit (lib) ...; in` (or `inherit (lib.strings) ...;`).

## Related

[PERF094](#perf094), [PERF104](#perf104)
