# Benchmark 3b (BEFORE): `lib.evalModules` with upstream `types.attrListWith` (`lib/types.nix:1242`).
# Exercises `winningOverridePrio` when N=8000 ordered keys carry `mkForce` / `mkOverride` priorities.
let
  common = import ./types_common.nix { nixpkgs = <nixpkgs>; };
  inherit (common) lib;
  n = 8000;
  eval = lib.evalModules {
    modules = [
      {
        options.rules = lib.mkOption {
          type = common.attrListWithBaseline { elemType = lib.types.str; };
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
