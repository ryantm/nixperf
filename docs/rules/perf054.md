# PERF054 — Redundant O(n^2) `lib.unique` on an already-unique list (`attrNames` or nested `unique`) {#perf054}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF054` (`redundant-unique`) |
| **Severity** | `warning` |
| **Category** | `complexity` |
| **Auto-fixable** | Yes (`nixperf lint -fix`) |
| **Evaluator impact** | `iets-amplified` (C++ Nix & `iets`) |
| **Suppress** | `# nixperf: ignore[PERF054]` |

## Why it hurts

`lib.unique` in `nixpkgs/lib` is implemented in pure Nix as:

```nix
builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) [ ]
```

Because Nix attribute sets cannot hold duplicate keys, `builtins.attrNames s` is already sorted and strictly duplicate-free; likewise `lib.unique` is idempotent (`lib.unique (lib.unique xs) == lib.unique xs`). Wrapping either in `lib.unique` pays O(N^2) time and memory for an exact no-op.

- **C++ Nix:** Runs `N * (N - 1) / 2` `builtins.elem` comparisons and allocates `N` progressively larger `acc ++ [ e ]` list copies (O(N^2) `Value*` pointers) on the Boehm GC heap, burning CPU and GC cycles to return the identical elements in identical order.
- **`iets`:** All `N` intermediate growing list arrays (O(N^2) pointers) remain permanently allocated in `iets`'s bump-allocated worker arena with no mid-eval reclamation.

Measured across `n = 5..500`: **63%–87% fewer GC allocations** (7.6x less memory at `n = 500`) and **up to 82% fewer thunks**. Occurs in `nixpkgs` (e.g., `sanoid.nix`).

## Before (slow)

```nix
{
  datasets = lib.unique (builtins.attrNames cfg.datasets);
  deduped = lib.unique (lib.unique items);
}
```

## After (fast)

```nix
{
  datasets = builtins.attrNames cfg.datasets;
  deduped = lib.unique items;
}
```

## When to ignore / Edge cases

- **Order and laziness:** `lib.unique (builtins.attrNames s)` preserves the exact sorted order of `builtins.attrNames s`. Removing it changes nothing about output order or values.
- **Uniqueness of `attrValues`:** Note that `builtins.attrValues s` *can* contain duplicate values (different keys mapping to the same value), so `lib.unique (builtins.attrValues s)` is **not** redundant and is not flagged by this rule.
- Suppress exceptions with `# nixperf: ignore[PERF054]`.

## See also

[PERF055](#perf055), [PERF060](#perf060), [PERF071](#perf071), [RT002](#rt002), [RT031](#rt031)
