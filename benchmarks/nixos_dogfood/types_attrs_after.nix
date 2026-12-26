# Benchmark 3a (AFTER): `lib.evalModules` with PERF002-fixed `types.attrs.merge` (`lib.mergeAttrsList`).
let
  common = import ./types_common.nix { nixpkgs = <nixpkgs>; };
  inherit (common) lib;
  n = 8000;
  eval = lib.evalModules {
    modules = [
      {
        options.settings = lib.mkOption {
          type = common.attrsOptimized;
          default = { };
        };
        config.settings = lib.mkMerge (
          builtins.genList (i: {
            "key_${toString i}" = "val_${toString i}";
            "shared_${toString (builtins.bitAnd i 15)}" = i;
          }) n
        );
      }
    ];
  };
in
builtins.toJSON eval.config.settings
