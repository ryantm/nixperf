package fuzz

import (
	"fmt"
	"math/rand"
	"strings"
)

// GeneratedCase represents a single deterministic, seed-reproducible Nix test case.
type GeneratedCase struct {
	Name      string
	Category  string
	Seed      int64
	Src       string
	NeedsArgs bool // if true, Src is a function `{ lib, ... }: ...` invoked with MiniLibArgs
	AllowErr  bool // if true, expression may legitimately evaluate to a runtime error (e.g. throw), and before/after must match exit status
}

// MiniLibArgs is a pure-Nix, self-contained evaluation fixture matching nixpkgs `lib`
// semantics and providing rich typed test inputs (lists, attrsets, strings, JSON, TOML).
// It is passed to module-style generated expressions `{ lib, xs, ... }: ...` so that
// lint/refactor/superopt analyze only the generated expression and never rewrite the prelude.
const MiniLibArgs = `
let
  lib = rec {
    id = x: x;
    const = x: y: x;
    flip = f: a: b: f b a;
    compose = f: g: x: f (g x);
    pipe = val: fns: builtins.foldl' (acc: f: f acc) val fns;

    optional = cond: elem: if cond then [ elem ] else [ ];
    optionals = cond: elems: if cond then elems else [ ];
    optionalAttrs = cond: as: if cond then as else { };
    optionalString = cond: str: if cond then str else "";
    singleton = x: [ x ];

    head = builtins.head;
    tail = builtins.tail;
    length = builtins.length;
    elem = builtins.elem;
    any = builtins.any;
    all = builtins.all;
    map = builtins.map;
    filter = builtins.filter;
    mapAttrs = builtins.mapAttrs;
    attrNames = builtins.attrNames;
    attrValues = builtins.attrValues;
    hasAttr = builtins.hasAttr;
    concatLists = builtins.concatLists;
    concatMap = builtins.concatMap;
    foldl' = builtins.foldl';
    elemAt = builtins.elemAt;
    listToAttrs = builtins.listToAttrs;
    catAttrs = builtins.catAttrs;
    genList = builtins.genList;
    sort = builtins.sort;
    concatStringsSep = builtins.concatStringsSep;
    concatStrings = builtins.concatStringsSep "";
    fromJSON = builtins.fromJSON;
    fromTOML = builtins.fromTOML;

    reverseList = xs:
      let l = builtins.length xs; in
      builtins.genList (i: builtins.elemAt xs (l - 1 - i)) l;

    unique = xs:
      builtins.foldl' (acc: x: if builtins.elem x acc then acc else acc ++ [ x ]) [ ] xs;

    flatten = x:
      if builtins.isList x then builtins.concatMap flatten x else [ x ];

    mergeAttrsList = list:
      builtins.foldl' (acc: s: acc // s) { } list;

    filterAttrs = pred: set:
      builtins.listToAttrs (builtins.concatMap (name:
        let v = set.${name}; in
        if pred name v then [ { inherit name; value = v; } ] else [ ]
      ) (builtins.attrNames set));

    mapAttrsToList = f: attrs:
      builtins.map (name: f name attrs.${name}) (builtins.attrNames attrs);

    foldl = op: nul: list:
      let
        len = builtins.length list;
        fold' = n: if n == -1 then nul else op (fold' (n - 1)) (builtins.elemAt list n);
      in fold' (len - 1);

    foldr = op: nul: list:
      let
        len = builtins.length list;
        fold' = n: if n == len then nul else op (builtins.elemAt list n) (fold' (n + 1));
      in fold' 0;

    foldlAttrs = f: init: set:
      builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set);

    forEach = xs: f: builtins.map f xs;

    count = pred: list:
      builtins.foldl' (c: x: if pred x then c + 1 else c) 0 list;

    remove = e: list:
      builtins.filter (x: x != e) list;

    range = first: last:
      if first > last then [ ]
      else builtins.genList (n: first + n) (last - first + 1);

    concatMapStrings = f: list: builtins.concatStringsSep "" (builtins.map f list);
    concatMapStringsSep = sep: f: list: builtins.concatStringsSep sep (builtins.map f list);
    replaceString = from: to: s: builtins.replaceStrings [ from ] [ to ] s;

    nameValuePair = name: value: { inherit name value; };

    genAttrs = names: f:
      builtins.listToAttrs (builtins.map (n: { name = n; value = f n; }) names);

    mapAttrs' = f: set:
      builtins.listToAttrs (builtins.map (n: f n set.${n}) (builtins.attrNames set));

    attrByPath = attrPath: default: e:
      let
        go = idx: cur:
          if idx == builtins.length attrPath then cur
          else
            let attr = builtins.elemAt attrPath idx; in
            if builtins.isAttrs cur && builtins.hasAttr attr cur then go (idx + 1) cur.${attr}
            else default;
      in go 0 e;

    hasAttrByPath = attrPath: e:
      let
        go = idx: cur:
          if idx == builtins.length attrPath then true
          else
            let attr = builtins.elemAt attrPath idx; in
            if builtins.isAttrs cur && builtins.hasAttr attr cur then go (idx + 1) cur.${attr}
            else false;
      in go 0 e;

    getAttrFromPath = attrPath: set:
      builtins.foldl' (cur: attr: cur.${attr}) set attrPath;

    setAttrByPath = attrPath: value:
      let
        len = builtins.length attrPath;
        go = idx:
          if idx == len then value
          else { ${builtins.elemAt attrPath idx} = go (idx + 1); };
      in go 0;

    getAttrs = names: attrs:
      genAttrs names (name: attrs.${name});

    overrideExisting = old: new:
      builtins.mapAttrs (name: value: new.${name} or value) old;

    recursiveUpdate = lhs: rhs:
      let
        f = attrPath: builtins.zipAttrsWith (n: values:
          if builtins.length values == 1 then builtins.head values
          else if builtins.all builtins.isAttrs values then f (attrPath ++ [ n ]) values
          else builtins.elemAt values (builtins.length values - 1)
        );
      in f [ ] [ lhs rhs ];

    subtractLists = e: builtins.filter (x: !(builtins.elem x e));
    intersectLists = e: builtins.filter (x: builtins.elem x e);

    findFirst = pred: default: list:
      let found = builtins.filter pred list; in
      if found == [ ] then default else builtins.head found;

    splitString = sep: s:
      builtins.filter builtins.isString (builtins.split (builtins.replaceStrings [ "." "+" "*" "?" "^" "$" "(" ")" "[" "]" "{" "}" "|" "\\" ] [ "\\." "\\+" "\\*" "\\?" "\\^" "\\$" "\\(" "\\)" "\\[" "\\]" "\\{" "\\}" "\\|" "\\\\" ] sep) s);

    toLower = s:
      let
        upper = [ "A" "B" "C" "D" "E" "F" "G" "H" "I" "J" "K" "L" "M" "N" "O" "P" "Q" "R" "S" "T" "U" "V" "W" "X" "Y" "Z" ];
        lower = [ "a" "b" "c" "d" "e" "f" "g" "h" "i" "j" "k" "l" "m" "n" "o" "p" "q" "r" "s" "t" "u" "v" "w" "x" "y" "z" ];
      in builtins.replaceStrings upper lower s;

    toUpper = s:
      let
        upper = [ "A" "B" "C" "D" "E" "F" "G" "H" "I" "J" "K" "L" "M" "N" "O" "P" "Q" "R" "S" "T" "U" "V" "W" "X" "Y" "Z" ];
        lower = [ "a" "b" "c" "d" "e" "f" "g" "h" "i" "j" "k" "l" "m" "n" "o" "p" "q" "r" "s" "t" "u" "v" "w" "x" "y" "z" ];
      in builtins.replaceStrings lower upper s;

    stringToCharacters = s:
      builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s);

    intersperse = sep: list:
      if list == [ ] || builtins.length list == 1 then list
      else builtins.tail (builtins.concatMap (x: [ sep x ]) list);

    concatMapAttrs = f: v:
      builtins.foldl' (acc: k: acc // f k v.${k}) { } (builtins.attrNames v);

    concatMapAttrsStringSep = sep: f: attrs:
      builtins.concatStringsSep sep (mapAttrsToList f attrs);

    foldAttrs = op: nul: list_of_attrs:
      builtins.foldl' (acc: a:
        acc // builtins.mapAttrs (n: v: op v (acc.${n} or nul)) a
      ) { } (reverseList list_of_attrs);

    zipAttrsWith = builtins.zipAttrsWith;

    lists = {
      inherit optional optionals singleton head tail length elem any all concatLists concatMap foldl' elemAt genList reverseList unique flatten foldl foldr forEach count remove range subtractLists intersectLists findFirst intersperse;
    };
    strings = {
      inherit optionalString concatStringsSep concatStrings concatMapStrings concatMapStringsSep replaceString splitString toLower toUpper stringToCharacters concatMapAttrsStringSep;
    };
    attrsets = {
      inherit optionalAttrs mapAttrs attrNames attrValues hasAttr listToAttrs catAttrs mergeAttrsList filterAttrs mapAttrsToList foldlAttrs nameValuePair genAttrs mapAttrs' attrByPath hasAttrByPath getAttrFromPath setAttrByPath getAttrs overrideExisting recursiveUpdate concatMapAttrs foldAttrs zipAttrsWith;
    };
    trivial = {
      inherit id const flip compose pipe;
    };
  };
in {
  inherit lib;
  xs = [ 1 2 3 4 5 ];
  ys = [ 3 4 5 6 ];
  zs = [ 7 8 ];
  nums = [ 1 2 3 4 5 6 ];
  strs = [ "alpha" "beta" "gamma" "delta" ];
  emptyList = [ ];
  emptyAttrs = { };
  attrs = { a = 1; b = 2; c = 3; d = 4; };
  attrs2 = { b = 20; c = 30; e = 50; };
  strAttrs = { alpha = "Hello"; beta = "World"; gamma = "Nix"; };
  nested = [ [ 1 2 ] [ 3 ] [ 4 5 ] ];
  objs = [ { k = 10; v = "a"; } { v = "b"; } { k = 30; v = "c"; } ];
  pairs = [ { name = "x"; value = 1; } { name = "y"; value = 2; } ];
  flag = true;
  flagFalse = false;
  n = 4;
  k = "b";
  strVal = "hello-world";
  jsonStr = "{\"a\":1,\"b\":[2,3],\"c\":\"ok\"}";
  tomlStr = "a = 1\nb = \"hi\"\n";
  csvStr = "one,two,three,four";
  env = { toLower = s: "ENV_LOW:" + s; toUpper = s: "ENV_UP:" + s; extra = 99; };
  items = [ "Foo" "Bar" "Baz" ];
}
`

const stdHeader = "{ lib, xs, ys, zs, nums, strs, emptyList, emptyAttrs, attrs, attrs2, strAttrs, nested, objs, pairs, flag, flagFalse, n, k, strVal, jsonStr, tomlStr, csvStr, env, items, ... }:\n"

// EvalHarnessExpr wraps a Nix source expression so that module-style functions
// (`{ lib, ... }: body`) are applied to MiniLibArgs while closed expressions evaluate directly.
func EvalHarnessExpr(src string, needsArgs bool) string {
	if !needsArgs {
		return src
	}
	return fmt.Sprintf("let __args = (%s); __fn = (%s); in __fn __args", MiniLibArgs, src)
}

// =============================================================================
// 1. Parser Differential Corpus Generator (350+ valid tricky Nix expressions)
// =============================================================================

