# Benchmark 2 (BEFORE): Strict `lib.types.attrsOf` on a 216-entry fleet command registry.
# `types.attrsOf`'s `filterAttrs` evaluates `value ? _type` on EVERY key in the attrset,
# forcing `derivationStrict` across all 214 unused derivations (including pandoc, rustc, ffmpeg, grafana, clang).
let
  common = import ./lazy_attrsof_common.nix { nixpkgs = <nixpkgs>; };
in
(common.evalConfig {
  inherit (common) system;
  pkgs = common.sharedPkgs;
  modules = [
    common.baseModule
    (common.mkCatalogModule common.lib.types.attrsOf)
  ];
}).config.system.build.toplevel.drvPath
