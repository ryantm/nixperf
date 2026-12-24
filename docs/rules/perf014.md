# PERF014: Repeated or per-call `import nixpkgs` instantiation {#perf014}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF014` |
| **Slug** | `repeated-import-nixpkgs` |
| **Severity** | `error` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No (manual refactor) |
| **Suppress** | `# nixperf: ignore[PERF014]` |

## Overview

Importing `nixpkgs` inside a lambda/map or multiple times in a file evaluates separate full Nixpkgs fixpoints.

## Why this is slow

Every `import nixpkgs { ... }` instantiates a fresh 25,000+ attribute Nixpkgs fixpoint, allocating closure environments, package thunks, and stdenv graphs that cannot be shared across instances.

**Evaluation impact:** 50–250 MiB Peak RSS and 200–1000 ms CPU per redundant Nixpkgs instantiation; triggers [RT004](#rt004) and [RT005](#rt005).

## Bad

```nix
builtins.map (pkg: (import nixpkgs { inherit system; }).${pkg}) names
```

## Good

```nix
let
  pkgs = import nixpkgs { inherit system; };
in
builtins.map (pkg: pkgs.${pkg}) names
```

## How to fix

Instantiate `pkgs` once per system at the flake/top-level entry point and pass `pkgs` down via function arguments or `specialArgs`.

## Caveats

Cross-compilation or distinct `config`/`overlays` genuinely require separate instances; hoist those once per distinct configuration.

## Related

[PERF015](#perf015), [RT004](#rt004), [RT005](#rt005)