// GenerateParserCorpus produces a deterministic, seed-reproducible suite of valid Nix
// expressions covering tricky syntax, strings, comments, token boundaries, recursion,
// laziness, and grammar-generated + mutated expressions.
func GenerateParserCorpus(seed int64, total int) []GeneratedCase {
	if total < 320 {
		total = 320
	}
	rng := rand.New(rand.NewSource(seed))
	var cases []GeneratedCase

	add := func(name, cat, src string) {
		cases = append(cases, GeneratedCase{
			Name:     name,
			Category: cat,
			Seed:     seed,
			Src:      src,
		})
	}

	// Curated syntax & token-boundary torture cases
	curated := []struct {
		name, cat, src string
	}{
		// Token boundary traps
		{"tok_paren_minus_int", "token-boundary", "(10)-1"},
		{"tok_paren_minus_ident", "token-boundary", "let x = 5; in (x)-1"},
		{"tok_list_paren_elem", "token-boundary", "[ (1 + 2) (3 - 1) 4 ]"},
		{"tok_lambda_tight_paren", "token-boundary", "(x:(x+1)) 5"},
		{"tok_in_brace_tight", "token-boundary", "let a = 1; in{b=a;}"},
		{"tok_then_else_tight", "token-boundary", "if true then(1+2)else(3+4)"},
		{"tok_if_no_space_paren", "token-boundary", "if(true)then(1)else(2)"},
		{"tok_unary_neg_in_list", "token-boundary", "[ (-1) (-2) (1 - 2) ]"},
		{"tok_unary_bang_tight", "token-boundary", "!false && !(1 == 2)"},
		{"tok_double_bang", "token-boundary", "!!true"},
		{"tok_nested_unary_minus", "token-boundary", "-(-(-5))"},
		{"tok_minus_vs_ident_hyphen", "token-boundary", "let a-b = 10; a = 3; b = 1; in [ a-b (a - b) (a-b - 1) ]"},
		{"tok_select_or_chain", "token-boundary", "let s = { a = { b = 1; }; }; in [ (s.a.b or 9) (s.a.c or 9) (s.x.y or (1 + 2)) ]"},
		{"tok_or_as_attr_name", "token-boundary", "let s = { or = 42; }; in s.or"},
		{"tok_has_attr_dotted", "token-boundary", "let s = { a = { b = { c = 1; }; }; }; in [ (s ? a.b.c) (s ? a.b.d) ]"},
		{"tok_implies_right_assoc", "token-boundary", "false -> false -> false"},
		{"tok_update_right_assoc", "token-boundary", "{ a = 1; } // { a = 2; b = 3; } // { b = 4; }"},
		{"tok_concat_right_assoc", "token-boundary", "[ 1 ] ++ [ 2 ] ++ [ 3 ]"},
		{"tok_prec_mix_arith_cmp", "token-boundary", "1 + 2 * 3 == 7 && 10 - 4 / 2 == 8"},
		{"tok_prec_bang_and_or", "token-boundary", "!false || false && false"},
		{"tok_prec_hasattr_update", "token-boundary", "{ a = 1; } // { b = 2; } ? b"},
		{"tok_app_select_tight", "token-boundary", "let f = x: x + 1; s = { v = 41; }; in f s.v"},
		{"tok_select_dyn_or", "token-boundary", "let s = { a = 1; }; k = \"b\"; in s.${k} or 99"},
		{"tok_let_empty_in", "token-boundary", "let in 42"},

		// Strings, indented strings, antiquotations, escapes
		{"str_escapes_basic", "strings", `"hello\n\t\r\"\\\$world"`},
		{"str_escaped_antiquote", "strings", `"\${not_interp} ${"yes"}"`},
		{"str_nested_antiquote", "strings", `let a = "x"; b = "y"; in "outer ${"mid ${a + b}"} end"`},
		{"str_dollar_no_brace", "strings", `"$foo $$ $1 $"`},
		{"str_indented_basic", "strings", "''\n  line1\n  line2\n''"},
		{"str_indented_escapes", "strings", "''\n  escaped ''${not_interp} '''quote'' ''\\n ''\\t\n''"},
		{"str_indented_interp", "strings", "let x = \"hi\"; in ''\n  prefix ${x} suffix\n  line2\n''"},
		{"str_indented_empty", "strings", "''''"},
		{"str_indented_nested_interp", "strings", "let x = 1; in ''outer ${''inner ${toString x}''}''"},
		{"str_quoted_attr_keys", "strings", `{ "foo-bar" = 1; "a b" = 2; "x\"y" = 3; "${"dyn"}" = 4; }`},

		// Comments
		{"cmt_line_everywhere", "comments", "# header\nlet # after let\n  x = 1; # after val\nin # after in\nx + 2 # trailing"},
		{"cmt_block_everywhere", "comments", "/* start */ let /* mid */ x = /* v */ 10; in /* body */ x /* op */ + /* r */ 5 /* end */"},
		{"cmt_block_multiline", "comments", "/*\n * multi\n * line\n * * / not end\n */\n{ a = 1; }"},
		{"cmt_block_tight_tokens", "comments", "let/*c*/x=1;/*c*/in/*c*/x+2"},
		{"cmt_hash_in_string", "comments", `"# not a comment /* also not */"`},

		// Lambdas & pattern args
		{"lam_simple_nested", "lambdas", "(a: b: c: a + b * c) 1 2 3"},
		{"lam_formals_basic", "lambdas", "({ a, b }: a + b) { a = 1; b = 2; }"},
		{"lam_formals_defaults", "lambdas", "({ a, b ? 10, c ? a + b }: a + b + c) { a = 1; }"},
		{"lam_formals_ellipsis", "lambdas", "({ a, ... }: a) { a = 7; extra = 9; }"},
		{"lam_formals_at_right", "lambdas", "({ a, b ? 2, ... }@args: a + b + (args.extra or 0)) { a = 1; extra = 5; }"},
		{"lam_formals_at_left", "lambdas", "(args@{ a, b ? 2, ... }: a + b + (args.extra or 0)) { a = 1; extra = 5; }"},
		{"lam_formals_empty", "lambdas", "({}: 42) {}"},
		{"lam_formals_ellipsis_only", "lambdas", "({ ... }: 42) { a = 1; }"},
		{"lam_formals_default_complex", "lambdas", "({ a ? (if true then 1 else 2), b ? [ 1 2 ] }: a + builtins.length b) {}"},

		// Let, rec, inherit, with, assert
		{"let_mutual_rec", "bindings", "let a = b + 1; b = 10; in a"},
		{"let_inherit_plain", "bindings", "let x = 1; y = 2; in { inherit x y; }"},
		{"let_inherit_from", "bindings", "let s = { a = 1; b = 2; }; in let inherit (s) a b; in a + b"},
		{"let_inherit_quoted", "bindings", `let s = { "a-b" = 1; "c d" = 2; }; in { inherit (s) "a-b" "c d"; }`},
		{"let_dotted_binding", "bindings", "let a.b.c = 42; in a.b.c"},
		{"rec_self_ref", "bindings", "rec { a = 1; b = a + 2; c = b * 3; }"},
		{"rec_nested_shadow", "bindings", "rec { x = 1; sub = rec { x = 2; y = x + 10; }; z = x + sub.y; }"},
		{"with_basic", "bindings", "with { a = 1; b = 2; }; a + b"},
		{"with_nested", "bindings", "with { a = 1; b = 2; }; with { b = 20; c = 3; }; a + b + c"},
		{"with_shadowed_by_let", "bindings", "let a = 100; in with { a = 1; b = 2; }; a + b"},
		{"assert_basic", "bindings", "assert 1 + 1 == 2; assert true; 42"},
		{"attrset_dotted_merge", "bindings", "{ a.b = 1; a.c = 2; }"},
		{"attrset_dynamic_key", "bindings", `let k = "foo"; in { ${k} = 1; ${"bar"} = 2; }`},

		// Lazy thunks & short-circuiting
		{"lazy_if_false_throw", "laziness", `if false then throw "boom" else 1`},
		{"lazy_if_true_throw", "laziness", `if true then 1 else throw "boom"`},
		{"lazy_and_short_circuit", "laziness", `false && (throw "boom")`},
		{"lazy_or_short_circuit", "laziness", `true || (throw "boom")`},
		{"lazy_implies_short_circuit", "laziness", `false -> (throw "boom")`},
		{"lazy_try_eval_throw", "laziness", `(builtins.tryEval (throw "boom")).success`},
		{"lazy_try_eval_ok", "laziness", `(builtins.tryEval (1 + 2)).value`},
		{"lazy_unused_let_throw", "laziness", `let boom = throw "boom"; in 42`},
		{"lazy_unused_attr_throw", "laziness", `({ ok = 1; bad = throw "boom"; }).ok`},
		{"lazy_empty_list_map", "laziness", `builtins.map (x: throw "boom") [ ]`},
		{"lazy_empty_list_filter", "laziness", `builtins.filter (x: throw "boom") [ ]`},
		{"lazy_empty_list_foldl", "laziness", `builtins.foldl' (acc: x: throw "boom") 0 [ ]`},
		{"lazy_head_ignores_tail", "laziness", `builtins.head [ 1 (throw "boom") ]`},
		{"lazy_length_map_ignores_fn", "laziness", `builtins.length (builtins.map (x: throw "boom") [ 1 2 3 ])`},

		// Floats, paths, null, builtins
		{"lit_floats", "literals", "[ 0.5 .5 1.25 1.0e5 2.5e-2 (-3.14) ]"},
		{"tok_or_as_app_arg", "token-boundary", "let or = 10; f = x: x + 1; in f or"},
		{"tok_select_or_fn_call", "token-boundary", "let f = x: x + 1; s = { a = 2; }; in (s.b or f) 5"},
		{"tok_legacy_let", "bindings", "let { a = 1; body = a + 2; }"},
		{"tok_path_literals", "literals", `builtins.map toString [ ./foo ../bar /tmp/test ]`},
		{"tok_str_indented_tricky", "strings", "''\n  ''$foo ''$${\"bar\"} ''' ''\\n\n''"},
		{"tok_hasattr_quoted_dyn", "token-boundary", `let k = "b"; s = { "a-1" = { b = 1; }; }; in s ? "a-1".${k}`},
		{"tok_attr_inherit_dyn", "bindings", `let s = { "a-b" = 1; }; in { inherit (s) "a-b"; }`},
		{"lit_null_bool", "literals", "[ null true false (null == null) ]"},
		{"builtin_collections", "builtins", "builtins.foldl' (a: b: a + b) 0 (builtins.map (x: x * 2) (builtins.filter (x: x > 1) [ 1 2 3 4 ]))"},
	}

	for _, c := range curated {
		add(c.name, c.cat, c.src)
	}

	// Generate random valid grammar-based expressions + mutations until reaching total.
	g := &exprGen{rng: rng}
	for i := len(cases); i < total; i++ {
		var expr string
		var cat string
		switch i % 6 {
		case 0:
			expr = g.genExpr(0, 3, tyAny)
			cat = "grammar-random"
		case 1:
			expr = g.genLetOrRec(0, 3)
			cat = "grammar-let-rec"
		case 2:
			expr = g.genLambdaApp(0, 3)
			cat = "grammar-lambda"
		case 3:
			expr = g.genStringExpr(0, 2)
			cat = "grammar-string"
		case 4:
			expr = g.genCollectionExpr(0, 3)
			cat = "grammar-collection"
		case 5:
			base := curated[rng.Intn(len(curated))].src
			expr = mutateSyntax(rng, base)
			cat = "mutated-syntax"
		}
		if rng.Intn(3) == 0 {
			expr = injectComments(rng, expr)
		}
		add(fmt.Sprintf("fuzz_parse_%03d", i), cat, expr)
	}

	return cases
}

// =============================================================================
// 2. Lint Auto-Fixer Differential Corpus Generator (250+ targeted + fuzzed cases)
// =============================================================================

