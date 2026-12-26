# PERF210 — Unlocked remote `builtins.getFlake` or `builtins.trace` inside a traversal loop {#perf210}

| Field | Value |
| --- | --- |
| **Rule ID** | `PERF210` (`unpinned-get-flake-and-trace-in-loop`) |
| **Severity** | `warning` |
| **Category** | `evaluation` |
| **Auto-fixable** | No (advisory) |
| **Evaluator impact** | `C++ Nix & iets` |

## Why it hurts

This rule catches two severe evaluation-time performance hazards that affect both C++ Nix and `iets`:

1. **Unlocked remote `builtins.getFlake`**: Calling `builtins.getFlake "github:NixOS/nixpkgs"` (without pinning `?rev=...&narHash=...` or declaring it in `flake.nix` `inputs`) requires impure evaluation, triggers synchronous network metadata resolution against remote APIs, bypasses `flake.lock`, and defeats Nix's evaluation cache (`eval-cache`).
2. **`builtins.trace` / `lib.traceVal*` inside traversal loops**: Placing trace calls inside `map`, `filter`, `mapAttrs`, or `foldl'` forces eager formatting of the traced message and performs synchronous `stderr` write syscalls on every element (`O(n)` I/O). On `iets`, traced expressions also force values prematurely and serialize workers on stderr logging.

## Before (slow)

```nix
# 1. Impure, cache-busting remote flake lookup
(builtins.getFlake "github:NixOS/nixpkgs").legacyPackages.x86_64-linux
```

```nix
# 2. Eager O(n) stderr I/O inside a traversal
builtins.map (x: builtins.trace "processing ${x.name}" x.value) items
```

## After (fast)

```nix
# 1. Declare as a locked input in flake.nix and pass `inputs` down
inputs.nixpkgs.legacyPackages.x86_64-linux
```

```nix
# 2. Remove debug traces from production loops (or trace a single summary outside)
builtins.map (x: x.value) items
```

## When to ignore / Edge cases

- **Cold error/warning branches**: In `nixpkgs` audits, 1 of 4 hits occurred inside a rare duplicate-ID warning branch (`users-groups.nix`) that only fires when user configuration is invalid. If a `trace` sits exclusively inside a cold error/deprecation branch that rarely executes, suppress with `# nixperf: ignore[PERF210]`.
- **Interactive debugging / REPL scripts**: Temporary `builtins.trace` calls during debugging or ad-hoc `nix eval --impure` scripts using `builtins.getFlake` are fine locally, but should not be committed to shared NixOS/flake modules.

## See also

[PERF078](#perf078), [PERF108](#perf108), [RT017](#rt017), [RT025](#rt025)
