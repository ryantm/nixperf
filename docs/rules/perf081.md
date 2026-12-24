# PERF081: Impure builtin (`currentTime`, `currentSystem`, `getEnv`) defeats Nix evaluation caching {#perf081}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF081` |
| **Slug** | `impure-eval-cache-buster` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-Fixable** | No |
| **Suppress** | `# nixperf: ignore[PERF081]` |

## Overview

`builtins.currentTime`, `builtins.currentSystem`, and `builtins.getEnv` introduce evaluation-time impurity that prevents Nix from reusing its evaluation cache and fails under pure flake evaluation.

## Why this is slow

Impure evaluation results cannot be safely cached across runs (forcing full re-evaluation on every command) and make derivations non-reproducible across machines and timestamps.

## Bad

```nix
let sys = builtins.currentSystem; in pkgs.${sys}
```

## Good

```nix
system: pkgs.${system}
```

## How to fix

Accept explicit parameters (`system`, flake inputs, or module options) rather than reading ambient host time, system, or environment variables during evaluation.

## Related

[PERF017](#perf017), [PERF077](#perf077)