// GenerateLintFixCorpus produces 250+ targeted and mutated valid Nix expressions that
// trigger auto-fixable lint rules across all major rule families, including tricky
// token boundaries, shadowing, laziness, comments, and parenthesization contexts.
func GenerateLintFixCorpus(seed int64, total int) []GeneratedCase {
	if total < 240 {
		total = 240
	}
	rng := rand.New(rand.NewSource(seed))
	var cases []GeneratedCase

	addMod := func(name, cat, body string) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       stdHeader + body + "\n",
			NeedsArgs: true,
		})
	}
	addClosed := func(name, cat, src string) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       src + "\n",
			NeedsArgs: false,
		})
	}

	// Targeted bodies covering every major auto-fixable lint rule family!
	patterns := []struct {
		name, rule, body string
	}{
		// Folds: PERF001, PERF002, PERF003, PERF013, PERF028, PERF053, PERF115
		{"perf001_foldl_singleton", "PERF001", `builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [ ] xs`},
		{"perf001_foldl_concat", "PERF001", `builtins.foldl' (acc: x: acc ++ x) [ ] nested`},
		{"perf001_foldr_singleton", "PERF001", `lib.foldr (x: acc: [ (x + 1) ] ++ acc) [ ] xs`},
		{"perf001_foldr_concat", "PERF001", `lib.foldr (x: acc: x ++ acc) [ ] nested`},
		{"perf001_foldl_empty", "PERF001", `builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] emptyList`},
		{"perf002_foldl_update_id", "PERF002", `builtins.foldl' (acc: x: acc // x) { } [ attrs attrs2 ]`},
		{"perf002_foldl_update_fn", "PERF002", `builtins.foldl' (acc: x: acc // { ${x} = builtins.stringLength x; }) { } strs`},
		{"perf003_foldl_str_id", "PERF003", `builtins.foldl' (acc: x: acc + x) "" strs`},
		{"perf003_foldl_str_fn", "PERF003", `builtins.foldl' (acc: x: acc + (x + "!")) "" strs`},
		{"perf003_foldr_str_id", "PERF003", `lib.foldr (x: acc: x + acc) "" strs`},
		{"perf013_foldr_add", "PERF013", `lib.foldr (x: acc: x + acc) 0 nums`},
		{"perf013_foldr_mul", "PERF013", `lib.foldr (x: acc: acc * x) 1 nums`},
		{"perf028_foldl_or", "PERF028", `builtins.foldl' (acc: x: acc || (x > 3)) false xs`},
		{"perf028_foldl_and", "PERF028", `builtins.foldl' (acc: x: acc && (x > 0)) true xs`},
		{"perf053_foldl_removeAttrs", "PERF053", `builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) attrs [ "a" "c" ]`},
		{"perf115_foldl_add_eta", "PERF115", `builtins.foldl' (a: b: a + b) 0 nums`},
		{"perf115_foldl_mul_eta", "PERF115", `builtins.foldl' (a: b: a * b) 1 nums`},

		// Filter/Map/Concat/List rules
		{"perf006_len_filter_gt0", "PERF006", `builtins.length (builtins.filter (x: x > 3) xs) > 0`},
		{"perf006_len_filter_eq0", "PERF006", `builtins.length (builtins.filter (x: x > 10) xs) == 0`},
		{"perf006_len_filter_neq0", "PERF006", `builtins.length (builtins.filter (x: x > 3) xs) != 0`},
		{"perf006_filter_eq_empty", "PERF006", `builtins.filter (x: x > 10) xs == [ ]`},
		{"perf006_filter_neq_empty", "PERF006", `builtins.filter (x: x > 3) xs != [ ]`},
		{"perf006_empty_eq_filter", "PERF006", `[ ] == builtins.filter (x: x > 10) xs`},
		{"perf008_concatLists_map", "PERF008", `builtins.concatLists (builtins.map (x: [ x (x + 1) ]) xs)`},
		{"perf008_lib_concatLists_map", "PERF008", `lib.concatLists (map (x: [ x ]) xs)`},
		{"perf009_elem_attrNames", "PERF009", `builtins.elem "b" (builtins.attrNames attrs)`},
		{"perf009_elem_var_attrNames", "PERF009", `builtins.elem k (builtins.attrNames attrs)`},
		{"perf010_listToAttrs_map_attrNames", "PERF010", `builtins.listToAttrs (builtins.map (name: { inherit name; value = attrs.${name} + 1; }) (builtins.attrNames attrs))`},
		{"perf010_listToAttrs_name_value", "PERF010", `builtins.listToAttrs (builtins.map (k: { name = k; value = attrs.${k} * 2; }) (builtins.attrNames attrs))`},
		{"perf011_attrNames_eq_empty", "PERF011", `builtins.attrNames attrs == [ ]`},
		{"perf011_len_attrNames_eq0", "PERF011", `builtins.length (builtins.attrNames emptyAttrs) == 0`},
		{"perf011_len_attrNames_gt0", "PERF011", `builtins.length (builtins.attrNames attrs) > 0`},
		{"perf012_genList_elemAt", "PERF012", `builtins.genList (i: (builtins.elemAt xs i) * 3) (builtins.length xs)`},
		{"perf019_unnecessary_rec", "PERF019", `rec { x = 1; y = "two"; z = [ 3 4 ]; }`},
		{"perf019_necessary_rec", "PERF019", `rec { x = 1; y = x + 2; }`},
		{"perf023_flatten_map", "PERF023", `lib.flatten (builtins.map (x: [ x (x + 1) ]) xs)`},
		{"perf023_flatten_list_of_lists", "PERF023", `lib.flatten [ [ 1 2 ] [ 3 4 ] ]`},
		{"perf029_map_attrNames_select", "PERF029", `builtins.map (k: attrs.${k}) (builtins.attrNames attrs)`},
		{"perf030_mapAttrsToList_unused_k", "PERF030", `lib.mapAttrsToList (_: v: v * 2) attrs`},
		{"perf030_mapAttrsToList_id_v", "PERF030", `lib.mapAttrsToList (_: v: v) attrs`},
		{"perf030_attrValues_mapAttrs", "PERF030", `builtins.attrValues (builtins.mapAttrs (_: v: v + 10) attrs)`},
		{"perf031_filterAttrs_not_elem", "PERF031", `lib.filterAttrs (k: _: !(builtins.elem k [ "a" "c" ])) attrs`},
		{"perf031_filterAttrs_neq", "PERF031", `lib.filterAttrs (k: _: k != "b") attrs`},
		{"perf032_filterAttrs_hasAttr", "PERF032", `lib.filterAttrs (k: _: builtins.hasAttr k attrs2) attrs`},
		{"perf032_filterAttrs_qmark", "PERF032", `lib.filterAttrs (k: _: attrs2 ? ${k}) attrs`},
		{"perf033_attrNames_filterAttrs", "PERF033", `builtins.attrNames (lib.filterAttrs (k: _: k != "a") attrs)`},
		{"perf033_attrValues_filterAttrs", "PERF033", `builtins.attrValues (lib.filterAttrs (_: v: v > 2) attrs)`},
		{"perf034_mapAttrs_prime_same_name", "PERF034", `lib.mapAttrs' (k: v: lib.nameValuePair k (v + 1)) attrs`},
		{"perf035_genAttrs_attrNames", "PERF035", `lib.genAttrs (builtins.attrNames attrs) (k: attrs.${k} + 10)`},
		{"perf036_any_eq_target", "PERF036", `builtins.any (x: x == 3) xs`},
		{"perf036_any_target_eq", "PERF036", `builtins.any (x: 3 == x) xs`},
		{"perf037_any_map", "PERF037", `builtins.any (x: x > 8) (builtins.map (y: y * 2) xs)`},
		{"perf037_all_map", "PERF037", `builtins.all (x: x > 0) (builtins.map (y: y + 1) xs)`},
		{"perf038_concat_chain", "PERF038", `xs ++ ys ++ zs ++ [ 9 ] ++ [ 10 ]`},
		{"perf039_subtractLists_attrNames", "PERF039", `lib.subtractLists (builtins.attrNames attrs) [ "a" "b" "z" ]`},
		{"perf039_intersectLists_attrNames", "PERF039", `lib.intersectLists (builtins.attrNames attrs) [ "a" "z" "c" ]`},
		{"perf040_map_range", "PERF040", `builtins.map (i: i * i) (lib.range 0 (n - 1))`},
		{"perf041_head_reverseList", "PERF041", `builtins.head (lib.reverseList xs)`},
		{"perf042_concatStrings_intersperse", "PERF042", `lib.concatStrings (lib.intersperse "," strs)`},
		{"perf043_filter_filter", "PERF043", `builtins.filter (x: x < 5) (builtins.filter (x: x > 1) xs)`},
		{"perf045_attrByPath", "PERF045", `lib.attrByPath [ "a" ] 99 attrs`},
		{"perf045_hasAttrByPath", "PERF045", `lib.hasAttrByPath [ "a" ] attrs`},
		{"perf045_getAttrFromPath", "PERF045", `lib.getAttrFromPath [ "b" ] attrs`},
		{"perf045_setAttrByPath", "PERF045", `lib.setAttrByPath [ "x" "y" ] 42`},
		{"perf046_foldlAttrs_unused_k", "PERF046", `lib.foldlAttrs (acc: _: v: acc + v) 0 attrs`},
		{"perf047_concatMapAttrsStringSep_unused_k", "PERF047", `lib.concatMapAttrsStringSep "," (_: v: v) strAttrs`},
		{"perf048_concatMap_singleton", "PERF048", `builtins.concatMap (x: [ (x * 2) ]) xs`},
		{"perf048_concatMap_optional", "PERF048", `builtins.concatMap (x: lib.optional (x > 2) x) xs`},
		{"perf048_concatMap_if_singleton", "PERF048", `builtins.concatMap (x: if x > 2 then [ x ] else [ ]) xs`},
		{"perf049_concatMapStringsSep_id", "PERF049", `lib.concatMapStringsSep "," (x: x) strs`},
		{"perf049_concatMapStrings_id", "PERF049", `lib.concatMapStrings lib.id strs`},
		{"perf050_intersectLists_empty", "PERF050", `lib.intersectLists xs ys != [ ]`},
		{"perf050_subtractLists_empty", "PERF050", `lib.subtractLists xs ys == [ ]`},
		{"perf051_count_eq0", "PERF051", `lib.count (x: x > 10) xs == 0`},
		{"perf051_count_gt0", "PERF051", `lib.count (x: x > 3) xs > 0`},
		{"perf052_reverseList_sort", "PERF052", `lib.reverseList (builtins.sort (a: b: a < b) [ 3 1 4 1 5 ])`},
		{"perf054_unique_attrNames", "PERF054", `lib.unique (builtins.attrNames attrs)`},
		{"perf054_unique_unique", "PERF054", `lib.unique (lib.unique [ 1 2 1 3 ])`},
		{"perf063_any_elem_attrNames", "PERF063", `builtins.any (x: builtins.elem x [ "b" "z" ]) (builtins.attrNames attrs)`},
		{"perf064_lib_remove", "PERF064", `lib.remove 3 xs`},
		{"perf066_overrideExisting", "PERF066", `lib.overrideExisting attrs attrs2`},
		{"perf067_filterAttrs_filterAttrs", "PERF067", `lib.filterAttrs (k: v: v > 1) (lib.filterAttrs (k: v: k != "d") attrs)`},
		{"perf068_optional_in_map", "PERF068", `builtins.concatMap (x: lib.optional (x > 2) (x + 1)) xs`},
		{"perf068_optionalString_in_map", "PERF068", `builtins.map (x: lib.optionalString (x > 2) "ok") xs`},
		{"perf068_optionalAttrs_in_map", "PERF068", `builtins.map (x: lib.optionalAttrs (x > 2) { v = x; }) xs`},
		{"perf069_pipe_empty", "PERF069", `lib.pipe xs [ ]`},
		{"perf069_pipe_single", "PERF069", `lib.pipe xs [ (builtins.map (x: x + 1)) ]`},
		{"perf069_pipe_fusable", "PERF069", `lib.pipe xs [ (builtins.map (x: x + 1)) (builtins.map (x: x * 2)) ]`},
		{"perf073_findFirst_neq_null", "PERF073", `lib.findFirst (x: x > 3) null xs != null`},
		{"perf074_elem_empty", "PERF074", `builtins.elem 3 [ ]`},
		{"perf074_elem_singleton", "PERF074", `builtins.elem n [ 4 ]`},
		{"perf075_filter_notnull_map", "PERF075", `builtins.filter (x: x != null) (builtins.map (x: if x > 2 then x * 10 else null) xs)`},
		{"perf076_map_id", "PERF076", `builtins.map (x: x) xs`},
		{"perf076_attrNames_mapAttrs", "PERF076", `builtins.attrNames (builtins.mapAttrs (k: v: v + 1) attrs)`},
		{"perf076_hasAttr_mapAttrs", "PERF076", `builtins.hasAttr "a" (builtins.mapAttrs (k: v: v + 1) attrs)`},
		{"perf076_len_stringToChars", "PERF076", `builtins.length (lib.stringToCharacters strVal)`},
		{"perf076_toString_lit", "PERF076", `builtins.toString "already-a-string"`},
		{"perf076_replaceStrings_empty", "PERF076", `builtins.replaceStrings [ ] [ ] strVal`},
		{"perf076_concatLists_singleton", "PERF076", `builtins.concatLists [ xs ]`},
		{"perf085_recursiveUpdate_shallow", "PERF085", `lib.recursiveUpdate attrs { a = 10; z = 99; }`},
		{"perf094_eta_map", "PERF094", `builtins.map (x: lib.toLower x) items`},
		{"perf095_inherit_in_loop", "PERF095", `builtins.map (x: let inherit (x) v; in v) objs`},
		{"perf096_chained_update_lits", "PERF096", `{ a = 1; } // { b = 2; } // { c = 3; }`},
		{"perf097_mapAttrsToList_unused_v", "PERF097", `lib.mapAttrsToList (k: _: k + "!") attrs`},
		{"perf097_foldlAttrs_unused_v", "PERF097", `lib.foldlAttrs (acc: k: _: acc + k) "" attrs`},
		{"perf098_forEach", "PERF098", `lib.forEach xs (x: x + 1)`},
		{"perf099_concatStringsSep_small", "PERF099", `builtins.concatStringsSep "-" [ "a" "b" "c" ]`},
		{"perf101_sort_lessThan", "PERF101", `builtins.sort (a: b: a < b) [ 5 2 4 1 3 ]`},
		{"perf102_length_concat", "PERF102", `builtins.length (xs ++ ys)`},
		{"perf102_elem_concat", "PERF102", `builtins.elem 4 (xs ++ ys)`},
		{"perf102_any_concat", "PERF102", `builtins.any (x: x > 5) (xs ++ ys)`},
		{"perf102_all_concat", "PERF102", `builtins.all (x: x > 0) (xs ++ ys)`},
		{"perf103_lib_count", "PERF103", `lib.count (x: x > 2) xs`},
		{"perf106_empty_let", "PERF106", `let in (xs ++ ys)`},
		{"perf113_mapAttrsPrime_filterAttrs", "PERF113", `lib.mapAttrs' (k: v: lib.nameValuePair k (v + 1)) (lib.filterAttrs (_: v: v > 2) attrs)`},
		{"perf114_redundant_guard_optionals", "PERF114", `lib.optionals (xs != [ ]) xs`},
		{"perf114_redundant_guard_optStr", "PERF114", `lib.optionalString (strVal != "") strVal`},
		{"perf114_redundant_guard_optAttrs", "PERF114", `lib.optionalAttrs (attrs != { }) attrs`},
		{"perf117_getAttrs_static", "PERF117", `lib.getAttrs [ "a" "c" ] attrs`},
		{"perf118_foldAttrs", "PERF118", `lib.foldAttrs (item: acc: [ item ] ++ acc) [ ] [ { a = 1; } { a = 2; b = 3; } ]`},
		{"perf119_replaceString", "PERF119", `lib.replaceString "-" "_" strVal`},
		{"perf120_singleton", "PERF120", `lib.singleton (n + 1)`},
		{"perf125_concatMapAttrs_single", "PERF125", `lib.concatMapAttrs (k: v: { ${k} = v + 1; }) attrs`},

		// Additional mined patterns (algebraic, map-map, head-map, length-map, reverse-reverse, etc.)
		{"mined_map_map", "mined", `builtins.map (x: x + 1) (builtins.map (y: y * 2) xs)`},
		{"mined_length_map", "mined", `builtins.length (builtins.map (x: x * 2) xs)`},
		{"mined_length_reverse", "mined", `builtins.length (lib.reverseList xs)`},
		{"mined_reverse_reverse", "mined", `lib.reverseList (lib.reverseList xs)`},
		{"mined_elem_reverse", "mined", `builtins.elem 3 (lib.reverseList xs)`},
		{"mined_elem_unique", "mined", `builtins.elem 3 (lib.unique xs)`},
		{"mined_elem_sort", "mined", `builtins.elem 3 (builtins.sort (a: b: a < b) xs)`},
		{"mined_elem_concatLists", "mined", `builtins.elem 3 (builtins.concatLists nested)`},
		{"mined_elem_concatMap", "mined", `builtins.elem 4 (builtins.concatMap (x: [ x (x + 1) ]) xs)`},
		{"mined_elem_filter", "mined", `builtins.elem 4 (builtins.filter (x: x > 2) xs)`},
		{"mined_elem_map", "mined", `builtins.elem 6 (builtins.map (x: x * 2) xs)`},
		{"mined_map_filter_catAttrs", "mined", `builtins.map (x: x.k) (builtins.filter (x: x ? k) objs)`},
		{"mined_concatMap_catAttrs", "mined", `builtins.concatMap (x: if x ? k then [ x.k ] else [ ]) objs`},
		{"mined_head_map", "mined", `builtins.head (builtins.map (x: x + 10) xs)`},
		{"mined_elemAt_map", "mined", `builtins.elemAt (builtins.map (x: x * 10) xs) 2`},
		{"mined_concat_empty_r", "mined", `xs ++ [ ]`},
		{"mined_concat_empty_l", "mined", `[ ] ++ xs`},
		{"mined_update_empty_r", "mined", `attrs // { }`},
		{"mined_update_empty_l", "mined", `{ } // attrs`},
		{"mined_if_bool_id", "mined", `if flag then true else false`},
		{"mined_if_bool_not", "mined", `if flag then false else true`},
		{"mined_double_not", "mined", `!!flag`},
		{"mined_not_eq", "mined", `!(n == 4)`},
		{"mined_not_neq", "mined", `!(n != 4)`},
		{"mined_and_true", "mined", `flag && true`},
		{"mined_or_false", "mined", `flag || false`},
		{"mined_const_arith", "mined", `1 + 2 * 3 + 4`},
		{"mined_mapAttrs_id", "mined", `builtins.mapAttrs (_: v: v) attrs`},
		{"mined_mapAttrs_mapAttrs", "mined", `builtins.mapAttrs (k: v: v + 1) (builtins.mapAttrs (k: v: v * 2) attrs)`},
		{"mined_concatMapStrings", "mined", `lib.concatMapStrings (s: s + ";") strs`},
		{"mined_concatMapStringsSep", "mined", `lib.concatMapStringsSep "," (s: s + "!") strs`},

		// Module-style edge/laziness/precedence probes where `lib` is a standard formal!
		{"edge_perf040_neg_n", "PERF040", `let negN = -2; in builtins.map (i: i + 1) (lib.range 0 (negN - 1))`},
		{"edge_perf045_attrByPath_nonattr_mid", "PERF045", `lib.attrByPath [ "a" "b" ] 99 { a = 42; }`},
		{"edge_perf045_hasAttrByPath_nonattr_mid", "PERF045", `lib.hasAttrByPath [ "a" "b" ] { a = 42; }`},
		{"edge_perf052_sort_ties_stability", "PERF052", `lib.reverseList (builtins.sort (a: b: a.k < b.k) [ { k = 1; id = 1; } { k = 1; id = 2; } { k = 2; id = 3; } ])`},
		{"edge_perf032_filterAttrs_lazy_empty", "PERF032", `lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) emptyAttrs`},
		{"edge_perf031_filterAttrs_lazy_empty", "PERF031", `lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) emptyAttrs`},
		{"edge_perf066_overrideExisting_lazy_empty", "PERF066", `lib.overrideExisting emptyAttrs (throw "boom")`},
		{"edge_perf117_getAttrs_hyphen_kw", "PERF117", `lib.getAttrs [ "a-b" "if" ] { "a-b" = 1; "if" = 2; c = 3; }`},
		{"edge_perf102_mul_length_prec", "PERF102", `2 * builtins.length (xs ++ ys)`},
		{"edge_perf102_sub_length_prec", "PERF102", `10 - builtins.length (xs ++ ys)`},
	}

	for _, p := range patterns {
		addMod("base_"+p.name, p.rule, p.body)
	}

	// Tricky closed shadowing / laziness / token-boundary cases
	trickyClosed := []struct {
		name, cat, src string
	}{
		{"shadow_map_let", "shadowing", `let map = f: xs: [ 999 ]; in map (x: x) [ 1 2 3 ]`},
		{"shadow_lib_let", "shadowing", `let lib = { singleton = x: [ x x ]; }; in lib.singleton 1`},
		{"shadow_filter_let", "shadowing", `let filter = p: xs: [ 42 ]; in builtins.length (filter (x: x > 0) [ 1 2 ]) > 0`},
		{"shadow_elem_let", "shadowing", `let elem = a: b: false; in elem "a" (builtins.attrNames { a = 1; })`},
		{"shadow_with_map", "shadowing", `with { map = f: xs: [ 77 ]; }; map (x: x) [ 1 2 ]`},
		{"shadow_rec_self_use", "shadowing", `rec { a = 1; b = a + 2; c = 3; }`},
		{"shadow_rec_inherit_self", "shadowing", `let outer = 10; in rec { inherit outer; a = outer + 1; }`},
		{"lazy_empty_fold_throw", "laziness", `builtins.foldl' (acc: x: acc ++ [ (throw "boom") ]) [ ] [ ]`},
		{"lazy_attrNames_throwing_val", "laziness", `builtins.attrNames { a = throw "boom"; } == [ ]`},
		{"lazy_map_throwing_len", "laziness", `builtins.length (builtins.map (x: throw "boom") [ 1 2 ])`},
		{"lazy_hasAttr_throwing_val", "laziness", `builtins.elem "a" (builtins.attrNames { a = throw "boom"; })`},
		{"tok_list_elem_singleton", "token-boundary", `let lib = { singleton = x: [ x ]; }; in [ (lib.singleton 1) 2 ]`},
		{"tok_app_arg_not_eq", "token-boundary", `let id = x: x; in id (!(1 == 2))`},
		{"tok_minus_after_length", "token-boundary", `(builtins.length ([ 1 2 ] ++ [ 3 ]))-1`},
		{"tok_if_tight_then_else", "token-boundary", `if(builtins.length (builtins.filter (x: x > 0) [ 1 2 ]) > 0)then(1)else(2)`},

		// High-signal adversarial probes for lint auto-fix soundness!
		{"probe_perf102_prec_mul_length", "prec-probe", `2 * builtins.length ([ 1 2 ] ++ [ 3 4 5 ])`},
		{"probe_perf102_prec_list_length", "prec-probe", `[ (builtins.length ([ 1 2 ] ++ [ 3 ])) 9 ]`},
		{"probe_perf102_prec_neg_length", "prec-probe", `-(builtins.length ([ 1 2 ] ++ [ 3 ]))`},
		{"probe_perf040_neg_range", "edge-probe", `let lib = { range = a: b: if a > b then [ ] else builtins.genList (i: a + i) (b - a + 1); }; n = -2; in builtins.map (i: i + 1) (lib.range 0 (n - 1))`},
		{"probe_perf045_attrByPath_nonattr_mid", "edge-probe", `let lib = { attrByPath = p: d: e: let go = i: c: if i == builtins.length p then c else let k = builtins.elemAt p i; in if builtins.isAttrs c && builtins.hasAttr k c then go (i + 1) c.${k} else d; in go 0 e; }; s = { a = 42; }; in lib.attrByPath [ "a" "b" ] 99 s`},
		{"probe_perf045_hasAttrByPath_nonattr_mid", "edge-probe", `let lib = { hasAttrByPath = p: e: let go = i: c: if i == builtins.length p then true else let k = builtins.elemAt p i; in if builtins.isAttrs c && builtins.hasAttr k c then go (i + 1) c.${k} else false; in go 0 e; }; s = { a = 42; }; in lib.hasAttrByPath [ "a" "b" ] s`},
		{"probe_perf052_sort_ties_stability", "edge-probe", `let lib = { reverseList = xs: let l = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (l - 1 - i)) l; }; in lib.reverseList (builtins.sort (a: b: a.k < b.k) [ { k = 1; id = 1; } { k = 1; id = 2; } { k = 2; id = 3; } ])`},
		{"probe_perf096_dup_keys", "edge-probe", `{ a = 1; b = 2; } // { a = 10; c = 3; } // { b = 20; }`},
		{"probe_perf096_dotted_overlap", "edge-probe", `{ a.x = 1; } // { a.y = 2; } // { b = 3; }`},
		{"probe_perf099_escapes_in_lit", "edge-probe", `builtins.concatStringsSep "-" [ "a\${b}" "c\"d" "e\\f" ]`},
		{"probe_perf115_foldl_str_plus", "edge-probe", `builtins.foldl' (a: b: a + b) "" [ "x" "y" "z" ]`},
		{"probe_perf117_getAttrs_hyphen_kw", "edge-probe", `let lib = { getAttrs = ns: s: builtins.listToAttrs (builtins.map (n: { name = n; value = s.${n}; }) ns); }; s = { "a-b" = 1; "if" = 2; c = 3; }; in lib.getAttrs [ "a-b" "if" ] s`},
		{"probe_perf032_filterAttrs_lazy_empty", "lazy-probe", `let lib = { filterAttrs = p: s: builtins.listToAttrs (builtins.concatMap (n: if p n s.${n} then [ { name = n; value = s.${n}; } ] else [ ]) (builtins.attrNames s)); }; in lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) { }`},
		{"probe_perf031_filterAttrs_lazy_empty", "lazy-probe", `let lib = { filterAttrs = p: s: builtins.listToAttrs (builtins.concatMap (n: if p n s.${n} then [ { name = n; value = s.${n}; } ] else [ ]) (builtins.attrNames s)); }; in lib.filterAttrs (k: _: !(builtins.elem k (throw "boom"))) { }`},
		{"probe_perf066_overrideExisting_lazy_empty", "lazy-probe", `let lib = { overrideExisting = old: new: builtins.mapAttrs (n: v: new.${n} or v) old; }; in lib.overrideExisting { } (throw "boom")`},
		{"probe_perf074_elem_prec_neg", "prec-probe", `!(builtins.elem 1 [ 2 ])`},
		{"probe_perf094_eta_shadow", "shadowing", `let f = x: x + 1; in builtins.map (x: let f = y: y * 10; in f x) [ 1 2 3 ]`},
		{"probe_perf098_forEach_shadow_lib", "shadowing", `let lib = { forEach = xs: f: [ 99 ]; }; in lib.forEach [ 1 2 ] (x: x + 1)`},
		{"probe_perf043_filter_filter_shadow", "shadowing", `let filter = p: xs: [ 42 ]; in filter (x: x > 1) (filter (x: x < 5) [ 1 2 3 ])`},
		{"probe_perf019_rec_inherit_self", "shadowing", `let x = 1; in rec { x = 2; y = x + 10; }`},
		{"probe_perf019_rec_with_self", "shadowing", `rec { x = { a = 1; }; y = with x; a; }`},
	}
	for _, c := range trickyClosed {
		addClosed(c.name, c.cat, c.src)
	}

	// Mutate patterns into tricky contexts until reaching total.
	contexts := []func(rng *rand.Rand, body string) string{
		// List element context (exposes missing parens!)
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("[ (%s) 1 ]", body)
		},
		// Function application context
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("(r: { res = r; ok = true; }) (%s)", body)
		},
		// Inside let with shadowing vars x, x1, y, v, k, _
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("let x = 999; x1 = 888; y = 777; v = 666; _ = \"outer\"; in (%s)", body)
		},
		// Inside with env;
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("with env; (%s)", body)
		},
		// Tight whitespace & comments
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("let/*c*/res=(%s);in{inherit res;t=if(flag)then(res)else(res);}", body)
		},
		// Inside rec attrset
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("rec { a = %s; b = a; }", body)
		},
		// Combined two patterns in one attrset (tests multi-edit / convergence!)
		func(rng *rand.Rand, body string) string {
			other := patterns[rng.Intn(len(patterns))].body
			return fmt.Sprintf("{ first = %s;\n  # comment between\n  second = %s; }", body, other)
		},
		// Guarded by lazy branch
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("if flagFalse then throw \"boom\" else (%s)", body)
		},
		// Inside lambda applied immediately
		func(rng *rand.Rand, body string) string {
			return fmt.Sprintf("(p: { inherit p; out = %s; }) 42", body)
		},
		// Tightened token boundaries + comment injection
		func(rng *rand.Rand, body string) string {
			return injectComments(rng, fmt.Sprintf("let r=(%s);in[r]", body))
		},
	}

	for i := len(cases); i < total; i++ {
		p := patterns[rng.Intn(len(patterns))]
		ctxFn := contexts[rng.Intn(len(contexts))]
		body := ctxFn(rng, p.body)
		addMod(fmt.Sprintf("fuzz_lint_%03d_%s", i, p.rule), p.rule+"-mut", body)
	}

	return cases
}

