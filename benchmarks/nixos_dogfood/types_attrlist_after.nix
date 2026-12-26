# Benchmark 3b (AFTER): `lib.evalModules` with PERF002-fixed `types.attrListWith` (`groupBy` + `mapAttrs`).
let
  common = import ./types_common.nix { nixpkgs = <nixpkgs>; };
  inherit (common) lib;
  n = 8000;
  eval = lib.evalModules {
    modules = [
      {
        options.rules = lib.mkOption {
          type = common.attrListWithOptimized { elemType = lib.types.str; };
          default = [ ];
        };
      }
      {
        rules = builtins.genList (i: {
          "rule_${toString i}" = lib.mkOrder (10000 + i) "base_${toString i}";
        }) n;
      }
      {
        rules = builtins.genList (i: {
          "rule_${toString i}" =
            if builtins.bitAnd i 1 == 0 then
              lib.mkForce "forced_${toString i}"
            else
              lib.mkOverride 75 "prio75_${toString i}";
        }) n;
      }
    ];
  };
in
builtins.toJSON eval.config.rules
