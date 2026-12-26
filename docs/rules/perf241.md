# PERF241 — Repeated parameterized `import` of a heavy I/O or JSON/TOML-parsing `.nix` module {#perf241}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF241` (`cross-file-unshared-heavy-module-call`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

Nix's `fileEvalCache` memoizes `import ./mod.nix` **only at the file level**—it caches the top-level value returned by the file (the lambda itself), **not** calls to that lambda. When multiple files evaluate `import ./aliases.nix { inherit lib pkgs; }` and the lambda body inside `aliases.nix` calls `readFile`, `readDir`, `fromJSON`, `fromTOML`, `importJSON`, `importTOML`, or `listFilesRecursive`, the evaluator re-executes that filesystem I/O and parsing from scratch at every single call site.

- **C++ Nix**: Multiplies filesystem syscalls, JSON/TOML parsing CPU, and duplicate parsed heap trees in Boehm GC across all callers.
- **`iets`**: Allocates a fresh copy of the parsed data in the bump-allocated arena on every call without reclaiming earlier copies, inflating peak RSS.
- **Real-world `nixpkgs` audit**: 7 hits across `nixpkgs` with **100% precision** (much higher precision than generic repeated-import heuristics like [PERF079](#perf079)).

## Before (slow)

```nix
# aliases.nix — JSON parsing sits INSIDE the lambda, so it re-runs per caller
{ lib, pkgs }:
let
  data = builtins.fromJSON (builtins.readFile ./aliases.json);
in
lib.mapAttrs (_: name: pkgs.${name}) data

# module-a.nix and module-b.nix both call:
import ./aliases.nix { inherit lib pkgs; }
```

## After (fast)

```nix
# aliases.nix — hoist static I/O OUTSIDE the lambda so Nix's `import` cache memoizes it!
let
  data = builtins.fromJSON (builtins.readFile ./aliases.json);
in
{ lib, pkgs }:
lib.mapAttrs (_: name: pkgs.${name}) data
```

## When to ignore / Edge cases

- **Input-dependent I/O**: If the file path being read or parsed depends directly on one of the lambda arguments (e.g., `import ./load.nix { file = ./a.json; }` vs `{ file = ./b.json; }`), the I/O cannot be hoisted outside the lambda; consider passing a pre-parsed attrset via `_module.args` / `specialArgs` or suppress with `# nixperf: ignore[PERF241]`.
- **Independent evaluations**: If callers live in separate flake outputs or tests that are never evaluated in the same invocation, no runtime duplication occurs.

## See also

[PERF065](#perf065), [PERF079](#perf079), [PERF229](#perf229), [PERF230](#perf230), [RT005](#rt005), [RT006](#rt006)