// =============================================================================
// 3. Structural Refactorer Corpus Generator (180+ PERF112/PERF228/PERF229 cases)
// =============================================================================

// GenerateRefactorCorpus produces 180+ valid Nix expressions targeting refactor.RefactorSource
// (PERF112 hoist-lib, PERF228 hoist-invariant, PERF229 consolidate-parse) with shadowing,
// with, rec, comments, token boundaries, empty lists, and nested loops.
func GenerateRefactorCorpus(seed int64, total int) []GeneratedCase {
	if total < 170 {
		total = 170
	}
	rng := rand.New(rand.NewSource(seed))
	var cases []GeneratedCase

	addMod := func(name, cat, body string) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       stdHeader + body + "\n",
			NeedsArgs: true,
		})
	}
	addClosed := func(name, cat, src string) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       src + "\n",
			NeedsArgs: false,
		})
	}

	// Curated tricky PERF112, PERF228, PERF229 cases
	curatedMod := []struct {
		name, cat, body string
	}{
		// PERF112: repeated lib.* inside callbacks
		{"p112_basic_two_fns", "PERF112", `builtins.map (x: lib.toLower x + "-" + lib.toUpper x) items`},
		{"p112_submod_strings", "PERF112", `builtins.map (x: lib.strings.toLower x + lib.strings.toUpper x) items`},
		{"p112_nested_map", "PERF112", `builtins.map (x: builtins.map (y: lib.toLower y + lib.toUpper x) items) items`},
		{"p112_inside_let", "PERF112", `let prefix = "p:"; in builtins.map (x: prefix + lib.toLower x + lib.toUpper x) items`},
		{"p112_inside_list_elem", "PERF112", `[ (builtins.map (x: lib.toLower x + lib.toUpper x) items) [ "end" ] ]`},
		{"p112_inside_app_arg", "PERF112", `builtins.length (builtins.map (x: lib.toLower x + lib.toUpper x) items)`},
		{"p112_tight_tokens", "PERF112", `let p=":";in(builtins.map(x:p+lib.toLower x+lib.toUpper x)items)`},
		{"p112_with_outer_env", "PERF112", `with env; builtins.map (x: lib.toLower x + lib.toUpper x + toString extra) items`},
		{"p112_with_collision_free_var", "PERF112", `with env; builtins.map (x: lib.toLower x + lib.toUpper x + toLower x) items`},
		{"p112_with_inner_blocks", "PERF112", `builtins.map (x: with env; lib.toLower x + lib.toUpper x + toString extra) items`},
		{"p112_shadow_lib_param", "PERF112", `builtins.map (lib: lib.toLower "A" + lib.toUpper "b") [ lib ]`},
		{"p112_shadow_leaf_param", "PERF112", `builtins.map (toLower: lib.toLower toLower + lib.toUpper toLower) items`},
		{"p112_shadow_inner_let", "PERF112", `builtins.map (x: let toLower = s: "L:" + s; in toLower x + lib.toLower x + lib.toUpper x) items`},
		{"p112_shadow_inner_rec", "PERF112", `builtins.map (x: rec { toLower = "R"; a = lib.toLower x + toLower; b = lib.toUpper x; }) items`},
		{"p112_empty_list", "PERF112", `builtins.map (x: lib.toLower x + lib.toUpper x) emptyList`},
		{"p112_comments_around", "PERF112", "/* before */\nlet # c1\n  p = \"-\"; # c2\nin # c3\nbuiltins.map (x: /* c4 */ lib.toLower x + p + lib.toUpper x) items"},
		{"p112_foldl_callback", "PERF112", `builtins.foldl' (acc: x: acc + lib.toLower x + lib.toUpper x) "" items`},
		{"p112_mapAttrs_callback", "PERF112", `builtins.mapAttrs (k: v: lib.toLower k + ":" + lib.toUpper v) strAttrs`},
		{"p112_filter_callback", "PERF112", `builtins.filter (x: lib.toLower x != "" && lib.toUpper x != "") items`},
		{"p112_enclosing_let_with_free_var", "PERF112", `with env; let keep = toLower "X"; in builtins.map (x: keep + lib.toLower x + lib.toUpper x) items`},
		{"p112_minus_after_map", "PERF112", `(builtins.length (builtins.map (x: lib.toLower x + lib.toUpper x) items))-1`},
		{"p112_if_then_else_tight", "PERF112", `if flag then(builtins.map (x: lib.toLower x + lib.toUpper x) items)else([ ])`},

		// PERF228: loop-invariant expensive calls inside callbacks
		{"p228_splitString", "PERF228", `builtins.map (x: x + ":" + builtins.head (lib.splitString "," csvStr)) items`},
		{"p228_fromJSON", "PERF228", `builtins.map (x: x + (builtins.fromJSON jsonStr).a) xs`},
		{"p228_fromTOML", "PERF228", `builtins.map (x: x + (builtins.fromTOML tomlStr).a) xs`},
		{"p228_unique", "PERF228", `builtins.map (x: x + builtins.length (lib.unique [ 1 2 1 3 2 ])) xs`},
		{"p228_flatten", "PERF228", `builtins.map (x: x + builtins.length (lib.flatten nested)) xs`},
		{"p228_sort", "PERF228", `builtins.map (x: x + builtins.head (builtins.sort (a: b: a < b) [ 5 2 8 1 ])) xs`},
		{"p228_listToAttrs", "PERF228", `builtins.map (x: x + (builtins.listToAttrs pairs).x) xs`},
		{"p228_filterAttrs", "PERF228", `builtins.map (x: x + builtins.length (builtins.attrNames (lib.filterAttrs (_: v: v > 1) attrs))) xs`},
		{"p228_mapAttrs", "PERF228", `builtins.map (x: x + (builtins.mapAttrs (_: v: v + 1) attrs).a) xs`},
		{"p228_empty_list_valid", "PERF228", `builtins.map (x: x + (builtins.fromJSON jsonStr).a) emptyList`},
		{"p228_empty_list_invalid_json_lazy", "PERF228", `builtins.map (x: x + (builtins.fromJSON "NOT_JSON").a) emptyList`},
		{"p228_nested_loops_outer_inv", "PERF228", `builtins.map (x: builtins.map (y: x + y + (builtins.fromJSON jsonStr).a) ys) xs`},
		{"p228_nested_loops_inner_only", "PERF228", `builtins.map (x: builtins.map (y: y + builtins.length (lib.splitString "," (csvStr + toString x))) ys) xs`},
		{"p228_in_list_elem", "PERF228", `[ (builtins.map (x: x + (builtins.fromJSON jsonStr).a) xs) [ 0 ] ]`},
		{"p228_in_if_branch", "PERF228", `if flag then builtins.map (x: x + (builtins.fromJSON jsonStr).a) xs else [ ]`},
		{"p228_with_shadow", "PERF228", `builtins.map (x: with env; x + (builtins.fromJSON jsonStr).a + extra) xs`},
		{"p228_let_shadow_arg", "PERF228", `builtins.map (x: let jsonStr = "{\"a\":99}"; in x + (builtins.fromJSON jsonStr).a) xs`},
		{"p228_combined_p112_p228", "PERF228", `builtins.map (x: lib.toLower x + lib.toUpper x + (builtins.fromJSON jsonStr).c) items`},

		// PERF229: duplicate fromJSON/fromTOML consolidation
		{"p229_attrset_fromJSON", "PERF229", `{ x = (builtins.fromJSON jsonStr).a; y = (builtins.fromJSON jsonStr).c; }`},
		{"p229_attrset_fromTOML", "PERF229", `{ x = (builtins.fromTOML tomlStr).a; y = (builtins.fromTOML tomlStr).b; }`},
		{"p229_let_fromJSON", "PERF229", `let a = (builtins.fromJSON jsonStr).a; b = (builtins.fromJSON jsonStr).c; in { inherit a b; }`},
		{"p229_rec_attrset_fromJSON", "PERF229", `rec { a = (builtins.fromJSON jsonStr).a; b = a + (builtins.fromJSON jsonStr).a; }`},
		{"p229_rec_shadow_arg", "PERF229", `rec { jsonStr = "{\"a\":7}"; x = (builtins.fromJSON jsonStr).a; y = (builtins.fromJSON jsonStr).a; }`},
		{"p229_nested_attrset", "PERF229", `{ outer = { p = (builtins.fromJSON jsonStr).a; q = (builtins.fromJSON jsonStr).c; }; r = 1; }`},
		{"p229_list_attrset_elem", "PERF229", `[ { p = (builtins.fromJSON jsonStr).a; q = (builtins.fromJSON jsonStr).c; } { p = 0; q = "z"; } ]`},
		{"p229_tight_tokens", "PERF229", `let x=1;in{p=(builtins.fromJSON jsonStr).a;q=(builtins.fromJSON jsonStr).c;inherit x;}`},
		{"p229_comments_inside", "PERF229", "{\n  /* first */\n  p = (builtins.fromJSON jsonStr).a;\n  # second\n  q = (builtins.fromJSON jsonStr).c;\n}"},
		{"p229_different_args_no_merge", "PERF229", `{ p = (builtins.fromJSON "{\"a\":1}").a; q = (builtins.fromJSON "{\"a\":2}").a; }`},
		{"p229_shadowed_inner_let", "PERF229", `{ p = (builtins.fromJSON jsonStr).a; q = let jsonStr = "{\"a\":99}"; in (builtins.fromJSON jsonStr).a; }`},
		{"p229_with_block_attr", "PERF229", `{ p = with env; (builtins.fromJSON jsonStr).a + extra; q = (builtins.fromJSON jsonStr).a; }`},
		{"p229_all_three_combined", "PERF229", `{ a = (builtins.fromJSON jsonStr).a; b = (builtins.fromJSON jsonStr).c; c = builtins.map (x: lib.toLower x + lib.toUpper x + builtins.head (lib.splitString "," csvStr)) items; }`},
	}

	for _, c := range curatedMod {
		addMod(c.name, c.cat, c.body)
	}

	// Closed shadowing & edge cases
	curatedClosed := []struct {
		name, cat, src string
	}{
		{"p112_closed_custom_lib", "PERF112", `let lib = { f = x: x + 1; g = x: x * 2; }; in builtins.map (x: lib.f x + lib.g x) [ 1 2 3 ]`},
		{"p229_closed_hoisted_name_clash", "PERF229", `let parsedJson = 123; raw = "{\"a\":1}"; in { inherit parsedJson; x = (builtins.fromJSON raw).a; y = (builtins.fromJSON raw).a; }`},
		{"p228_closed_hoisted_name_clash", "PERF228", `let hoisted = 5; raw = "{\"a\":2}"; in builtins.map (x: hoisted + x + (builtins.fromJSON raw).a) [ 1 2 ]`},
		{"p112_closed_non_rec_shadow_same_level", "PERF112", `let lib = { f = x: x + 1; g = x: x + 2; }; in { f = 99; res = builtins.map (x: lib.f x + lib.g x) [ 1 2 ]; }`},
		{"p112_closed_rec_shadow_same_level", "PERF112", `let lib = { f = x: x + 1; g = x: x + 2; }; in rec { f = 99; res = builtins.map (x: lib.f x + lib.g x + f) [ 1 2 ]; }`},
		{"p112_closed_inherit_lib_in_cb", "PERF112", `let lib = { f = x: x + 1; g = x: x + 2; }; alt = { lib = { f = x: x * 10; g = x: x * 20; }; }; in builtins.map (x: let inherit (alt) lib; in lib.f x + lib.g x) [ 1 2 ]`},
		{"p228_closed_shadow_builtins_in_cb", "PERF228", `let raw = "{\"a\":1}"; in builtins.map (x: let builtins = { fromJSON = _: { a = 99; }; }; in x + (builtins.fromJSON raw).a) [ 1 2 ]`},
		{"p229_closed_shadow_builtins_in_attr", "PERF229", `let raw = "{\"a\":1}"; in { a = (builtins.fromJSON raw).a; b = let builtins = { fromJSON = _: { a = 99; }; }; in (builtins.fromJSON raw).a; }`},
	}
	for _, c := range curatedClosed {
		addClosed(c.name, c.cat, c.src)
	}

	// Generate randomized combinations of PERF112, PERF228, PERF229 in varied contexts
	hoistTargets := []string{
		`builtins.map (x: lib.toLower x + lib.toUpper x) items`,
		`builtins.map (x: lib.strings.toLower x + ":" + lib.strings.toUpper x) items`,
		`builtins.map (x: x + (builtins.fromJSON jsonStr).a) xs`,
		`builtins.map (x: x + (builtins.fromTOML tomlStr).a) xs`,
		`builtins.map (x: x + builtins.head (lib.splitString "," csvStr)) items`,
		`builtins.map (x: x + builtins.length (lib.unique [ 1 2 1 3 ])) xs`,
		`builtins.map (x: x + builtins.length (lib.flatten nested)) xs`,
		`builtins.map (x: x + builtins.head (builtins.sort (a: b: a < b) [ 4 1 3 ])) xs`,
		`builtins.map (x: x + (builtins.listToAttrs pairs).x) xs`,
		`builtins.map (x: x + (builtins.mapAttrs (_: v: v + 1) attrs).a) xs`,
		`builtins.map (x: x + builtins.length (builtins.attrNames (lib.filterAttrs (_: v: v > 1) attrs))) xs`,
		`{ a = (builtins.fromJSON jsonStr).a; b = (builtins.fromJSON jsonStr).c; }`,
		`{ a = (builtins.fromTOML tomlStr).a; b = (builtins.fromTOML tomlStr).b; }`,
		`let p = (builtins.fromJSON jsonStr).a; q = (builtins.fromJSON jsonStr).c; in { inherit p q; }`,
		`builtins.map (x: lib.toLower x + lib.toUpper x + builtins.head (lib.splitString "," csvStr)) items`,
		`builtins.map (x: x + (builtins.fromJSON jsonStr).a) emptyList`,
		`builtins.foldl' (acc: x: acc + lib.toLower x + lib.toUpper x) "" items`,
	}

	wrappers := []func(rng *rand.Rand, s string) string{
		func(rng *rand.Rand, s string) string { return s },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("let base = 1; in (%s)", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("let base = 1; in %s", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("[ (%s) ]", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("{ out = %s; extra = 1; }", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("rec { out = %s; ok = true; }", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("with env; %s", s) },
		func(rng *rand.Rand, s string) string { return fmt.Sprintf("if flag then %s else null", s) },
		func(rng *rand.Rand, s string) string {
			return fmt.Sprintf("if flagFalse then throw \"boom\" else (%s)", s)
		},
		func(rng *rand.Rand, s string) string {
			return fmt.Sprintf("let toLower = s: \"S:\" + s; in { keep = toLower \"A\"; out = %s; }", s)
		},
		func(rng *rand.Rand, s string) string {
			return fmt.Sprintf("(p: { inherit p; out = %s; }) 7", s)
		},
		func(rng *rand.Rand, s string) string {
			s2 := hoistTargets[rng.Intn(len(hoistTargets))]
			return fmt.Sprintf("{ first = %s; second = %s; }", s, s2)
		},
		func(rng *rand.Rand, s string) string {
			return injectComments(rng, fmt.Sprintf("let /*a*/ v = 1; in { /*b*/ res = %s; }", s))
		},
	}

	for i := len(cases); i < total; i++ {
		t := hoistTargets[rng.Intn(len(hoistTargets))]
		w := wrappers[rng.Intn(len(wrappers))]
		addMod(fmt.Sprintf("fuzz_refactor_%03d", i), "refactor-fuzz", w(rng, t))
	}

	return cases
}

// =============================================================================
// 4. E-Graph / Superopt Differential Corpus Generator (180+ diverse cases)
// =============================================================================

// GenerateSuperoptCorpus produces 180+ valid Nix expressions exercising all egraph and
// superopt rewrite families, including laziness/throwing branches, dynamic attrsets,
// strings with escapes, shadowing, lambdas, and operator-precedence contexts.
func GenerateSuperoptCorpus(seed int64, total int) []GeneratedCase {
	if total < 170 {
		total = 170
	}
	rng := rand.New(rand.NewSource(seed))
	var cases []GeneratedCase

	addMod := func(name, cat, body string, allowErr bool) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       stdHeader + body + "\n",
			NeedsArgs: true,
			AllowErr:  allowErr,
		})
	}
	addClosed := func(name, cat, src string, allowErr bool) {
		cases = append(cases, GeneratedCase{
			Name:      name,
			Category:  cat,
			Seed:      seed,
			Src:       src + "\n",
			NeedsArgs: false,
			AllowErr:  allowErr,
		})
	}

	// Curated expressions exercising every single egraph rewrite rule + adversarial edge cases
	curatedMod := []struct {
		name, cat, body string
		allowErr        bool
	}{
		// Let rules: dead-elim, linear-inline, cse, let-float-lam, let-float-app
		{"eg_let_dead_elim", "let", `let unused = builtins.map (x: x + 1) xs; in builtins.length xs`, false},
		{"eg_let_dead_throw", "let-lazy", `let unused = throw "boom"; in builtins.length (builtins.map (x: x + 1) xs)`, false},
		{"eg_let_linear_fuse", "let", `let ys1 = builtins.map (x: x + 1) xs; in builtins.map (y: y * 2) ys1`, false},
		{"eg_let_cse_binding", "let", `let a = builtins.map (x: x + 1) xs; b = builtins.map (x: x + 1) xs; in builtins.length a + builtins.length b`, false},
		{"eg_let_float_lam", "let", `builtins.map (x: let c = builtins.length (builtins.map (z: z) ys); in x + c) xs`, false},
		{"eg_let_float_lam_shadow", "let-shadow", `builtins.map (x: let x = builtins.length (builtins.map (z: z) ys); in x + 1) xs`, false},
		{"eg_let_multi_use_beta", "beta", `builtins.map (x: (y: y + y) (x * 3)) xs`, false},

		// Combinators: id, const, flip, compose, pipe, optional, optionals
		{"eg_id_elim", "combinator", `builtins.map (x: lib.id (x + 1)) xs`, false},
		{"eg_const_elim", "combinator", `builtins.map (x: lib.const x (throw "boom")) xs`, false},
		{"eg_flip_eval", "combinator", `builtins.map (x: lib.flip (a: b: a - b) 1 x) xs`, false},
		{"eg_compose_eval", "combinator", `builtins.map (x: lib.compose (a: a * 2) (b: b + 1) x) xs`, false},
		{"eg_pipe_fuse", "combinator", `lib.pipe xs [ (builtins.map (x: x + 1)) (builtins.map (x: x * 2)) (builtins.filter (x: x > 4)) ]`, false},
		{"eg_optional_unfold", "combinator", `builtins.concatMap (x: lib.optional (x > 2) x) xs`, false},
		{"eg_optionals_unfold", "combinator", `builtins.concatMap (x: lib.optionals (x > 2) [ x (x + 1) ]) xs`, false},

		// Attrset rules
		{"eg_attrNames_mapAttrs", "attrset", `builtins.attrNames (builtins.mapAttrs (k: v: v + 1) attrs)`, false},
		{"eg_attrNames_lit", "attrset", `builtins.attrNames { b = 2; a = 1; c = 3; }`, false},
		{"eg_attrNames_empty", "attrset", `builtins.attrNames { }`, false},
		{"eg_hasAttr_mapAttrs", "attrset", `builtins.hasAttr "b" (builtins.mapAttrs (k: v: v + 1) attrs)`, false},
		{"eg_hasAttr_lit_true", "attrset", `builtins.hasAttr "a" { b = 2; a = 1; }`, false},
		{"eg_hasAttr_lit_false", "attrset", `builtins.hasAttr "z" { b = 2; a = 1; }`, false},
		{"eg_attrValues_mapAttrs_id", "attrset", `builtins.attrValues (builtins.mapAttrs (_: v: v) attrs)`, false},
		{"eg_attrValues_mapAttrs_deforest", "attrset", `builtins.attrValues (builtins.mapAttrs (_: v: v * 3) attrs)`, false},
		{"eg_attrValues_lit_order", "attrset", `builtins.attrValues { z = 1; a = 2; m = 3; }`, false},
		{"eg_mapAttrs_id", "attrset", `builtins.mapAttrs (_: v: v) attrs`, false},
		{"eg_mapAttrs_mapAttrs_fuse", "attrset", `builtins.mapAttrs (k: v: v + 1) (builtins.mapAttrs (k: v: v * 2) attrs)`, false},
		{"eg_mapAttrsToList_attrNames", "attrset", `lib.mapAttrsToList (k: _: k) attrs`, false},
		{"eg_mapAttrsToList_attrValues", "attrset", `lib.mapAttrsToList (_: v: v) attrs`, false},
		{"eg_mapAttrsToList_map_attrValues", "attrset", `lib.mapAttrsToList (_: v: v + 5) attrs`, false},
		{"eg_filterAttrs_intersectAttrs", "attrset", `lib.filterAttrs (k: _: builtins.hasAttr k attrs2) attrs`, false},
		{"eg_filterAttrs_removeAttrs_hasAttr", "attrset", `lib.filterAttrs (k: _: !(builtins.hasAttr k attrs2)) attrs`, false},
		{"eg_filterAttrs_removeAttrs_elem", "attrset", `lib.filterAttrs (k: _: !(builtins.elem k [ "a" "d" ])) attrs`, false},
		{"eg_listToAttrs_identity", "attrset", `builtins.listToAttrs (builtins.map (k: { name = k; value = attrs.${k}; }) (builtins.attrNames attrs))`, false},
		{"eg_listToAttrs_mapAttrs", "attrset", `builtins.listToAttrs (builtins.map (k: { name = k; value = attrs.${k} + 10; }) (builtins.attrNames attrs))`, false},
		{"eg_select_const", "attrset", `({ a = 10; b = 20; }).a`, false},
		{"eg_hasAttr_op_const", "attrset", `{ a = 10; b = 20; } ? b`, false},
		{"eg_dyn_attrset_select", "attrset-dyn", `let d = { ${k} = 42; }; in builtins.map (x: d.${k} or 0 + x) xs`, false},

		// List rules
		{"eg_reverse_involution", "list", `lib.reverseList (lib.reverseList xs)`, false},
		{"eg_reverse_lit", "list", `lib.reverseList [ 1 2 3 4 ]`, false},
		{"eg_head_lit", "list", `builtins.head [ 10 20 30 ]`, false},
		{"eg_head_map_strict", "list", `builtins.head (builtins.map (x: x + 1) xs)`, false},
		{"eg_head_map_nonempty", "list", `builtins.head (builtins.map (x: [ x ]) [ 1 2 3 ])`, false},
		{"eg_tail_lit", "list", `builtins.tail [ 10 20 30 ]`, false},
		{"eg_elemAt_lit", "list", `builtins.elemAt [ 10 20 30 ] 1`, false},
		{"eg_elemAt_map_strict", "list", `builtins.elemAt (builtins.map (x: x * 2) xs) 2`, false},
		{"eg_length_map", "list", `builtins.length (builtins.map (x: x * 2) xs)`, false},
		{"eg_length_reverse", "list", `builtins.length (lib.reverseList xs)`, false},
		{"eg_length_const", "list", `builtins.length ([ 1 2 ] ++ [ 3 4 5 ])`, false},
		{"eg_concatLists_map", "list", `builtins.concatLists (builtins.map (x: [ x (x + 1) ]) xs)`, false},
		{"eg_concatLists_empty", "list", `builtins.concatLists [ ]`, false},
		{"eg_concatStringsSep_const", "strings", `builtins.concatStringsSep "-" [ "a" "b" "c" ]`, false},
		{"eg_concatMapStrings", "strings", `lib.concatMapStrings (s: s + "!") strs`, false},
		{"eg_concatMapStringsSep", "strings", `lib.concatMapStringsSep "," (s: s + "!") strs`, false},
		{"eg_map_id", "list", `builtins.map (x: x) xs`, false},
		{"eg_map_map_fuse", "list", `builtins.map (x: x + 1) (builtins.map (y: y * 2) xs)`, false},
		{"eg_map_filter_catAttrs", "list", `builtins.map (x: x.k) (builtins.filter (x: x ? k) objs)`, false},
		{"eg_map_filter_concatMap", "list", `builtins.map (x: x * 2) (builtins.filter (x: x > 2) xs)`, false},
		{"eg_map_attrNames_attrValues", "list", `builtins.map (k: attrs.${k}) (builtins.attrNames attrs)`, false},
		{"eg_concatMap_catAttrs", "list", `builtins.concatMap (x: if x ? k then [ x.k ] else [ ]) objs`, false},
		{"eg_concatMap_singleton", "list", `builtins.concatMap (x: [ (x + 1) ]) xs`, false},
		{"eg_filter_filter_fuse", "list", `builtins.filter (x: x < 5) (builtins.filter (x: x > 1) xs)`, false},
		{"eg_concat_chain", "list", `xs ++ ys ++ zs ++ [ 99 ]`, false},
		{"eg_concat_lit_const", "list", `[ 1 2 ] ++ [ 3 4 ]`, false},

		// Elem / Any / All / Catamorphism rules
		{"eg_elem_attrNames_hasAttr", "search", `builtins.elem "b" (builtins.attrNames attrs)`, false},
		{"eg_elem_reverse", "search", `builtins.elem 3 (lib.reverseList xs)`, false},
		{"eg_elem_unique", "search", `builtins.elem 3 (lib.unique xs)`, false},
		{"eg_elem_sort", "search", `builtins.elem 3 (builtins.sort (a: b: a < b) xs)`, false},
		{"eg_elem_concatLists", "search", `builtins.elem 4 (builtins.concatLists nested)`, false},
		{"eg_elem_concatMap", "search", `builtins.elem 4 (builtins.concatMap (x: [ x (x + 1) ]) xs)`, false},
		{"eg_elem_filter", "search", `builtins.elem 4 (builtins.filter (x: x > 2) xs)`, false},
		{"eg_elem_map", "search", `builtins.elem 6 (builtins.map (x: x * 2) xs)`, false},
		{"eg_any_reverse", "search", `builtins.any (x: x > 4) (lib.reverseList xs)`, false},
		{"eg_all_unique", "search", `builtins.all (x: x > 0) (lib.unique xs)`, false},
		{"eg_any_sort", "search", `builtins.any (x: x == 3) (builtins.sort (a: b: a < b) xs)`, false},
		{"eg_any_concatLists", "search", `builtins.any (x: x > 4) (builtins.concatLists nested)`, false},
		{"eg_all_concatMap", "search", `builtins.all (x: x > 0) (builtins.concatMap (x: [ x ]) xs)`, false},
		{"eg_any_filter", "search", `builtins.any (x: x > 3) (builtins.filter (x: x < 5) xs)`, false},
		{"eg_all_filter", "search", `builtins.all (x: x > 2) (builtins.filter (x: x > 3) xs)`, false},
		{"eg_any_map", "search", `builtins.any (x: x > 8) (builtins.map (y: y * 2) xs)`, false},
		{"eg_all_map", "search", `builtins.all (x: x > 1) (builtins.map (y: y + 1) xs)`, false},
		{"eg_len_filter_gt0", "search", `builtins.length (builtins.filter (x: x > 3) xs) > 0`, false},
		{"eg_len_filter_eq0", "search", `builtins.length (builtins.filter (x: x > 9) xs) == 0`, false},
		{"eg_filter_eq_empty", "search", `builtins.filter (x: x > 9) xs == [ ]`, false},
		{"eg_filter_neq_empty", "search", `builtins.filter (x: x > 3) xs != [ ]`, false},
		{"eg_len_attrNames_eq0", "search", `builtins.length (builtins.attrNames attrs) == 0`, false},
		{"eg_attrNames_eq_empty", "search", `builtins.attrNames emptyAttrs == [ ]`, false},

		// Folds
		{"eg_foldl_concat_map", "fold", `builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [ ] xs`, false},
		{"eg_foldl_concat_concatMap", "fold", `builtins.foldl' (acc: x: acc ++ [ x (x + 1) ]) [ ] xs`, false},
		{"eg_foldl_str_id", "fold", `builtins.foldl' (acc: x: acc + x) "" strs`, false},
		{"eg_foldl_str_fn", "fold", `builtins.foldl' (acc: x: acc + (x + ";")) "" strs`, false},
		{"eg_foldl_or_any", "fold", `builtins.foldl' (acc: x: acc || (x > 3)) false xs`, false},
		{"eg_foldl_and_all", "fold", `builtins.foldl' (acc: x: acc && (x > 0)) true xs`, false},
		{"eg_foldl_update_id", "fold", `builtins.foldl' (acc: x: acc // x) { } [ attrs attrs2 ]`, false},
		{"eg_foldl_update_fn", "fold", `builtins.foldl' (acc: x: acc // { ${x} = 1; }) { } strs`, false},
		{"eg_foldr_concat_map", "fold", `lib.foldr (x: acc: [ (x + 1) ] ++ acc) [ ] xs`, false},
		{"eg_foldr_str_id", "fold", `lib.foldr (x: acc: x + acc) "" strs`, false},

		// Lazy / Error-throwing soundness probes!
		{"eg_lazy_if_false_throw", "lazy-probe", `if false then throw "boom" else builtins.length (builtins.map (x: x) xs)`, false},
		{"eg_lazy_if_same_branch_throw_cond", "lazy-probe", `if (throw "boom") then 1 else 1`, true},
		{"eg_lazy_if_same_branch_nonbool_cond", "lazy-probe", `if 42 then 1 else 1`, true},
		{"eg_lazy_if_bool_id_nonbool", "lazy-probe", `if 42 then true else false`, true},
		{"eg_lazy_filterAttrs_intersect_empty_throw", "lazy-probe", `lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) { }`, false},
		{"eg_lazy_filterAttrs_remove_empty_throw", "lazy-probe", `lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) { }`, false},
		{"eg_lazy_elem_filter_shortcircuit_throw", "lazy-probe", `builtins.elem 1 (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])`, true},
		{"eg_lazy_any_filter_shortcircuit_throw", "lazy-probe", `builtins.any (x: x == 1) (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])`, true},
		{"eg_lazy_length_map_throw", "lazy-probe", `builtins.length (builtins.map (x: throw "boom") [ 1 2 3 ])`, false},
		{"eg_lazy_head_lit_throw_tail", "lazy-probe", `builtins.head [ 1 (throw "boom") ]`, false},
		{"eg_lazy_select_attr_throw_unused", "lazy-probe", `({ a = 1; b = throw "boom"; }).a`, false},
		{"eg_lazy_attrNames_throw_val", "lazy-probe", `builtins.attrNames { a = throw "boom"; b = 1; }`, false},
		{"eg_lazy_map_id_nonlist", "lazy-probe", `builtins.map (x: x) 42`, true},
		{"eg_lazy_concat_empty_nonlist", "lazy-probe", `42 ++ [ ]`, true},
		{"eg_lazy_update_empty_nonattr", "lazy-probe", `42 // { }`, true},
		{"eg_lazy_and_true_nonbool", "lazy-probe", `42 && true`, true},
		{"eg_lazy_or_false_nonbool", "lazy-probe", `42 || false`, true},
		{"eg_lazy_double_neg_nonbool", "lazy-probe", `!!42`, true},
		{"eg_lazy_map_filter_catAttrs_nonattr", "lazy-probe", `builtins.map (x: x.k) (builtins.filter (x: x ? k) [ { k = 1; } 42 ])`, true},
		{"eg_lazy_foldl_or_throw_after_true", "lazy-probe", `builtins.foldl' (acc: x: acc || (if x == 2 then throw "boom" else x == 1)) false [ 1 2 ]`, true},
		{"eg_lazy_foldl_and_throw_after_false", "lazy-probe", `builtins.foldl' (acc: x: acc && (if x == 2 then throw "boom" else x == 0)) true [ 1 2 ]`, true},
		{"eg_lazy_str_escapes_concat", "strings", `builtins.concatStringsSep "/" [ "a\"b" "c\\d" "e\${f}" "g\nh" ]`, false},
		{"eg_lazy_str_indented_in_map", "strings", `builtins.map (x: ''line ${x}'' + "") strs`, false},
		{"eg_lazy_quoted_attr_keys", "attrset", `builtins.attrNames { "a-b" = 1; "c d" = 2; "e\"f" = 3; }`, false},
		{"eg_lazy_select_quoted_key", "attrset", `({ "a b" = 10; "c\"d" = 20; })."c\"d"`, false},
		{"eg_lazy_int_div_neg", "arith", `builtins.map (x: x + ((-7) / 2)) xs`, false},
	}

	for _, c := range curatedMod {
		addMod(c.name, c.cat, c.body, c.allowErr)
	}

	// Curated closed shadowing / scoping / precedence traps for superopt
	curatedClosed := []struct {
		name, cat, src string
		allowErr       bool
	}{
		{"eg_closed_shadow_lib_formal", "shadow-probe", `({ lib }: lib.id 1) { lib = { id = x: x + 100; }; }`, false},
		{"eg_closed_shadow_map_with", "shadow-probe", `with { map = f: xs: [ 999 ]; }; map (x: x) [ 1 2 3 ]`, false},
		{"eg_closed_shadow_filter_with", "shadow-probe", `with { filter = p: xs: [ ]; }; builtins.length (filter (x: x > 0) [ 1 2 ]) > 0`, false},
		{"eg_closed_shadow_lib_let", "shadow-probe", `let lib = { reverseList = xs: [ 99 ]; }; in lib.reverseList (lib.reverseList [ 1 2 ])`, false},
		{"eg_closed_shadow_builtins_let", "shadow-probe", `let builtins = { map = f: xs: [ 7 ]; }; in builtins.map (x: x) [ 1 2 ]`, false},
		{"eg_closed_shadow_true_let", "shadow-probe", `let true = false; in if true then 1 else 2`, false},
		{"eg_closed_shadow_null_let", "shadow-probe", `let null = 42; in [ null ]`, false},
		{"eg_closed_list_elem_opt", "prec-probe", `[ (builtins.length (builtins.filter (x: x > 1) [ 1 2 3 ]) == 0) true ]`, false},
		{"eg_closed_app_arg_opt", "prec-probe", `(x: !x) (builtins.length (builtins.filter (x: x > 1) [ 1 2 3 ]) == 0)`, false},
		{"eg_closed_minus_after_opt", "prec-probe", `(builtins.length (builtins.map (x: x + 1) [ 1 2 3 ]))-1`, false},
		{"eg_closed_concat_in_app", "prec-probe", `builtins.length ([ 1 ] ++ [ 2 ] ++ [ 3 ] ++ [ 4 ])`, false},
		{"eg_closed_attrNames_in_list", "prec-probe", `[ (builtins.attrNames { a = 1; } == [ ]) false ]`, false},
		{"eg_closed_neg_const_in_list", "prec-probe", `[ (0 - 5) (1 + 2) ]`, false},
		{"eg_closed_let_in_app", "prec-probe", `builtins.length (let a = [ 1 2 ]; in builtins.map (x: x + 1) (builtins.map (y: y * 2) a))`, false},
		{"eg_closed_rec_shadow_map", "shadow-probe", `rec { map = f: xs: [ 42 ]; out = map (x: x) [ 1 2 ]; }.out`, false},
		{"eg_closed_multi_let_order", "let-probe", `let a = [ 1 2 3 ]; b = builtins.map (x: x + 1) a; c = builtins.map (y: y * 2) b; in c`, false},
		{"eg_closed_listToAttrs_uses_s_twice", "attrset-probe", `let s = { a = 1; b = 2; }; in builtins.listToAttrs (builtins.map (k: { name = k; value = s.${k} + (builtins.length (builtins.attrNames s)); }) (builtins.attrNames s))`, false},
		{"eg_closed_listToAttrs_dyn_key_shadow", "attrset-probe", `let s = { a = 1; b = 2; }; v = 100; in builtins.listToAttrs (builtins.map (k: { name = k; value = s.${k} + v; }) (builtins.attrNames s))`, false},
		{"eg_closed_with_shadow_lib", "shadow-probe", `with { lib = { reverseList = xs: [ 99 ]; }; }; lib.reverseList (lib.reverseList [ 1 2 ])`, false},
		{"eg_closed_prec_not_eq_in_app", "prec-probe", `(b: !b) (builtins.length (builtins.filter (x: x > 5) [ 1 2 ]) == 0)`, false},
		{"eg_closed_prec_map_id_concat", "prec-probe", `builtins.map (x: x) ([ 1 ] ++ [ 2 ]) ++ [ 3 ]`, false},
		{"eg_closed_prec_attrNames_empty_and", "prec-probe", `let s = { a = 1; }; in builtins.attrNames s == [ ] && true`, false},
	}
	for _, c := range curatedClosed {
		addClosed(c.name, c.cat, c.src, c.allowErr)
	}

	// Random compositions of superopt expressions (all clean, well-typed, evaluating to JSON)
	safeBodies := make([]string, 0, len(curatedMod))
	for _, c := range curatedMod {
		if !c.allowErr {
			safeBodies = append(safeBodies, c.body)
		}
	}

	ctxWrap := []func(rng *rand.Rand, b string) string{
		func(rng *rand.Rand, b string) string { return b },
		func(rng *rand.Rand, b string) string { return fmt.Sprintf("[ (%s) 1 ]", b) },
		func(rng *rand.Rand, b string) string { return fmt.Sprintf("{ out = %s; }", b) },
		func(rng *rand.Rand, b string) string {
			return fmt.Sprintf("let x = 10; x1 = 20; y = 30; v = 40; k = \"a\"; in (%s)", b)
		},
		func(rng *rand.Rand, b string) string { return fmt.Sprintf("if flag then (%s) else null", b) },
		func(rng *rand.Rand, b string) string {
			return fmt.Sprintf("if flagFalse then throw \"boom\" else (%s)", b)
		},
		func(rng *rand.Rand, b string) string {
			b2 := safeBodies[rng.Intn(len(safeBodies))]
			return fmt.Sprintf("{ a = %s; b = %s; }", b, b2)
		},
		func(rng *rand.Rand, b string) string {
			return injectComments(rng, fmt.Sprintf("let /* c */ r = %s; in r", b))
		},
		func(rng *rand.Rand, b string) string {
			return fmt.Sprintf("with env; { res = %s; e = extra; }", b)
		},
	}

	for i := len(cases); i < total; i++ {
		b := safeBodies[rng.Intn(len(safeBodies))]
		w := ctxWrap[rng.Intn(len(ctxWrap))]
		addMod(fmt.Sprintf("fuzz_superopt_%03d", i), "superopt-fuzz", w(rng, b), false)
	}

	return cases
}

