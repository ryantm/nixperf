# Exact upstream implementations from nixpkgs/lib/lists.nix (commit 86b04f8a1624)
# Lines 1981 (unique), 2048 (allUnique), 2082 (intersectLists), 2116 (subtractLists).
let
  inherit (builtins)
    elem
    filter
    foldl'
    length
    ;
in
rec {
  # nixpkgs/lib/lists.nix:1981 — O(N^2) time and O(N^2) list allocation
  unique = foldl' (acc: e: if elem e acc then acc else acc ++ [ e ]) [ ];

  # nixpkgs/lib/lists.nix:2048 — O(N^2) via unique
  allUnique = list: (length (unique list) == length list);

  # nixpkgs/lib/lists.nix:2082 — O(N*M) nested linear scan via elem
  intersectLists = e: filter (x: elem x e);

  # nixpkgs/lib/lists.nix:2116 — O(N*M) nested linear scan via elem
  subtractLists = e: filter (x: !(elem x e));
}
