# PERF240 — `cross-file-interprocedural-quadratic-fold` {#perf240}

| Property | Value |
| --- | --- |
| **ID** | `PERF240` |
| **Name** | `cross-file-interprocedural-quadratic-fold` |
| **Severity** | `error` |
| **Category** | `complexity` |
| **Auto-fix** | Advisory (manual refactor) |

## Summary

Propagates inter-procedural function summaries across `import ./helper.nix` file boundaries to detect `foldl'`/`foldl`/`foldr` calls invoking an imported helper that accumulates quadratically via `++`, `//`, `mergeAttrs`, `concatLists`, or `recursiveUpdate`.

## Why This Matters

When a quadratic fold step helper is extracted into a shared utility file (`util.nix`), single-file linters lose visibility into the step function body. `PERF240` summarizes exported 2-argument helpers across all scanned `.nix` files and resolves `import ./path` bindings at every fold call site, catching hidden $O(n^2)$ copying across module boundaries.

## Bad Example

```nix
# util.nix
{ mergeStep = acc: x: acc // x; }

# default.nix
let util = import ./util.nix;
in builtins.foldl' util.mergeStep { } attrsets
```

## Good Example

```nix
lib.mergeAttrsList attrsets
```

## Suppressing

```nix
# nixperf: ignore[PERF240]
```