// =============================================================================
// Recursive Grammar-Based Valid Nix Expression Generator & Mutator
// =============================================================================

type nixType int

const (
	tyAny nixType = iota
	tyInt
	tyBool
	tyStr
	tyListInt
	tyAttrInt
)

type exprGen struct {
	rng *rand.Rand
	seq int
}

func (g *exprGen) fresh(prefix string) string {
	g.seq++
	return fmt.Sprintf("%s%d", prefix, g.seq)
}

func (g *exprGen) genExpr(depth, maxDepth int, ty nixType) string {
	if ty == tyAny {
		ty = nixType(1 + g.rng.Intn(5))
	}
	if depth >= maxDepth {
		return g.genAtom(ty)
	}

	switch ty {
	case tyInt:
		switch g.rng.Intn(7) {
		case 0:
			return g.genAtom(tyInt)
		case 1:
			ops := []string{"+", "-", "*"}
			op := ops[g.rng.Intn(len(ops))]
			return fmt.Sprintf("(%s %s %s)", g.genExpr(depth+1, maxDepth, tyInt), op, g.genExpr(depth+1, maxDepth, tyInt))
		case 2:
			return fmt.Sprintf("(if %s then %s else %s)", g.genExpr(depth+1, maxDepth, tyBool), g.genExpr(depth+1, maxDepth, tyInt), g.genExpr(depth+1, maxDepth, tyInt))
		case 3:
			v := g.fresh("n")
			return fmt.Sprintf("(let %s = %s; in %s + %s)", v, g.genExpr(depth+1, maxDepth, tyInt), v, g.genAtom(tyInt))
		case 4:
			return fmt.Sprintf("(builtins.length %s)", g.genExpr(depth+1, maxDepth, tyListInt))
		case 5:
			return fmt.Sprintf("(-(%s))", g.genExpr(depth+1, maxDepth, tyInt))
		default:
			return fmt.Sprintf("((%s).a or %s)", g.genExpr(depth+1, maxDepth, tyAttrInt), g.genAtom(tyInt))
		}
	case tyBool:
		switch g.rng.Intn(7) {
		case 0:
			return g.genAtom(tyBool)
		case 1:
			ops := []string{"&&", "||", "->"}
			op := ops[g.rng.Intn(len(ops))]
			return fmt.Sprintf("(%s %s %s)", g.genExpr(depth+1, maxDepth, tyBool), op, g.genExpr(depth+1, maxDepth, tyBool))
		case 2:
			return fmt.Sprintf("(!(%s))", g.genExpr(depth+1, maxDepth, tyBool))
		case 3:
			ops := []string{"==", "!=", "<", "<=", ">", ">="}
			op := ops[g.rng.Intn(len(ops))]
			return fmt.Sprintf("(%s %s %s)", g.genExpr(depth+1, maxDepth, tyInt), op, g.genExpr(depth+1, maxDepth, tyInt))
		case 4:
			return fmt.Sprintf("((%s) ? a)", g.genExpr(depth+1, maxDepth, tyAttrInt))
		case 5:
			return fmt.Sprintf("(builtins.elem %s %s)", g.genAtom(tyInt), g.genExpr(depth+1, maxDepth, tyListInt))
		default:
			return fmt.Sprintf("(if %s then %s else %s)", g.genExpr(depth+1, maxDepth, tyBool), g.genAtom(tyBool), g.genAtom(tyBool))
		}
	case tyStr:
		switch g.rng.Intn(5) {
		case 0:
			return g.genAtom(tyStr)
		case 1:
			return fmt.Sprintf("(%s + %s)", g.genExpr(depth+1, maxDepth, tyStr), g.genExpr(depth+1, maxDepth, tyStr))
		case 2:
			return fmt.Sprintf(`"pre-${%s}-post"`, g.genExpr(depth+1, maxDepth, tyStr))
		case 3:
			return fmt.Sprintf("(builtins.toString %s)", g.genExpr(depth+1, maxDepth, tyInt))
		default:
			return fmt.Sprintf("''\n  %s ${%s}\n''", "row", g.genAtom(tyStr))
		}
	case tyListInt:
		switch g.rng.Intn(5) {
		case 0:
			return g.genAtom(tyListInt)
		case 1:
			return fmt.Sprintf("(%s ++ %s)", g.genExpr(depth+1, maxDepth, tyListInt), g.genExpr(depth+1, maxDepth, tyListInt))
		case 2:
			p := g.fresh("x")
			return fmt.Sprintf("(builtins.map (%s: %s + 1) %s)", p, p, g.genExpr(depth+1, maxDepth, tyListInt))
		case 3:
			p := g.fresh("x")
			return fmt.Sprintf("(builtins.filter (%s: %s > 1) %s)", p, p, g.genExpr(depth+1, maxDepth, tyListInt))
		default:
			return fmt.Sprintf("[ %s %s ]", g.genExpr(depth+1, maxDepth, tyInt), g.genExpr(depth+1, maxDepth, tyInt))
		}
	case tyAttrInt:
		switch g.rng.Intn(4) {
		case 0:
			return g.genAtom(tyAttrInt)
		case 1:
			return fmt.Sprintf("(%s // %s)", g.genExpr(depth+1, maxDepth, tyAttrInt), g.genExpr(depth+1, maxDepth, tyAttrInt))
		case 2:
			return fmt.Sprintf("{ a = %s; b = %s; }", g.genExpr(depth+1, maxDepth, tyInt), g.genExpr(depth+1, maxDepth, tyInt))
		default:
			return fmt.Sprintf("(builtins.mapAttrs (_: v: v + 1) %s)", g.genExpr(depth+1, maxDepth, tyAttrInt))
		}
	}
	return "0"
}

