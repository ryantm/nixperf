# Exhaustive Semantic Parity Suite for the 4 nixpkgs/lib/lists.nix Case Studies
#
# Verifies 100% identical outputs between:
#   - baseline (exact nixpkgs/lib/lists.nix implementations)
#   - optimized (drop-in O(N log N) implementations with safe fallback)
#   - upstream (optional live nixpkgs/lib/lists.nix when nixpkgsPath != null)
#
# Run on BOTH evaluators:
#   nix-instantiate --eval --strict --json benchmarks/case_studies/parity.nix --arg nixpkgsPath null
#   iets eval --strict --json --no-cache benchmarks/case_studies/parity.nix --arg nixpkgsPath null
{
  nixpkgsPath ? null,
}:
let
  base = import ./lib_baseline.nix;
  opt = import ./lib_optimized.nix;

  upstream =
    if nixpkgsPath == null then
      null
    else
      let
        lib = import (nixpkgsPath + "/lib/default.nix");
      in
      {
        inherit (lib.lists)
          unique
          allUnique
          intersectLists
          subtractLists
          ;
      };

  # Helpers for synthetic edge-case datasets
  drvA = builtins.derivation {
    name = "case-study-a";
    builder = "/bin/sh";
    system = "x86_64-linux";
  };
  drvB = builtins.derivation {
    name = "case-study-b";
    builder = "/bin/sh";
    system = "x86_64-linux";
  };
  ctxStrA = "${drvA}";
  ctxStrB = "${drvB}";
  plainStrA = builtins.unsafeDiscardStringContext ctxStrA;
  plainStrB = builtins.unsafeDiscardStringContext ctxStrB;

  # Strings > 16 elements to trigger fast path, with duplicates, empty string,
  # special chars, unicode, and non-sorted order.
  largeStrings =
    [
      "z"
      ""
      "a.b"
      "a\"b"
      "λ"
      "foo\nbar"
      "__proto__"
      "z"
      ""
    ]
    ++ builtins.genList (i: "k-${toString (25 - i)}") 25
    ++ [
      "k-10"
      "k-0"
      "λ"
      "k-24"
    ];

  # Strings with context mixed with context-free equivalents (> 16 elements).
  largeCtxStrings =
    [
      ctxStrA
      plainStrB
      ctxStrB
      plainStrA
    ]
    ++ builtins.genList (i: "plain-${toString i}") 20
    ++ [
      plainStrA
      ctxStrB
    ];

  # All-unique large strings (N=60) and large ints (N=60)
  uniqueStrings60 = builtins.genList (i: "u-${toString (59 - i)}") 60;
  uniqueInts60 = builtins.genList (i: 30 - i) 60;

  # Large ints with duplicates, negatives, zero, and 64-bit extremes (> 16 elements)
  largeInts =
    [
      0
      (-1)
      42
      (-9223372036854775807)
      9223372036854775807
      0
      (-1)
    ]
    ++ builtins.genList (i: 20 - i) 25
    ++ [
      5
      42
      (-4)
    ];

  # Int/float cross-type equality cases (> 16 elements so fast-path guards are tested!)
  intsWithFloat = builtins.genList (i: i) 25 ++ [
    1.0
    2.0
    3.5
    0.0
  ];
  floatsAndInts = [
    1.0
    1
    2
    2.0
    3.5
    3.5
  ];

  # Heterogeneous / unhashable datasets (> 16 elements)
  mixedLarge =
    [
      "1"
      1
      true
      false
      null
      ""
      { a = 1; }
      { b = 2; }
      [
        1
        2
      ]
      [ 1 ]
      "1"
      1
      true
      null
      { a = 1; }
      [
        1
        2
      ]
    ]
    ++ builtins.genList (i: {
      id = i;
      nested = [
        i
        (i + 1)
      ];
    }) 15
    ++ [
      {
        id = 3;
        nested = [
          3
          4
        ];
      }
    ];

  attrsetLarge = builtins.genList (i: {
    x = i;
    y = "v${toString i}";
  }) 22 ++ [
    {
      x = 0;
      y = "v0";
    }
    {
      x = 11;
      y = "v11";
    }
  ];

  nestedListLarge = builtins.genList (i: [
    i
    (i * 2)
  ]) 22 ++ [
    [
      0
      0
    ]
    [
      5
      10
    ]
  ];

  # Functions (non-JSON-serializable, so we compare length & boolean checks)
  fn1 = x: x + 1;
  fn2 = x: x + 2;
  fnListSmall = [
    fn1
    fn2
    fn1
  ];
  fnListLarge = [
    fn1
    fn2
  ] ++ builtins.genList (i: x: x + i) 20 ++ [
    fn1
    fn2
  ];

  # String context preservation helper: serialize both plain text AND hasContext bit
  inspectCtxList = map (s: {
    val = builtins.unsafeDiscardStringContext s;
    hasCtx = builtins.hasContext s;
  });

  # Build one named test case evaluating `run impl` on baseline, optimized, (and upstream)
  mkCase =
    name: run:
    let
      b = run base;
      o = run opt;
      u = if upstream == null then b else run upstream;
      eqBaseOpt = b == o;
      eqBaseUp = b == u;
    in
    {
      inherit
        name
        eqBaseOpt
        eqBaseUp
        ;
      pass = eqBaseOpt && eqBaseUp;
      # Include deterministic digest/value for JSON cross-evaluator comparison
      result = o;
    };

  cases = [
    # --- 1. unique ---
    (mkCase "unique_empty" (l: l.unique [ ]))
    (mkCase "unique_singleton_str" (l: l.unique [ "only" ]))
    (mkCase "unique_singleton_empty_str" (l: l.unique [ "" ]))
    (mkCase "unique_singleton_int" (l: l.unique [ 42 ]))
    (mkCase "unique_singleton_null" (l: l.unique [ null ]))
    (mkCase "unique_small_strings_order" (l: l.unique [ "z" "a" "m" "a" "z" "b" "" ]))
    (mkCase "unique_large_strings_fastpath" (l: l.unique largeStrings))
    (mkCase "unique_large_ctx_strings_preserve_ctx" (l: inspectCtxList (l.unique largeCtxStrings)))
    (mkCase "unique_large_ints_fastpath" (l: l.unique largeInts))
    (mkCase "unique_int_float_small" (l: l.unique floatsAndInts))
    (mkCase "unique_int_float_large_fallback" (l: l.unique intsWithFloat))
    (mkCase "unique_bools_nulls" (l: l.unique ([ true false null true false null ] ++ builtins.genList (_: true) 20)))
    (mkCase "unique_attrsets_large" (l: l.unique attrsetLarge))
    (mkCase "unique_nested_lists_large" (l: l.unique nestedListLarge))
    (mkCase "unique_mixed_large" (l: l.unique mixedLarge))
    (mkCase "unique_functions_small" (l: builtins.length (l.unique fnListSmall)))
    (mkCase "unique_functions_large" (l: builtins.length (l.unique fnListLarge)))

    # --- 2. allUnique ---
    (mkCase "allUnique_empty" (l: l.allUnique [ ]))
    (mkCase "allUnique_singleton" (l: l.allUnique [ "a" ]))
    (mkCase "allUnique_small_true" (l: l.allUnique [ "a" "b" "c" "" ]))
    (mkCase "allUnique_small_false" (l: l.allUnique [ "a" "b" "a" ]))
    (mkCase "allUnique_large_strings_true" (l: l.allUnique uniqueStrings60))
    (mkCase "allUnique_large_strings_false" (l: l.allUnique largeStrings))
    (mkCase "allUnique_large_ctx_strings_false" (l: l.allUnique largeCtxStrings))
    (mkCase "allUnique_large_ctx_strings_true" (l: l.allUnique ([ ctxStrA ctxStrB ] ++ builtins.genList (i: "p-${toString i}") 20)))
    (mkCase "allUnique_large_ints_true" (l: l.allUnique uniqueInts60))
    (mkCase "allUnique_large_ints_false" (l: l.allUnique largeInts))
    (mkCase "allUnique_int_float_false" (l: l.allUnique intsWithFloat))
    (mkCase "allUnique_attrsets_false" (l: l.allUnique attrsetLarge))
    (mkCase "allUnique_nested_lists_false" (l: l.allUnique nestedListLarge))
    (mkCase "allUnique_mixed_false" (l: l.allUnique mixedLarge))
    (mkCase "allUnique_functions_false" (l: l.allUnique fnListLarge))

    # --- 3. subtractLists ---
    (mkCase "subtractLists_both_empty" (l: l.subtractLists [ ] [ ]))
    (mkCase "subtractLists_empty_e" (l: l.subtractLists [ ] [ "a" "b" "a" ]))
    (mkCase "subtractLists_empty_list" (l: l.subtractLists [ "a" "b" ] [ ]))
    (mkCase "subtractLists_lazy_e_on_empty_list" (l: l.subtractLists (throw "must not force e") [ ]))
    (mkCase "subtractLists_small_dups_order" (l: l.subtractLists [ "b" "x" ] [ "a" "b" "a" "c" "b" "d" ]))
    (mkCase "subtractLists_large_strings_fastpath" (
      l:
      l.subtractLists
        ([ "" "z" "λ" ] ++ builtins.genList (i: "k-${toString (i * 2)}") 20)
        largeStrings
    ))
    (mkCase "subtractLists_large_strings_with_ctx" (
      l:
      inspectCtxList (
        l.subtractLists
          ([ plainStrA ] ++ builtins.genList (i: "plain-${toString (i * 2)}") 20)
          largeCtxStrings
      )
    ))
    (mkCase "subtractLists_string_e_heterogeneous_list" (
      l:
      l.subtractLists
        ([ "1" "" ] ++ builtins.genList (i: "s-${toString i}") 20)
        mixedLarge
    ))
    (mkCase "subtractLists_large_ints_fastpath" (
      l:
      l.subtractLists
        ([ (-1) 0 42 ] ++ builtins.genList (i: i * 2) 20)
        largeInts
    ))
    (mkCase "subtractLists_int_e_with_floats_in_list" (
      l:
      l.subtractLists
        (builtins.genList (i: i) 20)
        ([ 1.0 2.0 3.5 19.0 25.0 "1" null { a = 1; } ] ++ builtins.genList (i: i) 15)
    ))
    (mkCase "subtractLists_attrsets_fallback" (
      l:
      l.subtractLists
        (builtins.genList (i: { x = i * 2; y = "v${toString (i * 2)}"; }) 15)
        attrsetLarge
    ))
    (mkCase "subtractLists_mixed_e_fallback" (l: l.subtractLists mixedLarge (mixedLarge ++ [ "extra" 999 ])))
    (mkCase "subtractLists_functions_fallback" (l: builtins.length (l.subtractLists [ fn1 ] fnListLarge)))

    # --- 4. intersectLists ---
    (mkCase "intersectLists_both_empty" (l: l.intersectLists [ ] [ ]))
    (mkCase "intersectLists_empty_e" (l: l.intersectLists [ ] [ "a" "b" ]))
    (mkCase "intersectLists_empty_list" (l: l.intersectLists [ "a" "b" ] [ ]))
    (mkCase "intersectLists_lazy_e_on_empty_list" (l: l.intersectLists (throw "must not force e") [ ]))
    (mkCase "intersectLists_small_dups_order" (l: l.intersectLists [ "a" "b" ] [ "b" "a" "b" "c" "a" ]))
    (mkCase "intersectLists_large_strings_fastpath" (
      l:
      l.intersectLists
        ([ "" "z" "λ" ] ++ builtins.genList (i: "k-${toString (i * 2)}") 20)
        largeStrings
    ))
    (mkCase "intersectLists_large_strings_with_ctx" (
      l:
      inspectCtxList (
        l.intersectLists
          ([ plainStrA plainStrB ] ++ builtins.genList (i: "plain-${toString (i * 2)}") 20)
          largeCtxStrings
      )
    ))
    (mkCase "intersectLists_string_e_heterogeneous_list" (
      l:
      l.intersectLists
        ([ "1" "" ] ++ builtins.genList (i: "s-${toString i}") 20)
        mixedLarge
    ))
    (mkCase "intersectLists_large_ints_fastpath" (
      l:
      l.intersectLists
        ([ (-1) 0 42 ] ++ builtins.genList (i: i * 2) 20)
        largeInts
    ))
    (mkCase "intersectLists_int_e_with_floats_in_list" (
      l:
      l.intersectLists
        (builtins.genList (i: i) 20)
        ([ 1.0 2.0 3.5 19.0 25.0 "1" null { a = 1; } ] ++ builtins.genList (i: i) 15)
    ))
    (mkCase "intersectLists_attrsets_fallback" (
      l:
      l.intersectLists
        (builtins.genList (i: { x = i * 2; y = "v${toString (i * 2)}"; }) 15)
        attrsetLarge
    ))
    (mkCase "intersectLists_mixed_e_fallback" (l: l.intersectLists mixedLarge (mixedLarge ++ [ "extra" 999 ])))
    (mkCase "intersectLists_functions_fallback" (l: builtins.length (l.intersectLists [ fn1 ] fnListLarge)))
  ];

  failed = builtins.filter (c: !c.pass) cases;
in
{
  total = builtins.length cases;
  passed = builtins.length cases - builtins.length failed;
  failed_names = map (c: c.name) failed;
  all_passed = failed == [ ];
  checked_upstream = upstream != null;
  cases = map (c: {
    inherit (c) name pass result;
  }) cases;
}
