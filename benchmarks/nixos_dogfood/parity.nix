# Strict Semantic & Derivation Parity Suite for `benchmarks/nixos_dogfood/`.
# Verifies:
#   1. Exact `.drv` store path parity for Benchmark 1 (4-host NixOS fleet)
#   2. Exact `.drv` store path parity for Benchmark 2 (`types.attrsOf` vs `types.lazyAttrsOf` full NixOS config)
#   3. Exact evaluated `evalModules` config JSON parity across 19 edge cases + full N=8000 benchmark sizes
#      for Benchmark 3a (`types.attrs`) and 3b (`types.attrListWith`) against BOTH baseline AND live upstream `nixpkgs/lib/types.nix`!
let
  common = import ./types_common.nix { nixpkgs = <nixpkgs>; };
  inherit (common) lib;

  evalWith = type: modules:
    (lib.evalModules {
      modules = [ { options.x = lib.mkOption { inherit type; }; } ] ++ modules;
    }).config.x;

  # Benchmark 1: 4-host NixOS fleet .drv paths
  fleetBefore = builtins.fromJSON (builtins.unsafeDiscardStringContext (import ./fleet_before.nix));
  fleetAfter = builtins.fromJSON (builtins.unsafeDiscardStringContext (import ./fleet_after.nix));

  # Benchmark 2: Full NixOS `attrsOf` vs `lazyAttrsOf` .drv path
  lazyBefore = import ./lazy_attrsof_before.nix;
  lazyAfter = import ./lazy_attrsof_after.nix;

  # Benchmark 3a: `types.attrs` edge cases vs upstream `lib.types.attrs`
  attrsCases = {
    empty = [ { x = { }; } ];
    single = [ { x = { a = 1; b = "two"; }; } ];
    multi_disjoint = [ { x = { a = 1; }; } { x = { b = 2; }; } { x = { c = 3; }; } ];
    later_wins = [ { x = { a = 1; b = 2; }; } { x = { a = 10; c = 3; }; } { x = { a = 100; }; } ];
    nested_no_deep_merge = [ { x = { s = { a = 1; }; }; } { x = { s = { b = 2; }; }; } ];
    special_keys = [
      { x = { "" = 1; "a.b" = 2; "__proto__" = 3; }; }
      { x = { "a.b" = 20; "λ" = 4; }; }
    ];
    many_defs = builtins.genList (i: {
      x = { "k${toString i}" = i; "dup" = i; };
    }) 40;
  };

  attrsChecks = builtins.mapAttrs (
    _name: mods:
    let
      u = evalWith lib.types.attrs mods;
      b = evalWith common.attrsBaseline mods;
      o = evalWith common.attrsOptimized mods;
    in
    {
      pass = (b == o) && (o == u);
      value = o;
    }
  ) attrsCases;

  # Benchmark 3b: `types.attrListWith` edge cases vs upstream `lib.types.attrListWith`
  mkAttrListCases = {
    empty_list = [ { x = [ ]; } ];
    empty_attrs = [ { x = { }; } ];
    single_list = [ { x = [ { a = "one"; } ]; } ];
    single_attrs = [ { x = { a = "one"; b = "two"; }; } ];
    order_sorting = [
      { x = [ (lib.mkOrder 200 { b = "second"; }) (lib.mkOrder 50 { a = "first"; }) { c = "default"; } ]; }
    ];
    mkForce_wins = [
      { x = [ { a = "normal"; } { b = "keep"; } ]; }
      { x = [ { a = lib.mkForce "forced"; } ]; }
    ];
    mkOverride_chain = [
      { x = [ { a = "p100"; } ]; }
      { x = [ { a = lib.mkOverride 80 "p80"; } ]; }
      { x = [ { a = lib.mkOverride 60 "p60"; } ]; }
      { x = [ { a = lib.mkOverride 90 "p90"; } ]; }
    ];
    mkOrder_plus_mkOverride_nested = [
      { x = [ { a = lib.mkOrder 10 (lib.mkForce "f1"); } { b = lib.mkForce (lib.mkOrder 5 "f2"); } ]; }
      { x = [ { a = "normal"; } { b = "normal"; } ]; }
    ];
    mkDefault_upstream_behavior = [
      { x = [ { a = lib.mkDefault "d"; } { b = "normal"; } ]; }
      { x = [ { c = lib.mkDefault "d2"; } { c = "override_default"; } ]; }
    ];
    mixed_list_and_attrs = [
      { x = { a = lib.mkOrder 300 "from_attrs"; b = lib.mkForce "forced_attrs"; }; }
      { x = [ (lib.mkOrder 100 { c = "from_list"; }) { b = "normal_list"; } ]; }
    ];
    special_keys_forced = [
      { x = [ { "" = "e1"; } { "a.b" = "d1"; } { "__proto__" = "p1"; } ]; }
      { x = [ { "" = lib.mkForce "e2"; } { "a.b" = lib.mkOverride 40 "d2"; } ]; }
    ];
    many_forced = [
      { x = builtins.genList (i: { "r${toString i}" = lib.mkOrder (500 - i) "v${toString i}"; }) 50; }
      { x = builtins.genList (i: { "r${toString i}" = if builtins.bitAnd i 1 == 0 then lib.mkForce "f${toString i}" else lib.mkOverride 75 "o${toString i}"; }) 50; }
    ];
  };

  attrListChecks = builtins.mapAttrs (
    _name: mods:
    let
      u = evalWith (lib.types.attrListWith { elemType = lib.types.str; }) mods;
      b = evalWith (common.attrListWithBaseline { elemType = lib.types.str; }) mods;
      o = evalWith (common.attrListWithOptimized { elemType = lib.types.str; }) mods;
      uA = evalWith (lib.types.attrListWith { elemType = lib.types.str; asAttrs = true; }) mods;
      bA = evalWith (common.attrListWithBaseline { elemType = lib.types.str; asAttrs = true; }) mods;
      oA = evalWith (common.attrListWithOptimized { elemType = lib.types.str; asAttrs = true; }) mods;
    in
    {
      pass = (b == o) && (o == u) && (bA == oA) && (oA == uA);
      listLen = builtins.length o;
      attrsCount = builtins.length (builtins.attrNames oA);
    }
  ) mkAttrListCases;

  # Benchmark 3a/3b full N=8000 benchmark harness parity
  bench3aBefore = import ./types_attrs_before.nix;
  bench3aAfter = import ./types_attrs_after.nix;
  bench3bBefore = import ./types_attrlist_before.nix;
  bench3bAfter = import ./types_attrlist_after.nix;

  allChecks = [
    { name = "fleet_web_drv"; pass = fleetBefore.web == fleetAfter.web; }
    { name = "fleet_db_drv"; pass = fleetBefore.db == fleetAfter.db; }
    { name = "fleet_proxy_drv"; pass = fleetBefore.proxy == fleetAfter.proxy; }
    { name = "fleet_worker_drv"; pass = fleetBefore.worker == fleetAfter.worker; }
    { name = "lazy_attrsof_toplevel_drv"; pass = lazyBefore == lazyAfter; }
    { name = "types_attrs_n8000"; pass = bench3aBefore == bench3aAfter; }
    { name = "types_attrlist_n8000"; pass = bench3bBefore == bench3bAfter; }
  ]
  ++ map (name: { name = "attrs_${name}"; pass = attrsChecks.${name}.pass; }) (builtins.attrNames attrsChecks)
  ++ map (name: { name = "attrlist_${name}"; pass = attrListChecks.${name}.pass; }) (builtins.attrNames attrListChecks);

  passed = builtins.length (builtins.filter (c: c.pass) allChecks);
  total = builtins.length allChecks;
in
{
  inherit passed total;
  allPassed = passed == total;
  failed = map (c: c.name) (builtins.filter (c: !c.pass) allChecks);
  fleetDrvs = fleetAfter;
  lazyAttrsOfDrv = lazyAfter;
}