func (g *exprGen) genAtom(ty nixType) string {
	switch ty {
	case tyInt:
		vals := []string{"0", "1", "2", "3", "7", "42", "(-1)", "(-5)"}
		return vals[g.rng.Intn(len(vals))]
	case tyBool:
		if g.rng.Intn(2) == 0 {
			return "true"
		}
		return "false"
	case tyStr:
		vals := []string{`""`, `"a"`, `"hello"`, `"x-y"`, `"a\nb"`, `"a\"b"`, `"a\\b"`, `"\${esc}"`}
		return vals[g.rng.Intn(len(vals))]
	case tyListInt:
		vals := []string{"[ ]", "[ 1 ]", "[ 1 2 3 ]", "[ 0 5 (-2) ]"}
		return vals[g.rng.Intn(len(vals))]
	case tyAttrInt:
		vals := []string{"{ }", "{ a = 1; }", "{ a = 1; b = 2; }", `{ "a" = 3; "b-c" = 4; }`}
		return vals[g.rng.Intn(len(vals))]
	}
	return "0"
}

func (g *exprGen) genLetOrRec(depth, maxDepth int) string {
	v1, v2 := g.fresh("a"), g.fresh("b")
	switch g.rng.Intn(4) {
	case 0:
		return fmt.Sprintf("let %s = %s; %s = %s + 1; in { inherit %s %s; sum = %s + %s; }",
			v1, g.genExpr(depth+1, maxDepth, tyInt), v2, v1, v1, v2, v1, v2)
	case 1:
		return fmt.Sprintf("rec { %s = %s; %s = %s + 2; }",
			v1, g.genExpr(depth+1, maxDepth, tyInt), v2, v1)
	case 2:
		return fmt.Sprintf("let s = { %s = %s; %s = %s; }; in let inherit (s) %s %s; in %s + %s",
			v1, g.genAtom(tyInt), v2, g.genAtom(tyInt), v1, v2, v1, v2)
	default:
		return fmt.Sprintf("with { %s = %s; %s = %s; }; %s + %s",
			v1, g.genAtom(tyInt), v2, g.genAtom(tyInt), v1, v2)
	}
}

