# Benchmark 3: Upstream `nixpkgs/lib/types.nix` PERF002 Quadratic AttrSet Merges in Real `lib.evalModules`.
# Discovered directly by `nixperf lint -preset nixos nixpkgs/lib/types.nix`:
#   3a) `types.attrs.merge` (`lib/types.nix:854`): `foldl' (res: def: res // def.value)` -> `mergeAttrsList`
#   3b) `types.attrListWith` `winningOverridePrio` (`lib/types.nix:1242`): `foldl' (... // ...)` -> `groupBy` + `mapAttrs`
{ nixpkgs ? <nixpkgs> }:
let
  lib = import (nixpkgs + "/lib");
  inherit (builtins)
    attrNames
    concatMap
    foldl'
    groupBy
    head
    isAttrs
    isList
    length
    map
    mapAttrs
    ;
  inherit (lib)
    filter
    isType
    mergeAttrsList
    mkDefinition
    mkOptionType
    mkOrder
    mkOverride
    sort
    zipAttrsWith
    ;
  inherit (lib.modules)
    defaultOrderPriority
    defaultOverridePriority
    mergeDefinitions
    ;
  inherit (lib.options) showDefs showOption;
  inherit (lib.types) optionDescriptionPhrase;

  # 3a: Exact upstream `lib/types.nix:848-858`
  attrsBaseline = mkOptionType {
    name = "attrs";
    description = "attribute set";
    check = isAttrs;
    merge =
      loc: defs:
      if length defs == 1 then (head defs).value else foldl' (res: def: res // def.value) { } defs;
    emptyValue = {
      value = { };
    };
  };

  # 3a: PERF002-fixed `types.attrs` using O(M log M) `lib.mergeAttrsList`
  attrsOptimized = mkOptionType {
    name = "attrs";
    description = "attribute set";
    check = isAttrs;
    merge =
      loc: defs:
      if length defs == 1 then
        (head defs).value
      else
        mergeAttrsList (map (def: def.value) defs);
    emptyValue = {
      value = { };
    };
  };

  # Helper mirroring `checkDefsForError` from `lib/types.nix`
  checkDefsForError =
    check: loc: defs:
    let
      invalid = filter (def: !(check def.value)) defs;
    in
    if invalid == [ ] then
      null
    else
      {
        message = "Invalid definitions for ${showOption loc}: ${showDefs invalid}";
      };

  # 3b: Parameterized `attrListWith` differing ONLY in `winningOverridePrio` (line 1242 of `lib/types.nix`)
  mkAttrListWith =
    optimized:
    {
      elemType,
      asAttrs ? false,
      mergeAttrValues ? _name: values: values,
    }:
    mkOptionType rec {
      name = "attrListOf";
      description = "attribute list of ${
        optionDescriptionPhrase (class: class == "noun" || class == "composite") elemType
      }";
      descriptionClass = "composite";
      check = {
        __functor = _self: x: isList x || isAttrs x;
        isV2MergeCoherent = true;
      };
      merge = {
        __functor =
          self: loc: defs:
          (self.v2 { inherit loc defs; }).value;
        v2 =
          { loc, defs }:
          let
            peelProperties =
              value:
              let
                type = value._type or null;
              in
              if type == "order" then
                let
                  inner = peelProperties value.content;
                in
                {
                  inherit (inner) value overridePrio;
                  prio = value.priority;
                }
              else if type == "override" then
                let
                  inner = peelProperties value.content;
                in
                {
                  inherit (inner) prio;
                  overridePrio = value.priority;
                  value = mkOverride value.priority inner.value;
                }
              else
                {
                  inherit value;
                  prio = defaultOrderPriority;
                  overridePrio = defaultOverridePriority;
                };

            extractItem =
              file: raw:
              let
                hasOrder = isType "order" raw;
                item = if hasOrder then raw.content else raw;
                key = head (attrNames item);
                peeled = peelProperties item.${key};
              in
              if isAttrs item && length (attrNames item) == 1 then
                peeled
                // {
                  inherit file key;
                  prio = if hasOrder then raw.priority else peeled.prio;
                }
              else
                throw "A definition for option `${showOption loc}' is not of type `${description}'.";

            defToItems =
              def:
              if isList def.value then
                map (extractItem def.file) def.value
              else
                map (
                  key:
                  peelProperties def.value.${key}
                  // {
                    inherit (def) file;
                    inherit key;
                  }
                ) (attrNames def.value);

            allItems = concatMap defToItems defs;

            winningOverridePrio =
              if !optimized then
                # Upstream `lib/types.nix:1242-1252` (O(N^2) `//` inside foldl')
                foldl' (
                  acc: item:
                  let
                    prev = acc.${item.key} or defaultOverridePriority;
                  in
                  if item.overridePrio < prev then
                    acc // { ${item.key} = item.overridePrio; }
                  else
                    acc
                ) { } allItems
              else
                # Optimized O(N log N) via `builtins.groupBy` + `builtins.mapAttrs`
                mapAttrs (
                  _: keyItems:
                  foldl' (p: i: if i.overridePrio < p then i.overridePrio else p) defaultOverridePriority keyItems
                ) (groupBy (item: item.key) allItems);

            items = sort (a: b: a.prio < b.prio) (
              filter (
                item: item.overridePrio == winningOverridePrio.${item.key} or defaultOverridePriority
              ) allItems
            );

            evals = filter (e: e.eval.optionalValue ? value) (
              map (item: {
                inherit (item) key file prio;
                eval = mergeDefinitions (loc ++ [ item.key ]) elemType [
                  {
                    inherit (item) file value;
                  }
                ];
              }) items
            );

            attrListValue = map (e: { ${e.key} = e.eval.optionalValue.value or e.eval.mergedValue; }) evals;
          in
          {
            headError = checkDefsForError check loc defs;
            value = if asAttrs then zipAttrsWith mergeAttrValues attrListValue else attrListValue;
            valueMeta.attrList = map (e: e.eval.checkedAndMerged.valueMeta) evals;
            valueMeta.attrListValue = attrListValue;
            valueMeta.definitions = map (
              e:
              mkDefinition {
                inherit (e) file;
                value = mkOrder e.prio { ${e.key} = e.eval.optionalValue.value or e.eval.mergedValue; };
              }
            ) evals;
          };
      };
    };
in
{
  inherit
    lib
    attrsBaseline
    attrsOptimized
    ;
  attrListWithBaseline = mkAttrListWith false;
  attrListWithOptimized = mkAttrListWith true;
}
