# PERF210: `unpinned-get-flake-and-trace-in-loop` {#perf210}

- **Severity**: `warning`
- **Category**: `evaluation`
- **Auto-fix**: No (advisory)

## Problem

1. Calling `builtins.getFlake` with an unlocked remote flake reference (such as `"github:NixOS/nixpkgs"` without `?rev=...` / `narHash=...`) forces impure network resolution during evaluation, bypasses `flake.lock`, and defeats Nix's evaluation cache.
2. Leaving `builtins.trace` or `lib.traceVal*` inside a traversal loop (`map`, `filter`, `mapAttrs`, `foldl'`, etc.) forces eager debug string formatting and $O(n)$ stderr I/O on every iteration.

```nix
# Impure / cache-busting remote flake lookup
pkgs = (builtins.getFlake "github:NixOS/nixpkgs").legacyPackages.x86_64-linux;

# Eager O(n) stderr I/O inside a hot loop
builtins.map (x: builtins.trace "visiting ${x}" x) items
```

## Fix

Declare remote flakes as pinned `inputs` in `flake.nix` (or include `?rev=...&narHash=...`), and remove `trace` calls from hot traversal loops.