func (g *exprGen) genLambdaApp(depth, maxDepth int) string {
	p1, p2 := g.fresh("p"), g.fresh("q")
	switch g.rng.Intn(3) {
	case 0:
		return fmt.Sprintf("(%s: %s: %s + %s) (%s) (%s)",
			p1, p2, p1, p2, g.genExpr(depth+1, maxDepth, tyInt), g.genExpr(depth+1, maxDepth, tyInt))
	case 1:
		return fmt.Sprintf("({ a, b ? %s, ... }@args: a + b) { a = %s; extra = 9; }",
			g.genAtom(tyInt), g.genExpr(depth+1, maxDepth, tyInt))
	default:
		return fmt.Sprintf("(args@{ a ? 1, b ? 2 }: a + b + (args.a or 0)) { b = %s; }",
			g.genExpr(depth+1, maxDepth, tyInt))
	}
}

func (g *exprGen) genStringExpr(depth, maxDepth int) string {
	switch g.rng.Intn(3) {
	case 0:
		return fmt.Sprintf(`"s1:${%s}:s2:${builtins.toString %s}"`,
			g.genExpr(depth+1, maxDepth, tyStr), g.genExpr(depth+1, maxDepth, tyInt))
	case 1:
		return fmt.Sprintf("''\n  head ${%s}\n  ''${lit}\n  tail ${builtins.toString %s}\n''",
			g.genAtom(tyStr), g.genAtom(tyInt))
	default:
		return fmt.Sprintf(`let k = "dyn"; in { ${k} = %s; "q\"k" = %s; }`,
			g.genExpr(depth+1, maxDepth, tyStr), g.genAtom(tyInt))
	}
}

