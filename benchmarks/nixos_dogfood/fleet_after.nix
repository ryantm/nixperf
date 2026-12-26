# Benchmark 1 (AFTER): Multi-Host NixOS Fleet sharing a single top-level Nixpkgs fixpoint.
# Eliminates 3 redundant `import nixpkgs` + overlay fixpoint evaluations while producing 100% identical .drv paths.
let
  common = import ./fleet_common.nix { nixpkgs = <nixpkgs>; };
  sharedPkgs = import <nixpkgs> {
    inherit (common) system overlays;
    config = common.nixpkgsConfig;
  };
  mkHost = _name: roleModule:
    (common.evalConfig {
      inherit (common) system;
      pkgs = sharedPkgs;
      modules = [
        common.baseModule
        roleModule
      ];
    }).config.system.build.toplevel.drvPath;
in
builtins.toJSON (builtins.mapAttrs mkHost common.hostModules)
