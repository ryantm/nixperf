# Benchmark harness for Case Study 2: lib.lists.allUnique (nixpkgs/lib/lists.nix:2048)
#
# Usage:
#   nix-instantiate --eval --strict --json benchmarks/case_studies/all_unique.nix --argstr variant baseline --arg n 1000
#   iets eval --strict --json --no-cache benchmarks/case_studies/all_unique.nix --argstr variant optimized --arg n 1000
{
  variant ? "baseline",
  n ? 1000,
  mode ? "strings",
  batch ? 500,
}:
let
  impl =
    if variant == "baseline" then
      (import ./lib_baseline.nix).allUnique
    else if variant == "optimized" then
      (import ./lib_optimized.nix).allUnique
    else
      throw "unknown variant: ${variant}";

  # All-unique input is the realistic worst case for allUnique (must verify every element).
  mkStrings = k: builtins.genList (i: "opt-${toString i}") k;
  mkInts = k: builtins.genList (i: i) k;
in
if mode == "strings" then
  impl (mkStrings n)
else if mode == "ints" then
  impl (mkInts n)
else if mode == "small_batch" then
  let
    xs = mkStrings n;
  in
  builtins.foldl' (acc: _: acc + (if impl xs then 1 else 0)) 0 (builtins.genList (i: i) batch)
else
  throw "unknown mode: ${mode}"
