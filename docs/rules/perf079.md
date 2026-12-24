# PERF079: Repeated cross-file `import nixpkgs` or parameterized `import ./file.nix { ... }` calls {#perf079}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF079` |
| **Slug** | `repeated-cross-file-import-call` |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF079]` |

## Overview

During multi-file scans (`nixperf lint <dir>`), `PERF079` tracks cross-file import graphs to flag:
1. `import nixpkgs { ... }` / `import <nixpkgs> { ... }` / `import inputs.nixpkgs { ... }` appearing in **2 or more distinct files** in the same repository.
2. Parameterized local imports (`import ./helper.nix { ... }`) invoked **3 or more times across ≥2 distinct files**.

## Why this is slow

- Each `import nixpkgs { ... }` evaluates a fresh 50–250 MiB Nixpkgs fixpoint.
- Nix memoizes `import ./helper.nix` (returning the same lambda), **not** applying that lambda to arguments (`(import ./helper.nix) { inherit pkgs; }`). Re-calling it across modules re-evaluates the function body every time.

## Bad

```nix
# modules/a.nix
let pkgs = import <nixpkgs> { }; in pkgs.hello

# modules/b.nix
let pkgs = import <nixpkgs> { }; in pkgs.git
```

## Good

```nix
# flake.nix / default.nix instantiates pkgs once and passes it down:
{ pkgs, ... }: pkgs.hello
```

## How to fix

Instantiate `pkgs` (or parameterized local helper libraries) once at the repository entry point and pass them down via function arguments, `specialArgs`, or `_module.args`.

## Related

[PERF014](#perf014), [PERF072](#perf072), [PERF078](#perf078)
