# PERF014: Repeated or per-call `import nixpkgs` instantiation {#perf014}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF014` |
| **Slug** | `repeated-import-nixpkgs` |
| **Severity** | `error` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No (manual refactor) |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF014]` |

## Why it hurts

While Nix's `fileEvalCache` memoizes parsing `nixpkgs/default.nix` into a lambda, calling that lambda (`import nixpkgs { inherit system; }`) creates a brand-new 25,000+ attribute Nixpkgs fixed point every time. Placing `import nixpkgs { ... }` inside a `map`/lambda or repeating it across files prevents thunk sharing between instances:

- **C++ Nix**: Each redundant Nixpkgs instantiation adds roughly **50–250 MiB Peak RSS** and **200–1,000 ms CPU** as stdenv stages, `lib`, and package thunks are allocated from scratch ([RT004](#rt004), [RT005](#rt005)).
- **`iets`**: Every duplicate instantiation recompiles/re-instantiates a massive thunk graph into non-reclaimed bump arenas and multiplies IR/eval work ([RT030](#rt030)).

Observed across 5 sites in `nixpkgs`.

## Before (slow)

```nix
# Instantiates an entire fresh Nixpkgs fixpoint for every package name!
builtins.map (pkg: (import nixpkgs { inherit system; }).${pkg}) names
```

## After (fast)

```nix
# Instantiate Nixpkgs once per system/config and share the resulting attrset
let
  pkgs = import nixpkgs { inherit system; };
in
builtins.map (pkg: pkgs.${pkg}) names
```

In NixOS or flake architectures, instantiate `pkgs` once at the top level (e.g., via `nixpkgs.legacyPackages.${system}` when no custom `config`/`overlays` are needed) and pass it down via function arguments or `specialArgs`.

## When to ignore / Edge cases

- **Subpath imports**: Importing a single module file from nixpkgs (e.g., `import <nixpkgs/nixos/modules/testing/test-instrumentation.nix>`) does *not* instantiate a Nixpkgs fixpoint; only full `import nixpkgs { ... }` calls carry this cost.
- **Distinct `system`, `config`, or `overlays`**: Cross-compilation or distinct `allowUnfree`/overlay configurations genuinely require separate `pkgs` instances — hoist one shared binding per distinct configuration and suppress with `# nixperf: ignore[PERF014]`.

## See also

[RT004](#rt004), [RT005](#rt005), [RT030](#rt030), [PERF015](#perf015), [PERF021](#perf021)
