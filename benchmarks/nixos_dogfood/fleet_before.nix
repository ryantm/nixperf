# Benchmark 1 (BEFORE): Multi-Host NixOS Fleet with per-host nixpkgs fixpoint + module overlays.
# Mirrors the default flake pattern where each nixosSystem sets `nixpkgs.overlays` inside modules.
let
  common = import ./fleet_common.nix { nixpkgs = <nixpkgs>; };
  mkHost = _name: roleModule:
    (common.evalConfig {
      inherit (common) system;
      modules = [
        {
          nixpkgs.config = common.nixpkgsConfig;
          nixpkgs.overlays = common.overlays;
        }
        common.baseModule
        roleModule
      ];
    }).config.system.build.toplevel.drvPath;
in
builtins.toJSON (builtins.mapAttrs mkHost common.hostModules)
