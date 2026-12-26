# Benchmark harness for Case Study 1: lib.lists.unique (nixpkgs/lib/lists.nix:1981)
#
# Usage:
#   nix-instantiate --eval --strict --json benchmarks/case_studies/unique.nix --argstr variant baseline --arg n 1000
#   iets eval --strict --json --no-cache benchmarks/case_studies/unique.nix --argstr variant optimized --arg n 1000
{
  variant ? "baseline",
  n ? 1000,
  mode ? "strings",
  batch ? 500,
}:
let
  impl =
    if variant == "baseline" then
      (import ./lib_baseline.nix).unique
    else if variant == "optimized" then
      (import ./lib_optimized.nix).unique
    else
      throw "unknown variant: ${variant}";

  # Deterministic list with ~75% unique elements and realistic non-sorted order
  # (every 4th element repeats an earlier element).
  mkStrings =
    k:
    builtins.genList (
      i:
      let
        id = if (i - (i / 4) * 4) == 3 then i / 2 else i;
      in
      "pkg-${toString id}"
    ) k;

  mkInts =
    k:
    builtins.genList (
      i: if (i - (i / 4) * 4) == 3 then i / 2 else i
    ) k;
in
if mode == "strings" then
  builtins.length (impl (mkStrings n))
else if mode == "ints" then
  builtins.length (impl (mkInts n))
else if mode == "small_batch" then
  let
    xs = mkStrings n;
  in
  builtins.foldl' (acc: _: acc + builtins.length (impl xs)) 0 (builtins.genList (i: i) batch)
else
  throw "unknown mode: ${mode}"
