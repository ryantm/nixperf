# PERF046 — `lib.foldlAttrs` ignores the attribute key instead of folding `builtins.attrValues` {#perf046}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF046` (`foldl-attrs-unused-key`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF046]` |

## Why it hurts

`lib.foldlAttrs f init set` is implemented in pure Nix as:

```nix
builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set)
```

When the callback ignores the attribute name (`_`), every step still pays for key extraction and dynamic lookup.

- **C++ Nix:** Allocates an `N`-element string list via `builtins.attrNames`, runs `N` binary-search lookups (`set.${name}`) against the sorted `Bindings` array, and allocates an extra curried wrapper closure `Env` per element. Calling `builtins.foldl'` on `builtins.attrValues set` reads all `N` values directly in one C++ pass with zero lookups (`nrLookups` drops by `N`).
- **`iets`:** Eliminates the dead `attrNames` key array, `N` lookup thunks, and curried wrapper closures from bump-allocated worker arenas, keeping the fold tight inside native `foldl'`.

Measured across `n = 5..2000`: **19%–84% fewer GC allocations** and **51%–91% fewer thunks**.

## Before (slow)

```nix
lib.foldlAttrs (acc: _: pkg: acc + pkg.weight) 0 packages
```

## After (fast)

```nix
builtins.foldl' (acc: pkg: acc + pkg.weight) 0 (builtins.attrValues packages)
```

## When to ignore / Edge cases

- **Order preservation:** `builtins.attrValues` yields values in lexicographically sorted attribute-name order — identical to `lib.foldlAttrs`.
- **Quadratic accumulators:** If the fold body accumulates with `++`, `//`, or string `+`, switching to `attrValues` removes key-lookup overhead but does not fix the O(N^2) copy; see [PERF001](#perf001), [PERF002](#perf002), and [PERF003](#perf003).
- **Library unit tests:** Tests explicitly exercising `lib.foldlAttrs` itself (such as `lib/tests/misc.nix` in `nixpkgs`) should suppress this rule with `# nixperf: ignore[PERF046]`.

## See also

[PERF001](#perf001), [PERF002](#perf002), [PERF030](#perf030), [PERF097](#perf097), [RT008](#rt008)
