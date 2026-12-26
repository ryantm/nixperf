# Benchmark harness for Case Study 4: lib.lists.intersectLists (nixpkgs/lib/lists.nix:2082)
#
# Usage:
#   nix-instantiate --eval --strict --json benchmarks/case_studies/intersect_lists.nix --argstr variant baseline --arg n 1000
#   iets eval --strict --json --no-cache benchmarks/case_studies/intersect_lists.nix --argstr variant optimized --arg n 1000
{
  variant ? "baseline",
  n ? 1000,
  mode ? "strings",
  batch ? 500,
}:
let
  impl =
    if variant == "baseline" then
      (import ./lib_baseline.nix).intersectLists
    else if variant == "optimized" then
      (import ./lib_optimized.nix).intersectLists
    else
      throw "unknown variant: ${variant}";

  # 50% overlap: intersect even-indexed items with 0..n-1.
  mkStringsE = k: builtins.genList (i: "pkg-${toString (i * 2)}") k;
  mkStringsL = k: builtins.genList (i: "pkg-${toString i}") k;

  mkIntsE = k: builtins.genList (i: i * 2) k;
  mkIntsL = k: builtins.genList (i: i) k;
in
if mode == "strings" then
  builtins.length (impl (mkStringsE n) (mkStringsL n))
else if mode == "ints" then
  builtins.length (impl (mkIntsE n) (mkIntsL n))
else if mode == "small_batch" then
  let
    e = mkStringsE n;
    l = mkStringsL n;
  in
  builtins.foldl' (acc: _: acc + builtins.length (impl e l)) 0 (builtins.genList (i: i) batch)
else
  throw "unknown mode: ${mode}"
