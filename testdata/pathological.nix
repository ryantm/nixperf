# A realistic pathological Nix expression combining multiple O(n^2) and allocation traps.
let
  items = builtins.genList (i: i) 1200;

  # PERF001: Quadratic list concatenation in foldl'
  doubled = builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [] items;

  # PERF003: Quadratic string concatenation in foldl'
  joined = builtins.foldl' (acc: x: acc + (toString x)) "" items;

  # PERF008: concatLists (map ...)
  expanded = builtins.concatLists (builtins.map (x: [ x (x + 1) ]) doubled);

  # PERF006: length (filter ...) > 0 instead of short-circuiting any
  hasBig = builtins.length (builtins.filter (x: x > 100) expanded) > 0;

  # PERF010: listToAttrs (map ... (attrNames s)) instead of mapAttrs
  baseSet = builtins.listToAttrs (builtins.map (i: { name = "k${toString i}"; value = i; }) (builtins.genList (i: i) 400));
  bumpedSet = builtins.listToAttrs (builtins.map (k: { name = k; value = baseSet.${k} + 1; }) (builtins.attrNames baseSet));

  # PERF009: elem k (attrNames s) instead of hasAttr
  foundKeys = builtins.filter (k: builtins.elem k (builtins.attrNames bumpedSet)) (builtins.genList (i: "k${toString i}") 400);

  # PERF011: length (attrNames s) == 0 instead of s == {}
  isEmpty = builtins.length (builtins.attrNames bumpedSet) == 0;

  # PERF019: unnecessary rec
  summary = rec {
    count = builtins.length expanded;
    joinedLen = builtins.stringLength joined;
    matched = builtins.length foundKeys;
    inherit hasBig isEmpty;
  };
in
summary
