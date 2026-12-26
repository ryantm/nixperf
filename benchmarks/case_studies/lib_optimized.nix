# Drop-in semantically equivalent optimizations for nixpkgs/lib/lists.nix
# bottlenecks: unique, allUnique, intersectLists, and subtractLists.
#
# Guarantees:
# - 100% identical outputs (first-occurrence ordering, duplicates, string context,
#   int/float cross-type equality 1 == 1.0, pointer-equal functions in lists,
#   attrsets, nested lists, mixed/heterogeneous types).
# - Small-N threshold guards guarantee zero overhead regression on tiny lists.
let
  inherit (builtins)
    all
    attrNames
    elem
    elemAt
    filter
    foldl'
    genList
    groupBy
    hasAttr
    isFloat
    isInt
    isString
    length
    listToAttrs
    toString
    unsafeDiscardStringContext
    ;

  uniqueFallback = foldl' (acc: e: if elem e acc then acc else acc ++ [ e ]) [ ];

  # Order-preserving O(N log N) deduplication using listToAttrs first-wins semantics.
  uniqueByKey =
    keyFn: list:
    let
      n = length list;
      keys = map keyFn list;
      firstIdx = listToAttrs (
        genList (i: {
          name = elemAt keys i;
          value = i;
        }) n
      );
    in
    map (elemAt list) (filter (i: firstIdx.${elemAt keys i} == i) (genList (i: i) n));
in
{
  # O(N log N) for all-string (including strings with context) and all-int lists
  # above the small-N threshold; exact O(N^2) fallback for small or heterogeneous lists.
  unique =
    list:
    let
      n = length list;
    in
    if n <= 16 then
      uniqueFallback list
    else if all isString list then
      uniqueByKey unsafeDiscardStringContext list
    else if all isInt list then
      uniqueByKey toString list
    else
      uniqueFallback list;

  # O(N log N) single-primop check via groupBy for all-string and all-int lists;
  # avoids building an order-preserving output list altogether.
  allUnique =
    list:
    let
      n = length list;
    in
    if n <= 16 then
      length (uniqueFallback list) == n
    else if all isString list then
      length (attrNames (groupBy unsafeDiscardStringContext list)) == n
    else if all isInt list then
      length (attrNames (groupBy toString list)) == n
    else
      length (uniqueFallback list) == n;

  # O((N + M) log M) when `e` is all-string or all-int and N*M > 128.
  # Preserves laziness in `e` when `list == []`, preserves duplicates and order
  # of `list`, preserves string context, and safely handles `int == float` (1 == 1.0)
  # and arbitrary heterogeneous elements in `list`.
  intersectLists =
    e: list:
    let
      nl = length list;
    in
    if nl == 0 then
      [ ]
    else
      let
        ne = length e;
      in
      if ne == 0 then
        [ ]
      else if ne * nl <= 128 then
        filter (x: elem x e) list
      else if all isString e then
        let
          eSet = groupBy unsafeDiscardStringContext e;
        in
        filter (x: isString x && hasAttr (unsafeDiscardStringContext x) eSet) list
      else if all isInt e then
        let
          eSet = groupBy toString e;
        in
        filter (
          x:
          if isInt x then
            hasAttr (toString x) eSet
          else if isFloat x then
            elem x e
          else
            false
        ) list
      else
        filter (x: elem x e) list;

  # O((N + M) log M) symmetric counterpart to intersectLists.
  subtractLists =
    e: list:
    let
      nl = length list;
    in
    if nl == 0 then
      [ ]
    else
      let
        ne = length e;
      in
      if ne == 0 then
        list
      else if ne * nl <= 128 then
        filter (x: !(elem x e)) list
      else if all isString e then
        let
          eSet = groupBy unsafeDiscardStringContext e;
        in
        filter (x: !(isString x && hasAttr (unsafeDiscardStringContext x) eSet)) list
      else if all isInt e then
        let
          eSet = groupBy toString e;
        in
        filter (
          x:
          if isInt x then
            !(hasAttr (toString x) eSet)
          else if isFloat x then
            !(elem x e)
          else
            true
        ) list
      else
        filter (x: !(elem x e)) list;
}
