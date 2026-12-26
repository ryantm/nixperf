# Benchmark 3a (BEFORE): `lib.evalModules` with upstream `types.attrs.merge` (`lib/types.nix:854`).
# Uses `mkMerge` of N=8000 single-key definitions so `types.attrs.merge` receives 8000 defs directly.
let
  common = import ./types_common.nix { nixpkgs = <nixpkgs>; };
  inherit (common) lib;
  n = 8000;
  eval = lib.evalModules {
    modules = [
      {
        options.settings = lib.mkOption {
          type = common.attrsBaseline;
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
