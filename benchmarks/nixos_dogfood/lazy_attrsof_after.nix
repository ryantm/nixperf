# Benchmark 2 (AFTER): Lazy `lib.types.lazyAttrsOf` on the exact same 216-entry fleet command registry.
# One-word change skips evaluating the 214 unused entries while producing the 100% identical .drvPath.
let
  common = import ./lazy_attrsof_common.nix { nixpkgs = <nixpkgs>; };
in
(common.evalConfig {
  inherit (common) system;
  pkgs = common.sharedPkgs;
  modules = [
    common.baseModule
    (common.mkCatalogModule common.lib.types.lazyAttrsOf)
  ];
}).config.system.build.toplevel.drvPath
