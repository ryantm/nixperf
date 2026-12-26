# PERF081 — Impure builtin (`currentTime`, `currentSystem`, `getEnv`) defeats Nix evaluation caching {#perf081}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF081` (`impure-eval-cache-buster`) |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fixable** | No |
| **Evaluator impact** | `C++ Nix & iets` |
| **Suppress** | `# nixperf: ignore[PERF081]` |

## Why it hurts

`builtins.currentTime`, `builtins.currentSystem`, and `builtins.getEnv` read ambient host state during evaluation, breaking purity and forcing evaluators to discard cached evaluation results.

- **C++ Nix:** Any evaluation referencing these builtins cannot be served cleanly from the flake evaluation cache (and fails outright unless `--impure` is passed). In particular, embedding `builtins.currentTime` in a derivation attribute changes the `.drv` hash on every second, busting both evaluation and build caches across runs.
- **`iets`:** Defeats pure evaluation caching and incremental reuse across invocations, forcing full re-evaluation and IR recompilation of dependent subgraphs.

## Before (slow)

```nix
let
  pkgs = import <nixpkgs> { system = builtins.currentSystem; };
  buildStamp = toString builtins.currentTime;
in
pkgs.writeText "stamp" buildStamp
```

## After (fast)

```nix
# Accept explicit parameters (or flake inputs like self.lastModified) instead of ambient state:
{ pkgs, lastModified ? 0 }:
pkgs.writeText "stamp" (toString lastModified)
```

## When to ignore / Edge cases

- **Optional formal argument defaults:** In non-flake `default.nix`, release scripts, or standalone NixOS tests, `{ system ? builtins.currentSystem, ... }:` is a common ergonomics idiom (representing the majority of raw occurrences in `nixpkgs`). Because Nix defaults are lazy, `builtins.currentSystem` is **never evaluated** when CI or a flake passes `system` explicitly.
- **Intentional impure CLI wrappers:** Developer convenience scripts explicitly run with `--impure` (e.g., reading `builtins.getEnv "PWD"` for local editable paths or `pkgs/top-level/impure.nix`) should suppress this rule with `# nixperf: ignore[PERF081]`.

## See also

[PERF017](#perf017), [PERF077](#perf077), [PERF100](#perf100), [RT025](#rt025)