func (g *exprGen) genCollectionExpr(depth, maxDepth int) string {
	p := g.fresh("x")
	switch g.rng.Intn(4) {
	case 0:
		return fmt.Sprintf("builtins.foldl' (acc: %s: acc + %s) 0 %s",
			p, p, g.genExpr(depth+1, maxDepth, tyListInt))
	case 1:
		return fmt.Sprintf("builtins.concatMap (%s: [ %s (%s + 1) ]) %s",
			p, p, p, g.genExpr(depth+1, maxDepth, tyListInt))
	case 2:
		return fmt.Sprintf("builtins.attrValues (builtins.mapAttrs (_: %s: %s * 2) %s)",
			p, p, g.genExpr(depth+1, maxDepth, tyAttrInt))
	default:
		return fmt.Sprintf("builtins.listToAttrs (builtins.map (%s: { name = builtins.toString %s; value = %s; }) %s)",
			p, p, p, g.genExpr(depth+1, maxDepth, tyListInt))
	}
}

// mutateSyntax applies semantics-preserving syntactic transformations to stress token boundaries.
func mutateSyntax(rng *rand.Rand, src string) string {
	switch rng.Intn(6) {
	case 0:
		return "(" + src + "\n)"
	case 1:
		return fmt.Sprintf("let _m = (%s\n); in _m", src)
	case 2:
		return fmt.Sprintf("if(true)then(%s\n)else(throw \"unreachable\")", src)
	case 3:
		return fmt.Sprintf("assert true; (%s\n)", src)
	case 4:
		return fmt.Sprintf("((x:x)(%s\n))", src)
	default:
		return fmt.Sprintf("let in(%s\n)", src)
	}
}

// injectComments safely injects line and block comments around top-level whitespace/delimiters.
func injectComments(rng *rand.Rand, src string) string {
	switch rng.Intn(3) {
	case 0:
		return "/* head */\n" + src + "\n# tail"
	case 1:
		return "# line comment\n/* block /* nested-look */ (" + src + "\n) /* end */"
	default:
		return strings.Replace(src, " in ", " /*c*/ in /*d*/ ", 1)
	}
}
