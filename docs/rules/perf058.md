# PERF058 — `map (x: x.k) (filter (x: x ? k) xs)` runs two passes instead of native `builtins.catAttrs` {#perf058}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF058` (`map-attr-of-filter-has-attr`) |
| **Severity** | `info` |
| **Category** | `evaluation` |
| **Auto-fixable** | Yes (opt-in via `nixperf lint -fix -fix-unsafe`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF058]` |

## Why it hurts

Filtering a list of attribute sets for presence of key `k` (`x ? k`) and immediately projecting `x.k` via `builtins.map` executes two separate list passes, dispatches two Nix lambdas per surviving element, and allocates an intermediate filtered list.

- **C++ Nix:** `builtins.filter` allocates a closure `Env` per element and copies matching attrset pointers into a temporary Boehm-GC list; `builtins.map` then allocates a second list of projection thunks (`x.k`) that perform the same binary search on each attrset a second time. Native `builtins.catAttrs "k" xs` performs a single C++ loop over `xs`, binary-searching each attrset once and collecting matching values directly with zero Nix lambda dispatches.
- **`iets`:** Eliminates the intermediate filtered list and per-element `filter`/`map` closure frames that would otherwise stay permanently allocated in `iets`'s bump-allocated worker arena.

Measured across `n = 5..2000`: **up to 21% fewer GC allocations** with zero regressions at any size. Occurs in `nixpkgs` (e.g., `nodejs.nix` dependency output collection).

## Before (slow)

```nix
builtins.map (dep: dep.dev) (builtins.filter (dep: dep ? dev) sharedLibInputs)
```

## After (fast)

```nix
builtins.catAttrs "dev" sharedLibInputs
```

## When to ignore / Edge cases

- **Strict attrset type requirement (why auto-fix is unsafe):** `builtins.catAttrs "k" xs` throws a runtime type error if *any* element of `xs` is not an attribute set (for example, `null` entries commonly present in `buildInputs` via `lib.optional` or `null` placeholders), whereas `x ? k` silently returns `false` on non-attrsets.
- Only replace with `builtins.catAttrs` when every element of `xs` is guaranteed to be an attribute set (or filter non-nulls first). Because of this semantic difference, `PERF058` is marked opt-in unsafe (`Safe: false`, applied only with `-fix -fix-unsafe`) rather than applied automatically by `-fix`.
- **Laziness:** `builtins.catAttrs` copies the existing attribute value thunk pointer without forcing the value itself, matching `builtins.map (x: x.k)`. Suppress when `xs` can contain `null`/scalars with `# nixperf: ignore[PERF058]`.

## See also

[PERF045](#perf045), [PERF239](#perf239), [RT008](#rt008), [RT031](#rt031)
