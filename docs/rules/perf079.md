# PERF079 — Repeated cross-file `import nixpkgs` or parameterized `import ./file.nix { ... }` calls {#perf079}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF079` (`repeated-cross-file-import-call`) |
| **Severity** | `warning` |
| **Category** | `nixpkgs` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF079]` |

## Why it hurts

During multi-file repository scans (`nixperf lint <dir>`), `PERF079` inspects cross-file imports to catch repeated instantiation of heavy fixpoints or shared helpers across separate `.nix` files:

- **C++ Nix:**
  1. Calling `import nixpkgs { ... }` / `import <nixpkgs> { ... }` in multiple files instantiates a separate **50–250 MiB** Nixpkgs fixpoint per call site ([RT004](#rt004), [RT005](#rt005)).
  2. Nix's `fileEvalCache` memoizes `import ./helper.nix` (returning the same parsed lambda), **not** applying that lambda to arguments (`(import ./helper.nix) { inherit pkgs; }`). Calling the same helper with identical arguments across modules re-evaluates its entire body and re-allocates its output on every call.
- **`iets`:** Duplicates the full evaluated attrset/fixpoint in bump-allocated worker arenas across every call site, inflating permanent RSS and repeating thunk graph evaluation.

## Before (slow)

```nix
# modules/a.nix
let pkgs = import <nixpkgs> { }; in pkgs.hello
```

```nix
# modules/b.nix
let pkgs = import <nixpkgs> { }; in pkgs.git
```

## After (fast)

```nix
# Instantiate pkgs (or shared helpers) once at the entry point (flake.nix / default.nix)
# and pass them down via function arguments, specialArgs, or _module.args:
{ pkgs, ... }: pkgs.hello
```

## When to ignore / Edge cases

- **Distinct-argument factories:** Parameterized builders/factories like `import ./make-test-python.nix { ... }` or `import ./generic.nix { version = "4.12"; ... }` invoked with *different* arguments per file cannot be memoized into one shared value; in large repositories like `nixpkgs`, `PERF079` can fire on these factory calls (for smarter detection targeting repeated parameterized imports whose callee actually runs heavy I/O or JSON/TOML parsing, see [PERF241](#perf241)).
- **Default formal parameters:** Standalone entrypoints written as `{ pkgs ? import <nixpkgs> { } }:` only evaluate the default when called without `pkgs`; when invoked from a parent flake/overlay that passes `pkgs`, the default thunk is never forced.
- **Subpath imports:** Importing a lightweight subpath like `import <nixpkgs/nixos/modules/testing/test-instrumentation.nix>` loads one module file, not the full Nixpkgs fixpoint.
- Suppress intentional standalone entrypoints or factory calls with `# nixperf: ignore[PERF079]`.

## See also

[PERF014](#perf014), [PERF072](#perf072), [PERF078](#perf078), [PERF241](#perf241), [RT005](#rt005)
