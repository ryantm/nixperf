# PERF241 — `cross-file-unshared-heavy-module-call` {#perf241}

| Property | Value |
| --- | --- |
| **ID** | `PERF241` |
| **Name** | `cross-file-unshared-heavy-module-call` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fix** | Advisory (manual refactor) |

## Summary

Analyzes the callee AST of repeated parameterized `import ./mod.nix { ... }` calls and flags when the target module's lambda body performs `readFile`, `readDir`, `fromJSON`, `fromTOML`, `importJSON`, `importTOML`, or `listFilesRecursive`.

## Why This Matters

Nix memoizes `import ./mod.nix` ONLY at the file level — it caches the returned lambda value, **not** function application. Every time `import ./mod.nix { ... }` is called with arguments, Nix re-executes the entire lambda body from scratch, repeating JSON/TOML parsing and directory reads at every call site.

## Bad Example

```nix
# a.nix and b.nix both call:
import ./aliases.nix { inherit lib pkgs; }
# where aliases.nix runs `lib.importJSON ./aliases.json` inside its lambda body
```

## Good Example

```nix
# Either hoist static I/O outside the lambda in aliases.nix (so `import` memoizes it):
let data = builtins.fromJSON (builtins.readFile ./aliases.json);
in { lib, pkgs }: ...

# Or evaluate once at the top level and pass the result down via `_module.args` / `specialArgs`.
```

## Suppressing

```nix
# nixperf: ignore[PERF241]
```
