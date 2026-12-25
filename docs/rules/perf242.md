# PERF242 — `nixos-module-eager-top-level-io` {#perf242}

| Property | Value |
| --- | --- |
| **ID** | `PERF242` |
| **Name** | `nixos-module-eager-top-level-io` |
| **Severity** | `warning` |
| **Category** | `io` |
| **Auto-fix** | Advisory (manual refactor) |

## Summary

Detects NixOS modules with guarded `config = lib.mkIf ...` whose top-level `let` binding performs eager filesystem/JSON/TOML I/O (`readDir`, `listFilesRecursive`, `importJSON`, `importTOML`, or `fromJSON (readFile ...)`) and is referenced inside unconditional top-level `imports`.

## Why This Matters

NixOS `evalModules` must evaluate every module's `imports` list eagerly during module-graph discovery, *before* inspecting `config` or `mkIf` guards. Referencing directory scans or parsed JSON/TOML files from top-level `imports` forces that I/O on every single NixOS evaluation even when the module's `enable` option is `false`.

## Bad Example

```nix
{ config, lib, ... }:
let
  files = builtins.readDir ./submodules;
in
{
  imports = map (f: ./submodules + "/${f}") (builtins.attrNames files);
  options.myService.enable = lib.mkEnableOption "myService";
  config = lib.mkIf config.myService.enable { };
}
```

## Good Example

```nix
{ config, lib, ... }:
{
  imports = [ ./submodules/a.nix ./submodules/b.nix ];
  options.myService.enable = lib.mkEnableOption "myService";
  config = lib.mkIf config.myService.enable { };
}
```

## Suppressing

```nix
# nixperf: ignore[PERF242]
```
