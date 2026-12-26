package lint

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func lintString(t *testing.T, src string) []Diagnostic {
	t.Helper()
	f := nixparse.ParseBytes("test.nix", []byte(src))
	if len(f.Errors) > 0 {
		t.Fatalf("parse errors in %q: %v", src, f.Errors)
	}
	return AnalyzeFile(f, Options{})
}

func hasRule(diags []Diagnostic, ruleID string) bool {
	for _, d := range diags {
		if d.RuleID == ruleID {
			return true
		}
	}
	return false
}

func TestAllRulesDetectAndAvoidFalsePositives(t *testing.T) {
	positives := []struct {
		rule string
		src  string
	}{
		{"PERF001", `xs: builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [] xs`},
		{"PERF001", `xs: builtins.foldl' (acc: x: if x > 0 then acc ++ [ x ] else acc) [] xs`},
		{"PERF002", `{ lib }: xs: builtins.foldl' (acc: x: acc // x) {} xs`},
		{"PERF002", `xs: builtins.foldl' (acc: x: if x != {} then acc // x else acc) {} xs`},
		{"PERF003", `xs: builtins.foldl' (acc: x: acc + x) "" xs`},
		{"PERF003", `xs: builtins.foldl' (acc: x: "${acc}${x}") "" xs`},
		{"PERF004", `{ lib }: xs: builtins.foldl' lib.recursiveUpdate {} xs`},
		{"PERF005", `allowed: xs: builtins.filter (x: builtins.elem x allowed) xs`},
		{"PERF006", `xs: builtins.length (builtins.filter (x: x > 0) xs) == 0`},
		{"PERF006", `xs: builtins.filter (x: x > 0) xs != []`},
		{"PERF007", `xs: builtins.head (builtins.filter (x: x > 0) xs)`},
		{"PERF008", `xs: builtins.concatLists (builtins.map (x: [ x ]) xs)`},
		{"PERF009", `k: s: builtins.elem k (builtins.attrNames s)`},
		{"PERF010", `s: builtins.listToAttrs (map (k: { name = k; value = s.${k} + 1; }) (builtins.attrNames s))`},
		{"PERF011", `s: builtins.length (builtins.attrNames s) == 0`},
		{"PERF011", `s: builtins.attrNames s != []`},
		{"PERF012", `xs: builtins.genList (i: (builtins.elemAt xs i) + 1) (builtins.length xs)`},
		{"PERF013", `{ lib }: xs: lib.foldr (x: acc: x + acc) 0 xs`},
		{"PERF014", `xs: map (x: (import nixpkgs {}).${x}) xs`},
		{"PERF015", `pkgs: a: b: (pkgs.extend a).extend b`},
		{"PERF016", `{ stdenv }: stdenv.mkDerivation { name = "x"; src = ./.; }`},
		{"PERF016", `"path is ${./.}"`},
		{"PERF017", `{ pkgs }: builtins.readFile (pkgs.runCommand "x" {} "echo hi > $out")`},
		{"PERF018", `pkgs: lib: with pkgs; with lib; [ hello ]`},
		{"PERF019", `rec { a = 1; b = 2; }`},
		{"PERF020", `builtins.readDir ./.`},
		{"PERF021", `xs: map (k: (builtins.fromJSON (builtins.readFile ./data.json)).${k}) xs`},
		{"PERF022", `{ stdenv }: stdenv.mkDerivation rec { pname = "foo"; version = "1"; name = "${pname}-${version}"; }`},
		{"PERF023", `{ lib }: xs: lib.flatten (map (x: [ x (x + 1) ]) xs)`},
		{"PERF023", `{ lib }: lib.flatten [ [ 1 2 ] [ 3 4 ] ]`},
		{"PERF024", `s: builtins.replaceStrings ["a"] ["b"] (builtins.replaceStrings ["c"] ["d"] s)`},
		{"PERF025", `let go = xs: if xs == [] then 0 else builtins.head xs + go (builtins.tail xs); in go`},
		{"PERF026", `{ lib }: xs: lib.foldl (acc: x: acc + x) 0 xs`},
		{"PERF027", `xs: builtins.length xs == 0`},
		{"PERF028", `xs: builtins.foldl' (acc: x: acc || x) false xs`},
		{"PERF028", `{ lib }: xs: builtins.foldl' lib."or" false xs`},
		{"PERF029", `s: builtins.map (k: s.${k}) (builtins.attrNames s)`},
		{"PERF030", `{ lib }: s: lib.mapAttrsToList (_: v: v + 1) s`},
		{"PERF030", `s: builtins.attrValues (builtins.mapAttrs (_: v: v + 1) s)`},
	}

	for _, tc := range positives {
		t.Run("pos_"+tc.rule, func(t *testing.T) {
			diags := lintString(t, tc.src)
			if !hasRule(diags, tc.rule) {
				t.Errorf("expected %s for %q, got %+v", tc.rule, tc.src, diags)
			}
		})
	}

	negatives := []struct {
		rule string
		src  string
	}{
		{"PERF005", `xs: builtins.filter (x: builtins.elem x [ "a" "b" "c" ]) xs`},
		{"PERF016", `{ stdenv, lib }: stdenv.mkDerivation { name = "x"; src = lib.cleanSource ./.; }`},
		{"PERF018", `pkgs: with pkgs; [ git vim curl ]`},
		{"PERF019", `rec { a = 1; b = a + 2; }`},
		{"PERF020", `builtins.readDir ./modules`},
		{"PERF021", `{ pkgs, lib, ... }: let cfg = builtins.fromJSON (builtins.readFile ./data.json); in cfg`},
		{"PERF022", `{ stdenv }: stdenv.mkDerivation (finalAttrs: { pname = "foo"; version = "1"; name = "${finalAttrs.pname}-${finalAttrs.version}"; })`},
		{"PERF030", `{ lib }: s: lib.mapAttrsToList (k: v: "${k}=${toString v}") s`},
	}

	for _, tc := range negatives {
		t.Run("neg_"+tc.rule, func(t *testing.T) {
			diags := lintString(t, tc.src)
			if hasRule(diags, tc.rule) {
				t.Errorf("unexpected false positive %s for %q", tc.rule, tc.src)
			}
		})
	}
}

func TestSuppressions(t *testing.T) {
	src := `
# nixperf: ignore[PERF019]
let a = rec { x = 1; };
    b = rec { y = 2; }; # nixperf: ignore[unnecessary-rec]
    c = rec { z = 3; };
in [ a b c ]
`
	diags := lintString(t, src)
	if len(diags) != 1 || diags[0].Line != 5 {
		t.Fatalf("expected only line 5 finding, got %+v", diags)
	}

	fileSuppressed := "# nixperf: ignore-file[PERF019]\nrec { x = 1; }\n"
	if got := lintString(t, fileSuppressed); len(got) != 0 {
		t.Fatalf("expected file suppression to silence PERF019, got %+v", got)
	}
}

func TestDeterministicAutoFixesPreserveNixSemantics(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	// Each snippet is a self-contained Nix expression that evaluates to a JSON-serializable value.
	cases := []struct {
		name          string
		rule          string
		expr          string
		includeUnsafe bool
	}{
		{
			name: "PERF001_map",
			rule: "PERF001",
			expr: `let xs = [ 1 2 3 4 ]; in builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [] xs`,
		},
		{
			name: "PERF001_concatMap",
			rule: "PERF001",
			expr: `let xs = [ 1 2 3 ]; in builtins.foldl' (acc: x: acc ++ [ x (x + 10) ]) [] xs`,
		},
		{
			name: "PERF003_concatStrings",
			rule: "PERF003",
			expr: `let xs = [ "a" "b" "c" ]; in builtins.foldl' (acc: x: acc + x) "" xs`,
		},
		{
			name: "PERF003_concatStrings_expr",
			rule: "PERF003",
			expr: `let xs = [ "a" "b" "c" ]; in builtins.foldl' (acc: x: acc + (x + "!")) "" xs`,
		},
		{
			name: "PERF006_len_filter_eq_0",
			rule: "PERF006",
			expr: `let xs = [ 1 2 3 ]; in [ (builtins.length (builtins.filter (x: x > 5) xs) == 0) (builtins.length (builtins.filter (x: x > 2) xs) > 0) (builtins.filter (x: x == 2) xs != []) ]`,
		},
		{
			name: "PERF008_concatLists_map",
			rule: "PERF008",
			expr: `let xs = [ 1 2 3 ]; in builtins.concatLists (builtins.map (x: [ x (x * 10) ]) xs)`,
		},
		{
			name: "PERF009_elem_attrNames",
			rule: "PERF009",
			expr: `let s = { a = 1; b = 2; }; in [ (builtins.elem "a" (builtins.attrNames s)) (builtins.elem "z" (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF010_listToAttrs_map_attrNames",
			rule: "PERF010",
			expr: `let s = { a = 1; b = 2; c = 3; }; in builtins.listToAttrs (map (k: { name = k; value = s.${k} * 10; }) (builtins.attrNames s))`,
		},
		{
			name: "PERF011_attrNames_empty",
			rule: "PERF011",
			expr: `let a = {}; b = { x = 1; }; in [ (builtins.length (builtins.attrNames a) == 0) (builtins.length (builtins.attrNames b) > 0) (builtins.attrNames a == []) ]`,
		},
		{
			name: "PERF012_genList_elemAt",
			rule: "PERF012",
			expr: `let xs = [ 10 20 30 ]; in builtins.genList (i: (builtins.elemAt xs i) + 5) (builtins.length xs)`,
		},
		{
			name: "PERF013_foldr_numeric",
			rule: "PERF013",
			expr: `let lib = { foldr = op: nul: list: let len = builtins.length list; fold' = n: if n == len then nul else op (builtins.elemAt list n) (fold' (n + 1)); in fold' 0; }; in lib.foldr (x: acc: x + acc) 0 [ 1 2 3 4 5 ]`,
		},
		{
			name: "PERF019_unnecessary_rec",
			rule: "PERF019",
			expr: `rec { a = 1; b = 2; c = 3; }`,
		},
		{
			name: "PERF023_lib_flatten",
			rule: "PERF023",
			expr: `let lib = { flatten = x: if builtins.isList x then builtins.concatMap lib.flatten x else [ x ]; }; in [ (lib.flatten (map (x: [ (x + 1) (x + 2) ]) [ 1 2 ])) (lib.flatten [ [ 1 2 ] [ 3 4 ] ]) ]`,
		},
		{
			name: "PERF028_foldl_or_and",
			rule: "PERF028",
			expr: `[ (builtins.foldl' (acc: x: acc || x > 2) false [ 1 2 3 ]) (builtins.foldl' (acc: x: acc && x > 0) true [ 1 2 3 ]) ]`,
		},
		{
			name: "PERF029_map_attrNames_getAttr",
			rule: "PERF029",
			expr: `let s = { a = 1; b = 2; c = 3; }; in [ (builtins.map (k: s.${k}) (builtins.attrNames s)) (builtins.map (k: builtins.getAttr k s) (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF030_mapAttrsToList_unused_key",
			rule: "PERF030",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); }; s = { a = 1; b = 2; }; in [ (lib.mapAttrsToList (_: v: v * 10) s) (builtins.attrValues (builtins.mapAttrs (_: v: v + 1) s)) ]`,
		},
		{
			name: "PERF008_concatLists_mapAttrsToList",
			rule: "PERF008",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); }; s = { a = 1; b = 2; }; in builtins.concatLists (lib.mapAttrsToList (_: v: [ v (v * 2) ]) s)`,
		},
		{
			name: "PERF011_attrValues_empty",
			rule: "PERF011",
			expr: `let a = {}; b = { x = 1; }; in [ (builtins.length (builtins.attrValues a) == 0) (builtins.length (builtins.attrValues b) != 0) (builtins.attrValues a == []) ]`,
		},
		{
			name: "PERF031_filterAttrs_removeAttrs",
			rule: "PERF031",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; b = 2; c = 3; }; ex = { b = true; }; in [ (lib.filterAttrs (k: _: k != "b") s) (lib.filterAttrs (k: _: !(builtins.elem k [ "a" "c" ])) s) (lib.filterAttrs (k: _: !(ex ? ${k})) s) ]`,
		},
		{
			name: "PERF032_filterAttrs_intersectAttrs",
			rule: "PERF032",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; b = 2; c = 3; }; keep = { a = 99; c = 99; d = 99; }; in [ (lib.filterAttrs (k: _: keep ? ${k}) s) (lib.filterAttrs (k: _: builtins.hasAttr k keep) s) (lib.filterAttrs (k: _: builtins.elem k [ "a" "c" ]) s) ]`,
		},
		{
			name: "PERF033_attrValues_attrNames_filterAttrs",
			rule: "PERF033",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; b = 2; c = 3; }; in [ (builtins.attrValues (lib.filterAttrs (_: v: v > 1) s)) (builtins.attrNames (lib.filterAttrs (k: _: k != "b") s)) ]`,
		},
		{
			name: "PERF034_mapAttrsPrime_same_key",
			rule: "PERF034",
			expr: `let lib = { nameValuePair = name: value: { inherit name value; }; mapAttrs' = f: set: builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs f set)); }; s = { a = 1; b = 2; }; in [ (lib.mapAttrs' (k: v: lib.nameValuePair k (v * 10)) s) (lib.mapAttrs' (name: value: { inherit name; value = value + 1; }) s) ]`,
		},
		{
			name: "PERF035_genAttrs_attrNames",
			rule: "PERF035",
			expr: `let lib = { genAttrs = names: f: builtins.listToAttrs (builtins.map (name: { inherit name; value = f name; }) names); }; s = { a = 1; b = 2; }; mk = k: "k-" + k; in [ (lib.genAttrs (builtins.attrNames s) (k: s.${k} + 10)) (lib.genAttrs (builtins.attrNames s) mk) ]`,
		},
		{
			name: "PERF036_any_eq_all_neq",
			rule: "PERF036",
			expr: `let xs = [ "a" "b" "c" ]; in [ (builtins.any (x: x == "b") xs) (builtins.any (x: "z" == x) xs) (builtins.all (x: x != "z") xs) (builtins.all (x: "b" != x) xs) ]`,
		},
		{
			name: "PERF037_elem_any_all_of_map",
			rule: "PERF037",
			expr: `let xs = [ { n = "a"; ok = true; } { n = "b"; ok = false; } ]; isB = x: x == "b"; in [ (builtins.elem "b" (builtins.map (e: e.n) xs)) (builtins.any (x: x) (builtins.map (e: e.ok) xs)) (builtins.all (x: x) (builtins.map (e: e.ok) xs)) (builtins.any isB (builtins.map (e: e.n) xs)) ]`,
		},
		{
			name: "PERF038_chained_list_concat",
			rule: "PERF038",
			expr: `let f = x: [ x ]; a = [ 1 ]; in a ++ f 2 ++ [ 3 ] ++ f 4 ++ [ 5 ] ++ f 6 ++ [ 7 ]`,
		},
		{
			name: "PERF039_subtract_intersect_attrNames",
			rule: "PERF039",
			expr: `let lib = { subtractLists = e: builtins.filter (x: !(builtins.elem x e)); intersectLists = e: builtins.filter (x: builtins.elem x e); }; s = { a = 1; c = 3; }; xs = [ "a" "b" "c" 42 ]; in [ (lib.subtractLists (builtins.attrNames s) xs) (lib.intersectLists (builtins.attrNames s) xs) ]`,
		},
		{
			name: "PERF040_map_of_range",
			rule: "PERF040",
			expr: `let lib = { range = first: last: if first > last then [ ] else builtins.genList (n: first + n) (last - first + 1); }; xs = [ 10 20 30 ]; in [ (builtins.map (i: i * 2) (lib.range 0 4)) (builtins.map (i: i + 1) (lib.range 0 (builtins.length xs - 1))) ]`,
		},
		{
			name: "PERF041_head_of_reverseList",
			rule: "PERF041",
			expr: `let lib = { reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; last = xs: builtins.elemAt xs (builtins.length xs - 1); }; xs = [ "a" "b" "c" ]; in [ (builtins.head (lib.reverseList xs)) (builtins.head (lib.reverseList [ 1 2 3 ])) ]`,
		},
		{
			name: "PERF042_concatStrings_intersperse",
			rule: "PERF042",
			expr: `let lib = { concatStrings = builtins.concatStringsSep ""; intersperse = sep: list: let len = builtins.length list; in if len < 2 then list else builtins.genList (i: if i / 2 * 2 == i then builtins.elemAt list (i / 2) else sep) (2 * len - 1); }; in lib.concatStrings (lib.intersperse ", " [ "a" "b" "c" ])`,
		},
		{
			name: "PERF043_filter_of_filter",
			rule: "PERF043",
			expr: `let xs = [ 1 2 3 4 5 6 ]; gt2 = n: n > 2; in [ (builtins.filter (x: x < 5) (builtins.filter (x: x > 1) xs)) (builtins.filter (x: x < 6) (builtins.filter gt2 xs)) ]`,
		},
		{
			name: "PERF045_static_attr_path_helpers",
			rule: "PERF045",
			expr: `let lib = {
  attrByPath = attrPath: default: set:
    let go = i: cur: if i == builtins.length attrPath then cur else let k = builtins.elemAt attrPath i; in if builtins.isAttrs cur && builtins.hasAttr k cur then go (i + 1) cur.${k} else default; in go 0 set;
  hasAttrByPath = attrPath: set:
    let go = i: cur: if i == builtins.length attrPath then true else let k = builtins.elemAt attrPath i; in if builtins.isAttrs cur && builtins.hasAttr k cur then go (i + 1) cur.${k} else false; in go 0 set;
  getAttrFromPath = attrPath: set:
    builtins.foldl' (acc: k: acc.${k}) set attrPath;
  setAttrByPath = attrPath: value:
    let go = i: if i == builtins.length attrPath then value else { ${builtins.elemAt attrPath i} = go (i + 1); }; in go 0;
}; s = { a = { "b.c" = { "or" = 42; }; }; n = null; }; in [ (lib.attrByPath [ "a" "b.c" "or" ] 0 s) (lib.attrByPath [ "n" "x" ] (1 + 2) s) (lib.hasAttrByPath [ "a" "b.c" ] s) (lib.hasAttrByPath [ "n" "x" ] s) (lib.getAttrFromPath [ "a" "b.c" "or" ] s) (lib.setAttrByPath [ "a" "b.c" ] 99) ]`,
		},
		{
			name: "PERF046_foldlAttrs_unused_key",
			rule: "PERF046",
			expr: `let lib = { foldlAttrs = f: init: set: builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set); }; s = { a = 1; b = 2; c = 3; }; in lib.foldlAttrs (acc: _: v: acc + v) 0 s`,
		},
		{
			name: "PERF001_foldlAttrs_quad_concat",
			rule: "PERF001",
			expr: `let lib = { foldlAttrs = f: init: set: builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set); mapAttrsToList = f: set: builtins.attrValues (builtins.mapAttrs f set); }; s = { a = 1; b = 2; }; in [ (lib.foldlAttrs (acc: _: v: acc ++ [ (v * 2) ]) [] s) (lib.foldlAttrs (acc: k: v: acc ++ [ "${k}=${toString v}" ]) [] s) (lib.foldlAttrs (acc: _: v: acc ++ [ v (v + 1) ]) [] s) ]`,
		},
		{
			name: "PERF002_foldlAttrs_quad_update",
			rule: "PERF002",
			expr: "let lib = {\n  foldlAttrs = f: init: set: builtins.foldl' (acc: name: f acc name set.${name}) init (builtins.attrNames set);\n  mapAttrsToList = f: set: builtins.attrValues (builtins.mapAttrs f set);\n  # nixperf: ignore[PERF002]\n  mergeAttrsList = list: builtins.foldl' (a: b: a // b) {} list;\n}; s = { a = 1; b = 2; }; in lib.foldlAttrs (acc: k: v: acc // { \"x_${k}\" = v; }) {} s",
		},
		{
			name: "PERF047_concatMapAttrsStringSep_unused_key",
			rule: "PERF047",
			expr: `let lib = { concatMapAttrsStringSep = sep: f: set: builtins.concatStringsSep sep (builtins.attrValues (builtins.mapAttrs f set)); }; s = { a = "x"; b = "y"; }; in [ (lib.concatMapAttrsStringSep "," (_: v: v + "!") s) (lib.concatMapAttrsStringSep "-" (_: v: v) s) ]`,
		},
		{
			name: "PERF048_concatMap_singleton_and_filter",
			rule: "PERF048",
			expr: `let lib = { optional = cond: elem: if cond then [ elem ] else [ ]; }; xs = [ 1 2 3 4 5 ]; in [ (builtins.concatMap (x: [ (x * 2) ]) xs) (builtins.concatMap (x: if x > 2 then [ x ] else [ ]) xs) (builtins.concatMap (x: if x > 2 then [ ] else [ x ]) xs) (builtins.concatMap (x: lib.optional (x > 2) x) xs) (builtins.concatMap (x: lib.optional (x > 2) (x + 10)) xs) ]`,
		},
		{
			name: "PERF049_identity_concatMapStrings",
			rule: "PERF049",
			expr: `let lib = { id = x: x; concatMapStringsSep = sep: f: list: builtins.concatStringsSep sep (builtins.map f list); concatMapStrings = f: list: builtins.concatStringsSep "" (builtins.map f list); }; xs = [ "a" "b" "c" ]; in [ (lib.concatMapStringsSep "," (x: x) xs) (lib.concatMapStringsSep ":" lib.id xs) (lib.concatMapStrings (x: x) xs) ]`,
		},
		{
			name: "PERF050_intersect_subtract_empty",
			rule: "PERF050",
			expr: `let lib = { intersectLists = e: builtins.filter (x: builtins.elem x e); subtractLists = e: builtins.filter (x: !(builtins.elem x e)); }; a = [ "x" "y" ]; b = [ "y" "z" ]; c = [ "w" ]; in [ (lib.intersectLists a b == []) (lib.intersectLists a b != []) (lib.intersectLists a c == []) (lib.subtractLists a [ "x" ] == []) (lib.subtractLists a b != []) ]`,
		},
		{
			name: "PERF051_count_zero_check",
			rule: "PERF051",
			expr: `let lib = { count = pred: builtins.foldl' (c: x: if pred x then c + 1 else c) 0; }; xs = [ 1 2 3 ]; in [ (lib.count (x: x > 2) xs > 0) (lib.count (x: x > 5) xs == 0) (lib.count (x: x == 2) xs != 0) (lib.count (x: x == 2) xs >= 1) (lib.count (x: x > 5) xs < 1) ]`,
		},
		{
			name: "PERF052_reverseList_of_sort",
			rule: "PERF052",
			expr: `let lib = { reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; }; xs = [ 3 1 4 1 5 9 ]; in [ (lib.reverseList (builtins.sort (a: b: a < b) xs)) (lib.reverseList (builtins.sort builtins.lessThan xs)) ]`,
		},
		{
			name: "PERF053_fold_removeAttrs",
			rule: "PERF053",
			expr: `let s = { a = 1; b = 2; c = 3; d = 4; }; keys = [ "a" "c" "z" ]; in builtins.foldl' (acc: k: builtins.removeAttrs acc [ k ]) s keys`,
		},
		{
			name: "PERF054_redundant_unique",
			rule: "PERF054",
			expr: `let lib = { unique = builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) []; }; s = { b = 2; a = 1; }; in [ (lib.unique (builtins.attrNames s)) (lib.unique (lib.unique [ 1 2 1 3 ])) ]`,
		},
		{
			name: "PERF055_cubic_unique_in_fold",
			rule: "PERF055",
			expr: `let lib = { unique = builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) []; }; xs = [ [ 1 2 ] [ 2 3 ] [ 1 4 ] ]; in builtins.foldl' (acc: x: lib.unique (acc ++ x)) [] xs`,
		},
		{
			name: "PERF056_mapAttrsToList_filterAttrs_unused_key",
			rule: "PERF056",
			expr: `let lib = { mapAttrsToList = f: set: builtins.attrValues (builtins.mapAttrs f set); filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; b = 2; c = 3; }; in [ (lib.mapAttrsToList (_: v: v * 10) (lib.filterAttrs (_: v: v > 1) s)) (lib.mapAttrsToList (_: v: v) (lib.filterAttrs (_: v: v > 1) s)) ]`,
		},
		{
			name: "PERF057_listToAttrs_nameValuePair",
			rule: "PERF057",
			expr: `let lib = { nameValuePair = name: value: { inherit name value; }; }; xs = [ "a" "b" ]; in builtins.listToAttrs (builtins.map (x: lib.nameValuePair x (x + "!")) xs)`,
		},
		{
			name:          "PERF058_map_attr_filter_hasAttr_unsafe",
			rule:          "PERF058",
			includeUnsafe: true,
			expr:          `let xs = [ { a = 1; } { b = 2; } { a = 3; } ]; in builtins.map (x: x.a) (builtins.filter (x: x ? a) xs)`,
		},
		{
			name: "PERF030_identity_key_and_val",
			rule: "PERF030",
			expr: `let lib = { mapAttrsToList = f: set: builtins.attrValues (builtins.mapAttrs f set); }; s = { a = 1; b = 2; }; in [ (lib.mapAttrsToList (k: _: k) s) (lib.mapAttrsToList (_: v: v) s) ]`,
		},
		{
			name: "PERF023_flatten_mapAttrsToList",
			rule: "PERF023",
			expr: `let lib = { flatten = x: if builtins.isList x then builtins.concatMap lib.flatten x else [ x ]; mapAttrsToList = f: set: builtins.attrValues (builtins.mapAttrs f set); }; s = { a = 1; b = 2; }; in [ (lib.flatten (lib.mapAttrsToList (_: v: [ (v + 1) (v * 2) ]) s)) (lib.flatten (lib.mapAttrsToList (k: v: [ k (toString v) ]) s)) ]`,
		},
		{
			name: "PERF059_head_of_tail_drop_and_last_reverse",
			rule: "PERF059",
			expr: `let lib = { drop = n: list: builtins.genList (i: builtins.elemAt list (i + n)) (builtins.length list - n); reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; last = xs: builtins.elemAt xs (builtins.length xs - 1); }; xs = [ 10 20 30 40 ]; in [ (builtins.head (builtins.tail xs)) (builtins.head (lib.drop 2 xs)) (builtins.elemAt (lib.drop 1 xs) 2) (lib.last (lib.reverseList xs)) ]`,
		},
		{
			name: "PERF060_filter_of_unique",
			rule: "PERF060",
			expr: `let lib = { unique = builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) []; }; xs = [ "" "a" "" "b" "a" "" ]; in builtins.filter (x: x != "") (lib.unique xs)`,
		},
		{
			name: "PERF061_mergeAttrsList_small",
			rule: "PERF061",
			expr: `let lib = { mergeAttrsList = list: builtins.foldl' (a: b: a // b) {} list; }; a = { x = 1; y = 2; }; b = { y = 3; z = 4; }; c = { z = 5; w = 6; }; in [ (lib.mergeAttrsList [ a ]) (lib.mergeAttrsList [ a b ]) (lib.mergeAttrsList [ a b c ]) ]`,
		},
		{
			name: "PERF062_imap_unused_index",
			rule: "PERF062",
			expr: `let lib = { imap0 = f: list: builtins.genList (n: f n (builtins.elemAt list n)) (builtins.length list); imap1 = f: list: builtins.genList (n: f (n + 1) (builtins.elemAt list n)) (builtins.length list); }; xs = [ 1 2 3 ]; in [ (lib.imap0 (_: v: v * 2) xs) (lib.imap1 (_: v: v + 1) xs) ]`,
		},
		{
			name: "PERF063_any_elem_over_attrNames",
			rule: "PERF063",
			expr: `let s = { a = 1; b = 2; }; banned1 = [ "z" "b" ]; banned2 = [ 1 "x" ]; in [ (builtins.any (k: builtins.elem k banned1) (builtins.attrNames s)) (builtins.any (k: builtins.elem k banned2) (builtins.attrNames s)) (builtins.any (k: builtins.elem k [ "a" "z" ]) (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF064_lib_remove",
			rule: "PERF064",
			expr: `let lib = { remove = e: builtins.filter (x: x != e); }; x = "b"; in [ (lib.remove "" [ "a" "" "b" ]) (lib.remove x [ "a" "b" "c" ]) ]`,
		},
		{
			name: "PERF066_overrideExisting",
			rule: "PERF066",
			expr: `let lib = { overrideExisting = a: b: builtins.mapAttrs (name: value: b.${name} or value) a; }; a = { x = 1; y = 2; }; b = { y = 20; z = 30; }; in lib.overrideExisting a b`,
		},
		{
			name: "PERF057_mapAttrsPrime_nameValuePair",
			rule: "PERF057",
			expr: `let lib = { nameValuePair = name: value: { inherit name value; }; mapAttrs' = f: set: builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs f set)); }; s = { a = 1; b = 2; }; in lib.mapAttrs' (k: v: lib.nameValuePair "x_${k}" (v + 1)) s`,
		},
		{
			name: "PERF028_foldr_bool",
			rule: "PERF028",
			expr: `let lib = { foldr = op: nul: list: let len = builtins.length list; go = n: if n == len then nul else op (builtins.elemAt list n) (go (n + 1)); in go 0; }; xs = [ { ok = false; } { ok = true; } ]; in [ (lib.foldr (x: acc: acc || x.ok) false xs) (lib.foldr (x: acc: x.ok && acc) true xs) ]`,
		},
		{
			name: "PERF001_fold_concatLists",
			rule: "PERF001",
			expr: `let xs = [ [ 1 2 ] [ 3 4 ] ]; in builtins.foldl' (acc: x: builtins.concatLists [ acc x ]) [] xs`,
		},
		{
			name: "PERF036_any_eq_attrNames_direct_hasAttr",
			rule: "PERF036",
			expr: `let s = { a = 1; b = 2; }; in [ (builtins.any (k: k == "b") (builtins.attrNames s)) (builtins.all (k: k != "z") (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF033_all_four_combos",
			rule: "PERF033",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = true; b = false; c = true; }; m = { a = 1; b = 2; c = 3; }; mk = _: m; in [ (builtins.attrNames (lib.filterAttrs (_: v: v) s)) (builtins.attrNames (lib.filterAttrs (_: v: v > 1) m)) (builtins.attrNames (lib.filterAttrs (k: v: k != "a" && v > 1) m)) (builtins.attrNames (lib.filterAttrs (_: v: v > 1) (mk 0))) (builtins.attrValues (lib.filterAttrs (k: _: k != "b") m)) ]`,
		},
		{
			name: "PERF067_filterAttrs_of_filterAttrs",
			rule: "PERF067",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; b = 5; c = 15; d = 50; }; p = _: v: v > 2; in [ (lib.filterAttrs (_: v: v < 20) (lib.filterAttrs (_: v: v > 2) s)) (lib.filterAttrs (k: v: k != "b" && v < 20) (lib.filterAttrs p s)) ]`,
		},
		{
			name: "PERF068_optional_helpers_in_loop",
			rule: "PERF068",
			expr: `let lib = { optional = c: x: if c then [ x ] else [ ]; optionals = c: xs: if c then xs else [ ]; optionalAttrs = c: a: if c then a else { }; optionalString = c: s: if c then s else ""; }; xs = [ 1 2 3 ]; in [ (builtins.map (x: lib.optional (x > 1) (x + 1)) xs) (builtins.map (x: lib.optionals (x > 1) [ x ]) xs) (builtins.map (x: lib.optionalAttrs (x > 1) { v = x; }) xs) (builtins.map (x: lib.optionalString (x > 1) (toString x)) xs) ]`,
		},
		{
			name: "PERF069_pipe_redundant_and_fusable",
			rule: "PERF069",
			expr: `let lib = { pipe = builtins.foldl' (x: f: f x); filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (name: let v = set.${name}; in if pred name v then [ { inherit name; value = v; } ] else [ ]) (builtins.attrNames set)); unique = builtins.foldl' (acc: e: if builtins.elem e acc then acc else acc ++ [ e ]) []; reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; flatten = x: if builtins.isList x then builtins.concatMap lib.flatten x else [ x ]; }; xs = [ 3 1 4 1 5 9 2 ]; s = { a = 1; b = 5; c = 15; }; inc = x: x + 1; in [ (lib.pipe 42 [ ]) (lib.pipe 41 [ inc ]) (lib.pipe xs [ (builtins.filter (x: x > 1)) (builtins.filter (x: x < 6)) ]) (lib.pipe s [ (lib.filterAttrs (_: v: v > 1)) (lib.filterAttrs (_: v: v < 10)) ]) (lib.pipe xs [ lib.unique (builtins.filter (x: x > 2)) ]) (lib.pipe xs [ (builtins.sort (a: b: a < b)) lib.reverseList ]) (lib.pipe s [ (builtins.mapAttrs (_: v: v * 2)) builtins.attrValues ]) (lib.pipe [ { a = 1; } { b = 2; } ] [ (builtins.map builtins.attrNames) lib.flatten ]) ]`,
		},
		{
			name: "PERF023_flatten_map_attrNames",
			rule: "PERF023",
			expr: `let lib = { flatten = x: if builtins.isList x then builtins.concatMap lib.flatten x else [ x ]; }; xs = [ { a = 1; b = 2; } { c = 3; } ]; in lib.flatten (builtins.map builtins.attrNames xs)`,
		},
		{
			name: "PERF073_findFirst_null_check",
			rule: "PERF073",
			expr: `let lib = { findFirst = pred: default: list: let found = builtins.filter pred list; in if found == [ ] then default else builtins.head found; }; xs = [ "a" "b" "c" ]; objs = [ { name = "x"; } { name = "y"; } ]; in [ (lib.findFirst (x: x == "b") null xs != null) (lib.findFirst (x: x == "z") null xs == null) (lib.findFirst ({ name }: name == "y") null objs != null) (lib.findFirst ({ name }: name == "w") null objs == null) ]`,
		},
		{
			name: "PERF074_elem_singleton_and_empty",
			rule: "PERF074",
			expr: `let x = "ok"; in [ (builtins.elem x [ "ok" ]) (builtins.elem x [ "no" ]) (builtins.elem x [ ]) ]`,
		},
		{
			name: "PERF075_filter_nonnull_of_map_if",
			rule: "PERF075",
			expr: `let xs = [ 1 2 3 4 ]; objs = [ { a = 10; } { b = 20; } { a = 30; } ]; in [ (builtins.filter (x: x != null) (builtins.map (x: if x > 2 then x else null) xs)) (builtins.filter (x: x != null) (builtins.map (x: if x ? a then x else null) objs)) (builtins.filter (x: x != null) (builtins.map (x: if x > 2 then "v-${toString x}" else null) xs)) ]`,
		},
		{
			name: "PERF076_identity_collection_transforms",
			rule: "PERF076",
			expr: `let lib = { id = x: x; reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; attrVals = nameList: set: builtins.map (x: set.${x}) nameList; }; xs = [ 3 1 2 ]; s = { a = 1; b = 2; }; in [ (builtins.map (x: x) xs) (builtins.map lib.id xs) (builtins.mapAttrs (_: v: v) s) (builtins.concatLists [ xs ]) (builtins.length (builtins.map (x: x + 1) xs)) (builtins.length (builtins.sort (a: b: a < b) xs)) (builtins.length (lib.reverseList xs)) (lib.attrVals (builtins.attrNames s) s) ]`,
		},
		{
			name: "PERF082_types_either_order",
			rule: "PERF082",
			expr: `let lib = { types = { str = { check = builtins.isString; }; attrsOf = t: { check = x: builtins.isAttrs x && builtins.all t.check (builtins.attrValues x); }; either = t1: t2: { check = x: t1.check x || t2.check x; }; }; }; t = lib.types.either (lib.types.attrsOf lib.types.str) lib.types.str; in [ (t.check "hi") (t.check { a = "b"; }) (t.check 42) ]`,
		},
		{
			name: "PERF084_mkMerge_singleton_and_disjoint",
			rule: "PERF084",
			expr: `let lib = { mkMerge = xs: builtins.foldl' (a: b: a // b) {} xs; }; in [ (lib.mkMerge [ { x = 1; } ]) (lib.mkMerge [ { a = 1; } { b = 2; } { c = 3; } ]) ]`,
		},
		{
			name: "PERF085_recursiveUpdate_shallow_rhs",
			rule: "PERF085",
			expr: `let lib = { recursiveUpdate = lhs: rhs: lhs // builtins.mapAttrs (n: v: if builtins.isAttrs v && lhs ? ${n} && builtins.isAttrs lhs.${n} then lib.recursiveUpdate lhs.${n} v else v) rhs; }; base = { a = { nested = 1; }; keep = 10; }; in [ (lib.recursiveUpdate base { }) (lib.recursiveUpdate base { a = 42; b = "hi"; c = [ 1 2 ]; d = true; e = null; }) ]`,
		},
		{
			name: "PERF086_elem_large_static_list_in_filter_any_all",
			rule: "PERF086",
			expr: `let xs = [ "k0" "nope" "k11" 42 null "k5" ]; in [ (builtins.filter (x: builtins.elem x [ "k0" "k1" "k2" "k3" "k4" "k5" "k6" "k7" "k8" "k9" "k10" "k11" ]) xs) (builtins.filter (x: !(builtins.elem x [ "k0" "k1" "k2" "k3" "k4" "k5" "k6" "k7" "k8" "k9" "k10" "k11" ])) xs) (builtins.any (x: builtins.elem x [ "k0" "k1" "k2" "k3" "k4" "k5" "k6" "k7" "k8" "k9" "k10" "k11" ]) xs) (builtins.all (x: builtins.elem x [ "k0" "k1" "k2" "k3" "k4" "k5" "k6" "k7" "k8" "k9" "k10" "k11" ]) [ "k0" "k11" ]) ]`,
		},
		{
			name: "PERF094_eta_reducible_loop_callbacks",
			rule: "PERF094",
			expr: `let lib = { hasPrefix = p: s: builtins.substring 0 (builtins.stringLength p) s == p; removePrefix = p: s: if lib.hasPrefix p s then builtins.substring (builtins.stringLength p) (builtins.stringLength s) s else s; }; xs = [ "foo-1" "bar-2" "foo-3" ]; in [ (builtins.filter (s: lib.hasPrefix "foo" s) xs) (builtins.map (s: lib.removePrefix "foo-" s) xs) (builtins.map (x: builtins.toString x) [ 1 2 3 ]) (builtins.map (x: builtins.replaceStrings [ "a" ] [ "b" ] x) [ "ab" "ba" ]) (builtins.map (x: builtins.elemAt x 0) [ [ 1 2 ] [ 3 4 ] ]) ]`,
		},
		{
			name: "PERF095_single_attr_inherit_from_in_loop",
			rule: "PERF095",
			expr: `let xs = [ { sub = { a = 1; }; } { sub = { a = 2; }; } ]; in builtins.map (x: { inherit (x.sub) a; c = 9; }) xs`,
		},
		{
			name: "PERF096_chained_literal_attrset_update",
			rule: "PERF096",
			expr: `let base = { k = 0; }; in [ (base // { a = 1; } // { b = 2; } // { c = 3; }) ({ x = 1; } // { y = 2; }) ]`,
		},
		{
			name: "PERF097_unused_value_attrset_traversals",
			rule: "PERF097",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); foldlAttrs = f: init: s: builtins.foldl' (acc: k: f acc k s.${k}) init (builtins.attrNames s); concatMapAttrsStringSep = sep: f: s: builtins.concatStringsSep sep (builtins.attrValues (builtins.mapAttrs f s)); }; s = { a = 1; bb = 2; }; in [ (lib.mapAttrsToList (k: _: "x-${k}") s) (lib.mapAttrsToList (k: _: k) s) (builtins.concatLists (lib.mapAttrsToList (k: _: [ k "${k}2" ]) s)) (lib.foldlAttrs (acc: k: _: acc + builtins.stringLength k) 0 s) (lib.concatMapAttrsStringSep "," (k: _: "x-${k}") s) ]`,
		},
		{
			name: "PERF098_lib_foreach_over_map",
			rule: "PERF098",
			expr: `let lib = { forEach = xs: f: builtins.map f xs; }; in lib.forEach [ 1 2 3 ] (x: x * 2)`,
		},
		{
			name: "PERF099_concatStringsSep_literal_list",
			rule: "PERF099",
			expr: `let lib = { concatStrings = builtins.concatStringsSep ""; }; xs = [ "a" "b" ]; in [ (builtins.concatStringsSep "" [ "pre-" "mid" "-suf" ]) (lib.concatStrings [ "x" "y" ]) (builtins.map (x: builtins.concatStringsSep "-" [ "p" x "s" ]) xs) ]`,
		},
		{
			name: "PERF028_fold_if_then_true_else_acc",
			rule: "PERF028",
			expr: `let xs = [ 1 2 3 ]; in [ (builtins.foldl' (acc: x: if x == 2 then true else acc) false xs) (builtins.foldl' (acc: x: if x > 0 then acc else false) true xs) ]`,
		},
		{
			name: "PERF057_listToAttrs_concatMap_nameValuePair",
			rule: "PERF057",
			expr: `let lib = { nameValuePair = name: value: { inherit name value; }; }; xs = [ "a" "b" ]; in builtins.listToAttrs (builtins.concatMap (x: [ (lib.nameValuePair x 1) (lib.nameValuePair "${x}2" 2) ]) xs)`,
		},
		{
			name: "PERF076_double_reverse_take0_drop0_filter_true",
			rule: "PERF076",
			expr: `let lib = { reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; take = n: xs: builtins.genList (i: builtins.elemAt xs i) n; drop = n: xs: xs; filterAttrs = p: s: s; }; xs = [ 1 2 3 ]; s = { a = 1; }; in [ (lib.reverseList (lib.reverseList xs)) (lib.take 0 xs) (lib.drop 0 xs) (builtins.filter (_: true) xs) (lib.filterAttrs (_: _: true) s) (builtins.elem 2 (lib.reverseList xs)) ]`,
		},
		{
			name: "PERF101_sort_lambda_lessThan",
			rule: "PERF101",
			expr: `let xs = [ 5 1 4 2 3 ]; sortAsc = builtins.sort (a: b: a < b); in [ (builtins.sort (a: b: a < b) xs) (builtins.sort (a: b: builtins.lessThan a b) xs) (sortAsc xs) ]`,
		},
		{
			name: "PERF102_list_concat_in_elem_any_all_length",
			rule: "PERF102",
			expr: `let a = [ 1 2 ]; b = [ 3 4 ]; c = [ 5 ]; isEven = x: (x / 2) * 2 == x; in [ (builtins.elem 3 (a ++ b ++ c)) (!(builtins.elem 9 (a ++ b))) (builtins.any isEven (a ++ b)) (builtins.all builtins.isInt (a ++ b ++ c)) (builtins.length (a ++ b ++ c)) (2 * builtins.length (a ++ b)) ]`,
		},
		{
			name: "PERF103_lib_count_over_length_filter",
			rule: "PERF103",
			expr: `let lib = { count = pred: builtins.foldl' (c: x: if pred x then c + 1 else c) 0; }; xs = [ 1 2 3 4 5 ]; in [ (lib.count (x: x > 2) xs) (1 + lib.count (x: x < 4) xs) ]`,
		},
		{
			name: "PERF106_empty_let_in",
			rule: "PERF106",
			expr: `let f = x: x + 1; in [ (let in 42) (f (let in 1 + 2)) (let in { a = 1; }) ]`,
		},
		{
			name: "PERF039_both_attrNames_intersect_and_subtract",
			rule: "PERF039",
			expr: `let lib = { intersectLists = e: builtins.filter (x: builtins.elem x e); subtractLists = e: builtins.filter (x: !(builtins.elem x e)); }; a = { x = 1; y = 2; }; b = { y = 3; z = 4; }; in [ (lib.intersectLists (builtins.attrNames a) (builtins.attrNames b)) (lib.subtractLists (builtins.attrNames a) (builtins.attrNames b)) ]`,
		},
		{
			name: "PERF062_ifilter0_and_concatImapStrings_unused_idx",
			rule: "PERF062",
			expr: `let lib = { ifilter0 = f: xs: builtins.map (i: builtins.elemAt xs i) (builtins.filter (i: f i (builtins.elemAt xs i)) (builtins.genList (i: i) (builtins.length xs))); concatImapStrings = f: xs: builtins.concatStringsSep "" (builtins.genList (i: f (i + 1) (builtins.elemAt xs i)) (builtins.length xs)); concatImapStringsSep = sep: f: xs: builtins.concatStringsSep sep (builtins.genList (i: f (i + 1) (builtins.elemAt xs i)) (builtins.length xs)); }; in [ (lib.ifilter0 (_: v: v > 1) [ 1 2 3 ]) (lib.concatImapStrings (_: v: "x${v}") [ "a" "b" ]) (lib.concatImapStringsSep "," (_: v: "x${v}") [ "a" "b" ]) ]`,
		},
		{
			name: "PERF084_nested_mkMerge_flatten",
			rule: "PERF084",
			expr: `let lib = { mkMerge = contents: { _type = "merge"; inherit contents; }; }; evalMerge = x: if x._type or "" == "merge" then builtins.concatMap evalMerge x.contents else [ x ]; in evalMerge (lib.mkMerge [ { a = [ 1 ]; } (lib.mkMerge [ { a = [ 2 ]; } { a = [ 3 ]; } ]) ])`,
		},
		{
			name: "PERF113_mapAttrsPrime_of_filterAttrs_unused_key",
			rule: "PERF113",
			expr: `let lib = { mapAttrs' = f: s: builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs f s)); filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !(p k s.${k})) (builtins.attrNames s)); }; s = { a = { id = "x"; ok = true; }; b = { id = "y"; ok = false; }; }; in lib.mapAttrs' (_: v: { name = v.id; value = v.ok; }) (lib.filterAttrs (_: v: v.ok) s)`,
		},
		{
			name: "PERF114_redundant_nonempty_optional_guard",
			rule: "PERF114",
			expr: `let lib = { optionals = c: xs: if c then xs else [ ]; optionalString = c: s: if c then s else ""; optionalAttrs = c: s: if c then s else { }; }; xs = [ "a" "b" ]; empty = [ ]; s = "hi"; es = ""; m = { a = 1; }; em = { }; in [ (lib.optionals (xs != [ ]) xs) (lib.optionals (empty != [ ]) (builtins.map (x: x + "!") empty)) (lib.optionals (xs != [ ]) (builtins.map (x: x + "!") xs)) (lib.optionalString (s != "") s) (lib.optionalString (es != "") es) (lib.optionalString (xs != [ ]) (builtins.concatStringsSep "," xs)) (lib.optionalString (empty != [ ]) (builtins.concatStringsSep "," empty)) (lib.optionalAttrs (m != { }) m) (lib.optionalAttrs (em != { }) em) ]`,
		},
		{
			name: "PERF115_foldl_lambda_arith_over_builtin",
			rule: "PERF115",
			expr: `let xs = [ 1 2 3 4 ]; in [ (builtins.foldl' (a: b: a + b) 0 xs) (builtins.foldl' (a: b: a * b) 1 xs) ]`,
		},
		{
			name: "PERF116_nested_mkIf",
			rule: "PERF116",
			expr: `let lib = { mkIf = condition: content: { _type = "if"; inherit condition content; }; }; evalIf = x: if x._type or "" == "if" then (if x.condition then evalIf x.content else null) else x; in [ (evalIf (lib.mkIf true (lib.mkIf false { a = 1; }))) (evalIf (lib.mkIf (1 == 1 || 2 == 3) (lib.mkIf true { b = 2; }))) (evalIf (lib.mkIf false (lib.mkIf (throw "lazy") { c = 3; }))) ]`,
		},
		{
			name: "PERF117_getAttrs_static_list",
			rule: "PERF117",
			expr: `let lib = { getAttrs = names: attrs: builtins.listToAttrs (builtins.map (n: { name = n; value = attrs.${n}; }) names); }; s = { a = 1; "proxy-runtime" = 2; "or" = 3; extra = 4; }; in lib.getAttrs [ "a" "proxy-runtime" "or" ] s`,
		},
		{
			name: "PERF118_lib_foldAttrs_lazy_foldr",
			rule: "PERF118",
			expr: `let lib = { foldAttrs = op: nul: sets: builtins.zipAttrsWith (_: xs: let go = i: if i == builtins.length xs then nul else op (builtins.elemAt xs i) (go (i + 1)); in go 0) sets; }; in [ (lib.foldAttrs (x: acc: x ++ acc) [ ] [ { a = [ 1 ]; } { a = [ 2 ]; b = [ 3 ]; } ]) (lib.foldAttrs (x: acc: x + acc) 0 [ { a = 10; } { a = 20; } ]) ]`,
		},
		{
			name: "PERF119_lib_replaceString_over_builtins",
			rule: "PERF119",
			expr: `let lib = { replaceString = from: to: builtins.replaceStrings [ from ] [ to ]; }; in [ (lib.replaceString "-" "_" "a-b-c") (lib.replaceString "b" "B" (lib.replaceString "a" "A" "a-b-c")) ]`,
		},
		{
			name: "PERF120_lib_singleton_over_list_literal",
			rule: "PERF120",
			expr: `let lib = { singleton = x: [ x ]; }; in [ (lib.singleton 1) (lib.singleton (1 + 2)) ]`,
		},
		{
			name: "PERF033_attrNames_filterAttrs_fn_and_curried",
			rule: "PERF033",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; cond = k: v: v > 1; s = { a = 1; b = 2; c = 3; }; in [ (builtins.attrNames (lib.filterAttrs cond s)) (builtins.attrNames (lib.filterAttrs (_: v: v >= 2) s)) (builtins.attrNames (lib.filterAttrs (_: builtins.elem 2) { x = [ 1 ]; y = [ 2 ]; })) ]`,
		},
		{
			name: "PERF076_mapAttrs_keys_stringToCharacters_toString",
			rule: "PERF076",
			expr: `let lib = { stringToCharacters = s: builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s); }; s = { a = 1; b = 2; }; n = 1; in [ (builtins.attrNames (builtins.mapAttrs (_: v: v + 1) s)) (builtins.hasAttr "a" (builtins.mapAttrs (_: v: v + 1) s)) ((builtins.mapAttrs (_: v: v + 1) s) ? b) (builtins.length (lib.stringToCharacters "hello")) (builtins.toString "world") (builtins.toString "hi-${toString n}") ]`,
		},
		{
			name: "PERF125_concatMapAttrs_to_map_or_filter",
			rule: "PERF125",
			expr: `let lib = { concatMapAttrs = f: s: builtins.zipAttrsWith (_: xs: builtins.elemAt xs (builtins.length xs - 1)) (builtins.attrValues (builtins.mapAttrs f s)); optionalAttrs = c: x: if c then x else { }; filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; }; in [ (lib.concatMapAttrs (k: v: { ${k} = v + 10; }) s) (lib.concatMapAttrs (k: v: lib.optionalAttrs (v > 1) { ${k} = v; }) s) (lib.concatMapAttrs (k: v: if v > 1 then { ${k} = v * 2; } else { }) s) ]`,
		},
		{
			name: "PERF126_lib_boolToString_over_if",
			rule: "PERF126",
			expr: `let lib = { boolToString = b: if b then "true" else "false"; }; in [ (lib.boolToString true) (lib.boolToString (1 == 2)) ]`,
		},
		{
			name: "PERF127_lib_defaultTo_over_if",
			rule: "PERF127",
			expr: `let lib = { defaultTo = d: e: if e == null then d else e; }; cfg = { host = null; port = 8080; }; in [ (lib.defaultTo "localhost" cfg.host) (lib.defaultTo 80 cfg.port) ]`,
		},
		{
			name: "PERF128_length_splitString_infix_check",
			rule: "PERF128",
			expr: `let lib = { splitString = sep: s: builtins.filter builtins.isString (builtins.split sep s); hasInfix = inf: s: builtins.match ".*${inf}.*" s != null; }; in [ (builtins.length (lib.splitString "/" "a/b") > 1) (builtins.length (lib.splitString "/" "ab") == 1) (builtins.length (lib.splitString "/" "a/b") >= 2) (builtins.length (lib.splitString "/" "ab") < 2) (1 < builtins.length (lib.splitString "/" "a/b")) ]`,
		},
		{
			name: "PERF129_listToAttrs_mapAttrsToList",
			rule: "PERF129",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); nameValuePair = name: value: { inherit name value; }; }; s = { a = 1; b = 2; }; in [ (builtins.listToAttrs (lib.mapAttrsToList (k: v: { name = k; value = v + 1; }) s)) (builtins.listToAttrs (lib.mapAttrsToList (k: v: lib.nameValuePair "p-${k}" (v * 2)) s)) ]`,
		},
		{
			name: "PERF130_compareLists_with_compare",
			rule: "PERF130",
			expr: `let lib = { compare = a: b: if a < b then -1 else if a > b then 1 else 0; compareLists = cmp: a: b: if a == [ ] then (if b == [ ] then 0 else -1) else if b == [ ] then 1 else let r = cmp (builtins.head a) (builtins.head b); in if r == 0 then lib.compareLists cmp (builtins.tail a) (builtins.tail b) else r; }; in [ (lib.compareLists lib.compare [ 1 2 ] [ 1 3 ] < 0) (lib.compareLists lib.compare [ 1 2 ] [ 1 2 ] == 0) (lib.compareLists lib.compare [ 2 ] [ 1 9 ] > 0) (0 > lib.compareLists lib.compare [ 1 ] [ 2 ]) ]`,
		},
		{
			name: "PERF131_lib_isDerivation_in_loop",
			rule: "PERF131",
			expr: `let lib = { isDerivation = x: x.type or null == "derivation"; }; xs = [ { type = "derivation"; name = "a"; } { a = 1; } 42 null ]; in builtins.filter (x: lib.isDerivation x) xs`,
		},
		{
			name: "PERF133_mapAttrs_of_genAttrs",
			rule: "PERF133",
			expr: `let lib = { genAttrs = names: f: builtins.listToAttrs (builtins.map (n: { name = n; value = f n; }) names); mapAttrs' = f: s: builtins.listToAttrs (builtins.map (k: f k s.${k}) (builtins.attrNames s)); nameValuePair = name: value: { inherit name value; }; }; hosts = [ "alpha" "beta" ]; mkHost = h: "host-${h}"; in [ (builtins.mapAttrs (k: v: "${k}:${v}") (lib.genAttrs hosts mkHost)) (lib.mapAttrs' (n: lib.nameValuePair "nixos-${n}") (lib.genAttrs hosts mkHost)) ]`,
		},
		{
			name: "PERF076_noop_replaceStrings",
			rule: "PERF076",
			expr: `[ (builtins.replaceStrings [ ] [ ] "abc") (builtins.replaceStrings [ "x" ] [ "x" ] "xyz") ]`,
		},
		{
			name: "PERF134_any_eq_and_all_neq_over_elem",
			rule: "PERF134",
			expr: `let xs = [ "a" "b" "c" ]; in [ (builtins.any (x: x == "b") xs) (builtins.any (x: "z" == x) xs) (builtins.all (x: x != "z") xs) (builtins.all (x: "b" != x) xs) ]`,
		},
		{
			name: "PERF135_elem_of_map_over_any",
			rule: "PERF135",
			expr: `let xs = [ { name = "a"; } { name = "b"; } ]; in [ (builtins.elem "b" (builtins.map (x: x.name) xs)) (builtins.elem "z" (builtins.map (x: x.name) xs)) (builtins.elem "2" (builtins.map builtins.toString [ 1 2 3 ])) ]`,
		},
		{
			name: "PERF136_nested_filter_over_and",
			rule: "PERF136",
			expr: `let xs = [ 1 2 3 4 5 6 ]; in [ (builtins.filter (x: x < 5) (builtins.filter (x: x > 1) xs)) (builtins.filter (x: x != 3) (builtins.filter (x: x < 6) (builtins.filter (x: x > 1) xs))) ]`,
		},
		{
			name: "PERF137_nested_removeAttrs",
			rule: "PERF137",
			expr: `let s = { a = 1; b = 2; c = 3; d = 4; }; dyn = [ "c" ]; in [ (builtins.removeAttrs (builtins.removeAttrs s [ "a" ]) [ "b" ]) (builtins.removeAttrs (builtins.removeAttrs s [ "a" ]) dyn) ]`,
		},
		{
			name: "PERF138_concatLines_of_map_string",
			rule: "PERF138",
			expr: `let lib = { concatLines = xs: builtins.concatStringsSep "" (builtins.map (s: "${s}\n") xs); }; hosts = [ "a" "b" ]; in [ (lib.concatLines (builtins.map (h: "kdc = ${h}:88") hosts)) (lib.concatLines (builtins.map (h: "kdc = ${h}:88") [ ])) ]`,
		},
		{
			name: "PERF139_static_listToAttrs_literal",
			rule: "PERF139",
			expr: `let lib = { nameValuePair = name: value: { inherit name value; }; }; in [ (builtins.listToAttrs [ { name = "a"; value = 1; } { name = "or"; value = 2; } { name = "x.y"; value = 3; } ]) (builtins.listToAttrs [ (lib.nameValuePair "k1" 10) (lib.nameValuePair "k2" 20) ]) ]`,
		},
		{
			name: "PERF140_partition_single_side_over_filter",
			rule: "PERF140",
			expr: `let lib = { partition = p: xs: { right = builtins.filter p xs; wrong = builtins.filter (x: !(p x)) xs; }; }; isPos = x: x > 0; xs = [ (-1) 0 1 2 ]; in [ (lib.partition (x: x > 0) xs).right (lib.partition (x: x > 0) xs).wrong (lib.partition isPos xs).wrong ]`,
		},
		{
			name: "PERF030_curried_unused_key_mapAttrsToList",
			rule: "PERF030",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); }; s = { a = { x = 1; }; b = { x = 2; }; }; in lib.mapAttrsToList (_: builtins.getAttr "x") s`,
		},
		{
			name: "PERF141_redundant_hasPrefix_hasSuffix_before_remove",
			rule: "PERF141",
			expr: `let lib = { hasPrefix = p: s: builtins.substring 0 (builtins.stringLength p) s == p; removePrefix = p: s: if lib.hasPrefix p s then builtins.substring (builtins.stringLength p) (builtins.stringLength s) s else s; hasSuffix = suf: s: let ls = builtins.stringLength s; lu = builtins.stringLength suf; in ls >= lu && builtins.substring (ls - lu) lu s == suf; removeSuffix = suf: s: if lib.hasSuffix suf s then builtins.substring 0 (builtins.stringLength s - builtins.stringLength suf) s else s; }; p = { name = "pub-foo"; }; q = "bar.nix"; in [ (if lib.hasPrefix "pub-" p.name then lib.removePrefix "pub-" p.name else p.name) (if lib.hasSuffix ".nix" q then lib.removeSuffix ".nix" q else q) ]`,
		},
		{
			name: "PERF142_if_hasAttr_getAttr_over_or",
			rule: "PERF142",
			expr: `let tbl = { a = 1; "x.y" = 2; }; k = "a"; missing = "z"; in [ (if builtins.hasAttr k tbl then builtins.getAttr k tbl else 99) (if builtins.hasAttr missing tbl then builtins.getAttr missing tbl else 1 + 2) (if builtins.hasAttr "x.y" tbl then builtins.getAttr "x.y" tbl else 0) ]`,
		},
		{
			name: "PERF143_static_splitString_literal",
			rule: "PERF143",
			expr: `let lib = { splitString = sep: s: builtins.filter builtins.isString (builtins.split (builtins.replaceStrings ["."] ["\\."] sep) s); }; in [ (lib.splitString "." "a.b.c") (lib.splitString "." "a..b") (lib.splitString "." "") (builtins.map (lib.splitString ".") [ "ui.border" "ui.title" ]) ]`,
		},
		{
			name: "PERF144_lib_toList_known_type",
			rule: "PERF144",
			expr: `let lib = { toList = x: if builtins.isList x then x else [ x ]; }; in [ (lib.toList [ 1 2 ]) (lib.toList { a = 1; }) (lib.toList "hi") (lib.toList 42) ]`,
		},
		{
			name: "PERF145_optional_const_bool",
			rule: "PERF145",
			expr: `let lib = { optional = c: x: if c then [ x ] else [ ]; optionals = c: x: if c then x else [ ]; optionalAttrs = c: x: if c then x else { }; optionalString = c: x: if c then x else ""; }; in [ (lib.optional true 1) (lib.optional false 1) (lib.optionals true [ 1 2 ]) (lib.optionals false [ 1 2 ]) (lib.optionalAttrs true { a = 1; }) (lib.optionalAttrs false { a = 1; }) (lib.optionalString true "ok") (lib.optionalString false "no") ]`,
		},
		{
			name: "PERF001_foldr_concat_to_concatLists_map",
			rule: "PERF001",
			expr: `let lib = { foldr = op: nul: list: let len = builtins.length list; go = i: if i == len then nul else op (builtins.elemAt list i) (go (i + 1)); in go 0; concat = a: b: a ++ b; }; in [ (lib.foldr (x: acc: x ++ acc) [ ] [ [ 1 2 ] [ 3 ] ]) (lib.foldr (x: acc: [ (x * 10) ] ++ acc) [ ] [ 1 2 3 ]) (lib.foldr lib.concat [ ] [ [ 4 ] [ 5 6 ] ]) ]`,
		},
		{
			name: "PERF031_and_PERF032_filterAttrs_eq_or_neq_chains",
			rule: "PERF032",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; "x-y" = 4; }; in [ (lib.filterAttrs (k: _: k == "a") s) (lib.filterAttrs (k: _: k == "a" || k == "x-y") s) ]`,
		},
		{
			name: "PERF031_filterAttrs_and_neq_chain",
			rule: "PERF031",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; }; in lib.filterAttrs (k: _: k != "a" && k != "c") s`,
		},
		{
			name: "PERF059_head_of_take",
			rule: "PERF059",
			expr: `let lib = { take = n: xs: builtins.genList (builtins.elemAt xs) (if n < builtins.length xs then n else builtins.length xs); }; in builtins.head (lib.take 3 [ 10 20 30 40 ])`,
		},
		{
			name: "PERF146_static_stringToCharacters",
			rule: "PERF146",
			expr: `let lib = { stringToCharacters = s: builtins.genList (i: builtins.substring i 1 s) (builtins.stringLength s); }; in [ (lib.stringToCharacters "abc") (lib.stringToCharacters "") ]`,
		},
		{
			name: "PERF147_findFirstIndex_static_enum",
			rule: "PERF147",
			expr: `let lib = { lists.findFirstIndex = pred: def: xs: let len = builtins.length xs; go = i: if i == len then def else if pred (builtins.elemAt xs i) then i else go (i + 1); in go 0; }; m1 = "manual"; m2 = "missing"; m3 = null; in [ (lib.lists.findFirstIndex (x: x == m1) (-1) [ "auto" "manual" "off" ]) (lib.lists.findFirstIndex (x: x == m2) (-1) [ "auto" "manual" "off" ]) (lib.lists.findFirstIndex (x: x == m3) (-1) [ "auto" "manual" "off" ]) ]`,
		},
		{
			name: "PERF148_static_toLower_toUpper",
			rule: "PERF148",
			expr: `let lib = { toLower = builtins.replaceStrings [ "A" "B" "H" "E" "L" "O" ] [ "a" "b" "h" "e" "l" "o" ]; toUpper = builtins.replaceStrings [ "a" "b" "h" "e" "l" "o" ] [ "A" "B" "H" "E" "L" "O" ]; }; in [ (lib.toLower "HELLO-1") (lib.toUpper "hello-1") ]`,
		},
		{
			name: "PERF149_chained_same_cond_optionalAttrs",
			rule: "PERF149",
			expr: `let lib = { optionalAttrs = c: s: if c then s else { }; }; base = { z = 0; }; en = true; off = false; in [ (base // lib.optionalAttrs en { a = 1; } // lib.optionalAttrs en { b = 2; }) (lib.optionalAttrs off { a = 1; } // lib.optionalAttrs off { b = 2; }) ]`,
		},
		{
			name: "PERF150_double_idempotent_calls",
			rule: "PERF150",
			expr: `let lib = { flatten = x: if builtins.isList x then builtins.concatMap lib.flatten x else [ x ]; toLower = builtins.replaceStrings [ "A" "B" ] [ "a" "b" ]; toUpper = builtins.replaceStrings [ "a" "b" ] [ "A" "B" ]; trim = s: s; }; xs = [ [ 1 ] [ [ 2 ] ] ]; s = "Ab"; in [ (lib.flatten (lib.flatten xs)) (lib.flatten (lib.flatten (lib.flatten xs))) (lib.toLower (lib.toLower s)) (lib.toUpper (lib.toUpper s)) (lib.trim (lib.trim s)) ]`,
		},
		{
			name: "PERF048_concatMap_optionals_singleton",
			rule: "PERF048",
			expr: `let lib = { optionals = c: l: if c then l else [ ]; }; xs = [ 1 2 3 4 ]; in [ (builtins.concatMap (x: lib.optionals (x > 2) [ x ]) xs) (builtins.concatMap (x: lib.optionals (x > 2) [ (x * 10) ]) xs) ]`,
		},
		{
			name: "PERF041_elemAt_reverseList_zero",
			rule: "PERF041",
			expr: `let lib = { reverseList = xs: let l = builtins.length xs; in builtins.genList (n: builtins.elemAt xs (l - n - 1)) l; last = xs: builtins.elemAt xs (builtins.length xs - 1); }; xs = [ "a" "b" "c" ]; in [ (builtins.elemAt (lib.reverseList xs) 0) (builtins.elemAt (lib.reverseList [ 1 2 3 ]) 0) ]`,
		},
		{
			name: "PERF076_noop_removePrefix_removeSuffix_zero_sublist",
			rule: "PERF076",
			expr: `let lib = { removePrefix = p: s: s; removeSuffix = p: s: s; sublist = start: count: xs: builtins.genList (i: builtins.elemAt xs (start + i)) count; }; s = "hello"; xs = [ 1 2 3 ]; in [ (lib.removePrefix "" s) (lib.removeSuffix "" s) (lib.sublist 1 0 xs) ]`,
		},
		{
			name: "PERF151_lib_mergeAttrs_over_update",
			rule: "PERF151",
			expr: `let lib = { mergeAttrs = a: b: a // b; }; a = { x = 1; }; b = { y = 2; }; in [ (lib.mergeAttrs a b) (lib.mergeAttrs (if true then a else {}) b).y ]`,
		},
		{
			name: "PERF152_lib_replicate_over_genList",
			rule: "PERF152",
			expr: `let lib = { replicate = n: x: builtins.genList (_: x) n; }; in [ (lib.replicate 3 "a") (lib.replicate 0 1) ]`,
		},
		{
			name: "PERF153_lib_flip_full_application",
			rule: "PERF153",
			expr: `let lib = { flip = f: a: b: f b a; }; xs = [ 1 2 3 ]; sub = a: b: a - b; in [ (lib.flip builtins.map xs (x: x * 2)) (lib.flip sub 10 3) ]`,
		},
		{
			name: "PERF154_lib_id_const_applied",
			rule: "PERF154",
			expr: `let lib = { id = x: x; const = x: _: x; }; in [ (lib.id (1 + 2)) (lib.const "ok" "ignored") ]`,
		},
		{
			name: "PERF057_mapAttrsToList_and_loop_nameValuePair",
			rule: "PERF057",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); nameValuePair = name: value: { inherit name value; }; }; s = { a = 1; b = 2; }; xs = [ "x" "y" ]; in [ (lib.mapAttrsToList lib.nameValuePair s) (builtins.map (k: lib.nameValuePair k (k + "!")) xs) ]`,
		},
		{
			name: "PERF155_chained_same_cond_optionals",
			rule: "PERF155",
			expr: `let lib = { optionals = c: l: if c then l else [ ]; }; base = [ 0 ]; en = true; off = false; in [ (base ++ lib.optionals en [ 1 ] ++ lib.optionals en [ 2 3 ]) (lib.optionals off [ 1 ] ++ lib.optionals off [ 2 ]) ]`,
		},
		{
			name: "PERF156_concatLists_two_elem_literal",
			rule: "PERF156",
			expr: `let a = [ 1 2 ]; b = [ 3 4 ]; in [ (builtins.concatLists [ a b ]) (builtins.concatLists [ (if true then a else []) b ]) ]`,
		},
		{
			name: "PERF157_lib_min_max_in_loop",
			rule: "PERF157",
			expr: `let lib = { min = a: b: if a < b then a else b; max = a: b: if a > b then a else b; }; xs = [ 3 1 4 2 ]; in [ (builtins.foldl' (acc: x: lib.max acc x) 0 xs) (builtins.foldl' (acc: x: lib.min acc x) 99 xs) ]`,
		},
		{
			name: "PERF158_static_lib_range_and_toInt",
			rule: "PERF158",
			expr: `let lib = { range = a: b: if a > b then [] else builtins.genList (i: a + i) (b - a + 1); toInt = s: builtins.fromJSON s; toIntBase10 = s: builtins.fromJSON s; }; in [ (lib.range 1 4) (lib.range 5 2) (lib.toInt "42") (lib.toIntBase10 "-7") ]`,
		},
		{
			name: "PERF076_order_invariant_and_toString_int_empty_concatLists",
			rule: "PERF076",
			expr: `let lib = { unique = xs: xs; reverseList = xs: let l = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (l - i - 1)) l; }; xs = [ 3 1 2 ]; in [ (builtins.elem 2 (lib.unique xs)) (builtins.elem 2 (builtins.sort builtins.lessThan xs)) (builtins.any (x: x > 2) (lib.reverseList xs)) (builtins.all (x: x > 0) (builtins.sort builtins.lessThan xs)) (builtins.toString 42) (builtins.concatLists [ ]) ]`,
		},
		{
			name: "PERF159_lib_hasPrefix_static_in_loop",
			rule: "PERF159",
			expr: `let lib = { hasPrefix = p: s: builtins.substring 0 (builtins.stringLength p) s == p; }; xs = [ "foo-1" "bar-2" "foo-3" ]; in builtins.map (s: if lib.hasPrefix "foo-" s then 1 else 0) xs`,
		},
		{
			name: "PERF160_lib_concatLines_small_literal",
			rule: "PERF160",
			expr: `let lib = { concatLines = list: builtins.concatStringsSep "\n" list + (if list == [] then "" else "\n"); }; in [ (lib.concatLines [ ]) (lib.concatLines [ "a" "b" ]) ]`,
		},
		{
			name: "PERF161_chained_same_cond_optionalString_lit",
			rule: "PERF161",
			expr: `let lib = { optionalString = c: s: if c then s else ""; }; en = true; off = false; in [ ("head:" + lib.optionalString en "a" + lib.optionalString en "b") (lib.optionalString off "x" + lib.optionalString off "y") ]`,
		},
		{
			name: "PERF162_lib_intersperse_and_reverse_literal",
			rule: "PERF162",
			expr: `let lib = { intersperse = sep: list: let len = builtins.length list; in if len < 2 then list else builtins.genList (i: if i / 2 * 2 == i then builtins.elemAt list (i / 2) else sep) (2 * len - 1); reverseList = xs: let l = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (l - i - 1)) l; }; in [ (lib.intersperse "," [ "a" "b" "c" ]) (lib.reverseList [ 1 2 3 ]) ]`,
		},
		{
			name: "PERF085_recursiveUpdate_empty_lhs",
			rule: "PERF085",
			expr: `let lib = { recursiveUpdate = a: b: a // b; }; x = { a = 1; }; in lib.recursiveUpdate { } x`,
		},
		{
			name: "PERF076_filter_false_empty_setops_and_or",
			rule: "PERF076",
			expr: `let lib = { filterAttrs = p: s: {}; subtractLists = a: b: b; intersectLists = a: b: []; and = a: b: a && b; or = a: b: a || b; }; xs = [ 1 2 ]; s = { a = 1; }; in [ (builtins.filter (_: false) xs) (lib.filterAttrs (_: _: false) s) (lib.subtractLists [ ] xs) (lib.intersectLists [ ] xs) (lib.and true false) (lib.or false true) ]`,
		},
		{
			name: "PERF163_mkIf_const_true_and_mkMerge_mkIf_false",
			rule: "PERF163",
			expr: `let lib = { mkIf = c: v: if c then v else {}; mkMerge = xs: builtins.foldl' (a: b: a // b) {} xs; }; in [ (lib.mkIf true { a = 1; }) (lib.mkMerge [ (lib.mkIf false { dead = 0; }) { b = 2; } ]) ]`,
		},
		{
			name: "PERF164_lib_hasSuffix_static_in_loop",
			rule: "PERF164",
			expr: `let lib = { hasSuffix = suf: s: let ls = builtins.stringLength s; lf = builtins.stringLength suf; in ls >= lf && builtins.substring (ls - lf) lf s == suf; }; xs = [ "a.nix" "a\nb.nix" "a.txt" "x[0]" "" ]; in builtins.map (s: [ (if lib.hasSuffix ".nix" s then 1 else 0) (if lib.hasSuffix "[0]" s then 1 else 0) ]) xs`,
		},
		{
			name: "PERF165_lib_hasInfix_static_in_loop",
			rule: "PERF165",
			expr: `let lib = { hasInfix = inf: s: builtins.match (".*" + inf + ".*") "${s}" != null; }; xs = [ "pool.ntp.org" "a\npool\nb" "server.local" "" ]; in builtins.map (s: if lib.hasInfix "pool" s then "p" else "s") xs`,
		},
		{
			name: "PERF166_filterAttrs_hasAttr_other_over_intersect",
			rule: "PERF166",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; }; other = { a = true; c = false; z = 9; }; in [ (lib.filterAttrs (k: _: other ? ${k}) s) (lib.filterAttrs (k: _: builtins.hasAttr k other) s) (lib.filterAttrs (k: _: !(other ? ${k})) s) (lib.filterAttrs (k: _: !(builtins.hasAttr k other)) s) ]`,
		},
		{
			name: "PERF167_genAttrs_small_static_list",
			rule: "PERF167",
			expr: `let lib = { genAttrs = names: f: builtins.listToAttrs (builtins.map (n: { name = n; value = f n; }) names); }; fn = s: s + "!"; in [ (lib.genAttrs [ ] fn) (lib.genAttrs [ "a" "b-c" ] fn) (lib.genAttrs [ "x" "y" ] (_: true)) ]`,
		},
		{
			name: "PERF168_composeManyExtensions_trivial",
			rule: "PERF168",
			expr: `let lib = { composeManyExtensions = exts: final: prev: builtins.foldl' (acc: ext: acc // ext final (prev // acc)) {} exts; }; ov = final: prev: { x = prev.x + 1; }; in [ ((lib.composeManyExtensions [ ]) {} { x = 1; }) ((lib.composeManyExtensions [ ov ]) {} { x = 1; }) ]`,
		},
		{
			name: "PERF170_nested_inline_map",
			rule: "PERF170",
			expr: `let xs = [ 1 2 3 ]; in [ (builtins.map (y: y + 1) (builtins.map (x: x * 2) xs)) (builtins.map (path: "-rpath " + path) (builtins.map (x: "/lib/${toString x}") xs)) ]`,
		},
		{
			name: "PERF171_nested_inline_mapAttrs",
			rule: "PERF171",
			expr: `let s = { a = 1; b = 2; }; in builtins.mapAttrs (k: v: "${k}=${toString (v + 1)}") (builtins.mapAttrs (k: v: v * 10) s)`,
		},
		{
			name: "PERF172_static_literal_list_index",
			rule: "PERF172",
			expr: `let lib = { last = xs: builtins.elemAt xs (builtins.length xs - 1); }; x = 42; in [ (builtins.head [ x 2 3 ]) (lib.last [ 1 2 x ]) (builtins.elemAt [ 10 x 30 ] 1) ]`,
		},
		{
			name: "PERF173_static_string_primop_fold",
			rule: "PERF173",
			expr: `let lib = { fixedWidthString = w: f: s: builtins.concatStringsSep "" (builtins.genList (_: f) (w - builtins.stringLength s)) + s; }; in [ (builtins.substring 1 3 "abcdef") (builtins.replaceStrings [ "a" "n" ] [ "o" "m" ] "banana") (lib.fixedWidthString 4 "0" "7") ]`,
		},
		{
			name: "PERF174_static_attrNames_literal",
			rule: "PERF174",
			expr: `[ (builtins.attrNames { }) (builtins.attrNames { z = 1; a = 2; "b-c" = 3; }) ]`,
		},
		{
			name: "PERF076_mapAttrs_empty_and_optional_cmp",
			rule: "PERF076",
			expr: `let lib = { optional = c: x: if c then [ x ] else [ ]; }; c1 = true; c2 = false; in [ (builtins.mapAttrs (_: v: v + 1) { }) (lib.optional c1 1 == [ ]) (lib.optional c2 1 != [ ]) ]`,
		},
		{
			name: "PERF175_complementary_optional_pair",
			rule: "PERF175",
			expr: `let lib = { optionalAttrs = c: s: if c then s else {}; optionals = c: l: if c then l else []; optionalString = c: s: if c then s else ""; }; c = true; d = false; in [ (lib.optionalAttrs c { a = 1; } // lib.optionalAttrs (!c) { b = 2; }) (lib.optionals (!d) [ 1 ] ++ lib.optionals d [ 2 ]) (lib.optionalString c "yes" + lib.optionalString (!c) "no") ]`,
		},
		{
			name: "PERF176_foldl_count_length",
			rule: "PERF176",
			expr: `let xs = [ "a" "b" "c" ]; in [ (builtins.foldl' (acc: _: acc + 1) 0 xs) (builtins.foldl' (acc: _: acc + 1) 10 xs) ]`,
		},
		{
			name: "PERF177_concatStringsSep_of_optional",
			rule: "PERF177",
			expr: `let lib = { optional = c: x: if c then [ x ] else []; }; c1 = true; c2 = false; in [ (builtins.concatStringsSep "," (lib.optional c1 "hi")) (builtins.concatStringsSep "," (lib.optional c2 "hi")) ]`,
		},
		{
			name: "PERF178_findFirst_eq_literal_over_elem",
			rule: "PERF178",
			expr: `let lib = { findFirst = p: d: xs: let f = builtins.filter p xs; in if f == [] then d else builtins.head f; }; xs = [ "a" "target" "b" ]; in [ (lib.findFirst (x: x == "target") null xs) (lib.findFirst (x: x == "missing") "def" xs) ]`,
		},
		{
			name: "PERF179_static_lib_versions_fold",
			rule: "PERF179",
			expr: `let lib = { versions = { major = v: builtins.elemAt (builtins.splitVersion v) 0; minor = v: builtins.elemAt (builtins.splitVersion v) 1; patch = v: builtins.elemAt (builtins.splitVersion v) 2; majorMinor = v: "${builtins.elemAt (builtins.splitVersion v) 0}.${builtins.elemAt (builtins.splitVersion v) 1}"; }; }; in [ (lib.versions.major "12.4.1") (lib.versions.minor "12.4.1") (lib.versions.patch "12.4.1") (lib.versions.majorMinor "12.4.1") ]`,
		},
		{
			name: "PERF180_elem_tiny_literal_list_in_loop",
			rule: "PERF180",
			expr: `let xs = [ "a" "b" "c" "d" ]; in [ (builtins.filter (x: builtins.elem x [ "a" "c" ]) xs) (builtins.filter (x: !(builtins.elem x [ "a" "b" "c" ])) xs) ]`,
		},
		{
			name: "PERF181_mapAttrsToList_filterAttrs_unused_value",
			rule: "PERF181",
			expr: `let lib = { mapAttrsToList = f: s: builtins.attrValues (builtins.mapAttrs f s); filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; }; in [ (lib.mapAttrsToList (k: _: k + "!") (lib.filterAttrs (k: _: k != "b") s)) (lib.mapAttrsToList (k: _: k) (lib.filterAttrs (k: _: k != "a") s)) ]`,
		},
		{
			name: "PERF182_static_trim_and_empty_string_builders",
			rule: "PERF182",
			expr: `let lib = { trim = s: "hello"; makeBinPath = xs: ""; makeLibraryPath = xs: ""; makeSearchPath = d: xs: ""; escapeShellArgs = xs: ""; }; in [ (lib.trim "  hello \n\t") (lib.makeBinPath [ ]) (lib.makeLibraryPath [ ]) (lib.makeSearchPath "bin" [ ]) (lib.escapeShellArgs [ ]) ]`,
		},
		{
			name: "PERF183_filterAttrs_key_only_of_mapAttrs",
			rule: "PERF183",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; c = 3; }; in lib.filterAttrs (k: _: k != "b") (builtins.mapAttrs (k: v: v * 10) s)`,
		},
		{
			name: "PERF184_filterAttrs_empty_check",
			rule: "PERF184",
			expr: `let lib = { filterAttrs = p: s: builtins.removeAttrs s (builtins.filter (k: !p k s.${k}) (builtins.attrNames s)); }; s = { a = 1; b = 2; }; in [ (lib.filterAttrs (k: _: k == "a") s == { }) (lib.filterAttrs (k: _: k == "z") s != { }) (lib.filterAttrs (_: v: v > 1) s == { }) ({ } != lib.filterAttrs (_: v: v > 1) s) ]`,
		},
		{
			name: "PERF185_attr_path_dynamic_literal_list",
			rule: "PERF185",
			expr: `let lib = { attrByPath = p: d: s: if p == [] then s else let k = builtins.head p; in if builtins.isAttrs s && builtins.hasAttr k s then lib.attrByPath (builtins.tail p) d s.${k} else d; hasAttrByPath = p: s: if p == [] then true else let k = builtins.head p; in builtins.isAttrs s && builtins.hasAttr k s && lib.hasAttrByPath (builtins.tail p) s.${k}; getAttrFromPath = p: s: if p == [] then s else lib.getAttrFromPath (builtins.tail p) s.${builtins.head p}; setAttrByPath = p: v: if p == [] then v else { ${builtins.head p} = lib.setAttrByPath (builtins.tail p) v; }; }; k = "a"; m = "missing"; s = { a = { b = 42; }; }; in [ (lib.attrByPath [ k "b" ] 0 s) (lib.attrByPath [ m ] 9 s) (lib.hasAttrByPath [ k "b" ] s) (lib.getAttrFromPath [ k "b" ] s) (lib.setAttrByPath [ k "b" ] 7) ]`,
		},
		{
			name: "PERF186_filter_attr_names_over_intersect",
			rule: "PERF186",
			expr: `let s = { a = 1; b = 2; c = 3; }; o = { b = 10; c = 20; d = 30; }; in [ (builtins.filter (k: builtins.hasAttr k o) (builtins.attrNames s)) (builtins.filter (k: o ? ${k}) (builtins.attrNames s)) (builtins.filter (k: builtins.elem k (builtins.attrNames o)) (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF187_imap0_unused_value",
			rule: "PERF187",
			expr: `let lib = { imap0 = f: xs: builtins.genList (i: f i (builtins.elemAt xs i)) (builtins.length xs); }; xs = [ "a" "b" "c" ]; in lib.imap0 (i: _: i * 10) xs`,
		},
		{
			name: "PERF188_concatLists_of_literal_lists",
			rule: "PERF188",
			expr: `let x = 1; in [ (builtins.concatLists [ [ x 2 ] [ 3 4 ] ]) (builtins.concatLists [ [ ] [ 5 ] [ 6 7 ] ]) ]`,
		},
		{
			name: "PERF189_static_remove_or_has_prefix_suffix",
			rule: "PERF189",
			expr: `let lib = { removePrefix = p: s: if p == "" then s else "hello"; removeSuffix = p: s: if p == "" then s else "default"; hasPrefix = p: s: true; hasSuffix = p: s: false; hasInfix = p: s: true; }; s = "abc"; in [ (lib.removePrefix "" s) (lib.removeSuffix "" s) (lib.removePrefix "pre-" "pre-hello") (lib.removeSuffix ".nix" "default.nix") (lib.hasPrefix "ab" "abcd") (lib.hasSuffix ".rs" "a.nix") (lib.hasInfix "bc" "abcd") ]`,
		},
		{
			name: "PERF190_constant_predicate_quantifier_and_sublist0",
			rule: "PERF190",
			expr: `let lib = { count = p: xs: builtins.length (builtins.filter p xs); sublist = s: c: xs: [ ]; }; xs = [ 1 2 3 ]; empty = [ ]; in [ (builtins.all (_: true) xs) (builtins.all (_: false) xs) (builtins.all (_: false) empty) (builtins.any (_: false) xs) (builtins.any (_: true) xs) (builtins.any (_: true) empty) (lib.count (_: true) xs) (lib.count (_: false) xs) (lib.sublist 1 0 xs) ]`,
		},
		{
			name: "PERF191_static_build_flag_helpers",
			rule: "PERF191",
			expr: `let lib = { cmakeBool = f: b: "-D${f}:BOOL=${if b then "TRUE" else "FALSE"}"; cmakeFeature = f: v: "-D${f}:STRING=${v}"; mesonBool = f: b: "-D${f}=${if b then "true" else "false"}"; mesonEnable = f: b: "-D${f}=${if b then "enabled" else "disabled"}"; mesonOption = f: v: "-D${f}=${v}"; enableFeature = b: f: "--${if b then "enable" else "disable"}-${f}"; enableFeatureAs = b: f: v: if b then "--enable-${f}=${v}" else "--disable-${f}"; withFeature = b: f: "--${if b then "with" else "without"}-${f}"; withFeatureAs = b: f: v: if b then "--with-${f}=${v}" else "--without-${f}"; }; in [ (lib.cmakeBool "TESTS" false) (lib.cmakeFeature "FOO" "bar") (lib.mesonBool "x" true) (lib.mesonEnable "docs" false) (lib.mesonOption "a" "b") (lib.enableFeature true "ssl") (lib.enableFeatureAs true "a" "b") (lib.withFeature false "x") (lib.withFeatureAs false "x" "y") ]`,
		},
		{
			name: "PERF192_fileset_unions_trivial",
			rule: "PERF192",
			expr: `let lib = { fileset = { empty = [ ]; union = a: b: a ++ b; unions = xs: builtins.concatLists xs; }; }; a = [ 1 ]; b = [ 2 ]; in [ (lib.fileset.unions [ ]) (lib.fileset.unions [ a b ]) ]`,
		},
		{
			name: "PERF193_static_versions_pad_and_fixed_width",
			rule: "PERF193",
			expr: `let lib = { versions = { pad = n: v: if v == "1.2" then "1.2.0" else "1.2.3"; }; fixedWidthNumber = w: n: "0007"; }; in [ (lib.versions.pad 3 "1.2") (lib.versions.pad 3 "1.2.3.4") (lib.fixedWidthNumber 4 7) ]`,
		},
		{
			name: "PERF194_static_getName_getVersion",
			rule: "PERF194",
			expr: `let lib = { getName = s: (builtins.parseDrvName s).name; getVersion = s: (builtins.parseDrvName s).version; }; in [ (lib.getName "foo-bar-1.2.3") (lib.getVersion "foo-bar-1.2.3") (lib.getName "plain") (lib.getVersion "plain") ]`,
		},
		{
			name: "PERF195_matchAttrs_shallow_literal",
			rule: "PERF195",
			expr: `let lib = { matchAttrs = p: s: builtins.isAttrs s && builtins.all (k: s ? ${k} && s.${k} == p.${k}) (builtins.attrNames p); }; s1 = { a = 1; b = "x"; c = 9; }; s2 = { a = 2; b = "x"; }; in [ (lib.matchAttrs { a = 1; b = "x"; } s1) (lib.matchAttrs { a = 1; b = "x"; } s2) ]`,
		},
		{
			name: "PERF196_lib_trivial_inline_helpers",
			rule: "PERF196",
			expr: `let lib = { boolToYesNo = b: if b then "yes" else "no"; mapNullable = f: x: if x == null then null else f x; concat = a: b: a ++ b; }; flag = true; v = 5; n = null; in [ (lib.boolToYesNo flag) (lib.boolToYesNo false) (lib.mapNullable (x: x + 1) v) (lib.mapNullable (x: x + 1) n) (lib.mapNullable (x: x + 1) null) (lib.concat [ 1 ] [ 2 3 ]) ]`,
		},
		{
			name: "PERF197_static_hex_and_end_slice_trivial",
			rule: "PERF197",
			expr: `let lib = { toHexString = n: "FF"; fromHexString = s: 255; takeEnd = n: xs: [ ]; dropEnd = n: xs: xs; }; xs = [ 1 2 3 ]; in [ (lib.toHexString 255) (lib.fromHexString "0xff") (lib.takeEnd 0 xs) (lib.dropEnd 0 xs) ]`,
		},
		{
			name: "PERF198_trivial_unique_and_uniqueStrings",
			rule: "PERF198",
			expr: `let lib = { unique = xs: xs; uniqueStrings = xs: xs; }; s = { a = 1; b = 2; }; in [ (lib.unique [ ]) (lib.unique [ 42 ]) (lib.uniqueStrings [ "a" ]) (lib.uniqueStrings (builtins.attrNames s)) ]`,
		},
		{
			name: "PERF199_identity_concatMap",
			rule: "PERF199",
			expr: `let lib = { id = x: x; }; xss = [ [ 1 2 ] [ 3 ] ]; in [ (builtins.concatMap (x: x) xss) (builtins.concatMap lib.id xss) ]`,
		},
		{
			name: "PERF200_empty_collection_combinators",
			rule: "PERF200",
			expr: `let lib = { genAttrs = xs: f: { }; filterAttrs = p: s: { }; mapAttrsToList = f: s: [ ]; mapAttrs' = f: s: { }; concatMapAttrs = f: s: { }; concatMapStrings = f: xs: ""; concatMapStringsSep = sep: f: xs: ""; foldr = f: init: xs: init; }; in [ (lib.genAttrs [ ] (k: k)) (lib.filterAttrs (k: v: true) { }) (lib.mapAttrsToList (k: v: k) { }) (lib.mapAttrs' (k: v: { name = k; value = v; }) { }) (lib.concatMapAttrs (k: v: { }) { }) (lib.concatMapStrings (x: x) [ ]) (lib.concatMapStringsSep "," (x: x) [ ]) (builtins.foldl' (a: b: a + b) 42 [ ]) (lib.foldr (a: b: a + b) 7 [ ]) (builtins.concatMap (x: [ x ]) [ ]) (builtins.filter (x: x > 0) [ ]) (builtins.any (x: x > 0) [ ]) (builtins.all (x: x > 0) [ ]) ]`,
		},
		{
			name: "PERF201_singleton_string_concatStringsSep",
			rule: "PERF201",
			expr: `let lib = { concatStrings = builtins.concatStringsSep ""; }; name = "world"; in [ (builtins.concatStringsSep "," [ "hello-${name}" ]) (lib.concatStrings [ "plain" ]) ]`,
		},
		{
			name: "PERF203_generators_toJSON_wrapper",
			rule: "PERF203",
			expr: `let lib = { generators = { toJSON = _: builtins.toJSON; }; }; in lib.generators.toJSON { } { a = 1; b = [ "x" ]; }`,
		},
		{
			name: "PERF204_static_escapeRegex_escapeXML",
			rule: "PERF204",
			expr: `let lib = { escapeRegex = s: "a\\.b\\[0]"; escapeXML = s: "a &lt; b &amp; &quot;c&quot;"; }; in [ (lib.escapeRegex "a.b[0]") (lib.escapeXML "a < b & \"c\"") ]`,
		},
		{
			name: "PERF205_static_versionOlder_versionAtLeast",
			rule: "PERF205",
			expr: `let lib = { versionOlder = a: b: builtins.compareVersions a b < 0; versionAtLeast = a: b: builtins.compareVersions a b >= 0; }; in [ (lib.versionOlder "1.2.3" "1.10.0") (lib.versionOlder "2.0" "1.9") (lib.versionOlder "1.0" "1.0.0") (lib.versionAtLeast "2.10.0" "2.2.0") (lib.versionAtLeast "1.2" "1.2") ]`,
		},
		{
			name: "PERF206_empty_builtin_partition_sort_groupby",
			rule: "PERF206",
			expr: `let x = 42; in [ (builtins.partition (v: v > 0) [ ]) (builtins.groupBy (v: v) [ ]) (builtins.sort builtins.lessThan [ ]) (builtins.sort builtins.lessThan [ x ]) ]`,
		},
		{
			name: "PERF207_static_showAttrPath",
			rule: "PERF207",
			expr: `let lib = { showAttrPath = xs: if xs == [] then "" else "a.\"b.c\".d"; }; in [ (lib.showAttrPath [ ]) (lib.showAttrPath [ "a" "b.c" "d" ]) ]`,
		},
		{
			name: "PERF208_static_baseNameOf_dirOf",
			rule: "PERF208",
			expr: `[ (builtins.baseNameOf "/etc/nixos/configuration.nix") (builtins.dirOf "/etc/nixos/configuration.nix") (builtins.dirOf "/foo") ]`,
		},
		{
			name: "PERF209_static_toJSON_and_typeOf",
			rule: "PERF209",
			expr: `[ (builtins.toJSON { }) (builtins.toJSON [ ]) (builtins.toJSON true) (builtins.toJSON null) (builtins.toJSON 42) (builtins.typeOf { a = 1; }) (builtins.typeOf [ 1 2 ]) ]`,
		},
		{
			name: "PERF211_static_literal_list_slice",
			rule: "PERF211",
			expr: `let lib = { take = n: xs: builtins.genList (i: builtins.elemAt xs i) (if n < builtins.length xs then n else builtins.length xs); drop = n: xs: builtins.genList (i: builtins.elemAt xs (i + n)) (if n < builtins.length xs then builtins.length xs - n else 0); init = xs: builtins.genList (i: builtins.elemAt xs i) (builtins.length xs - 1); }; x = 10; in [ (lib.take 2 [ x 1 2 3 ]) (lib.take 9 [ x 1 ]) (lib.drop 2 [ x 1 2 3 ]) (lib.drop 9 [ x 1 ]) (lib.init [ x 1 2 ]) ]`,
		},
		{
			name: "PERF212_trivial_naturalSort_sortOn",
			rule: "PERF212",
			expr: `let lib = { naturalSort = xs: xs; sortOn = f: xs: xs; }; x = "a"; in [ (lib.naturalSort [ ]) (lib.naturalSort [ x ]) (lib.sortOn (v: v) [ ]) (lib.sortOn (v: v) [ x ]) ]`,
		},
		{
			name: "PERF213_empty_zipAttrs_toShellVars",
			rule: "PERF213",
			expr: `let lib = { zipAttrs = xs: { }; zipAttrsWith = f: xs: { }; toShellVars = s: ""; }; in [ (lib.zipAttrs [ ]) (lib.zipAttrsWith (n: vs: vs) [ ]) (lib.toShellVars { }) ]`,
		},
		{
			name: "PERF214_static_charToInt",
			rule: "PERF214",
			expr: `let lib = { strings = { charToInt = c: if c == "A" then 65 else 97; }; }; in [ (lib.strings.charToInt "A") (lib.strings.charToInt "a") ]`,
		},
		{
			name: "PERF215_static_length_and_tail_literal_list",
			rule: "PERF215",
			expr: `let x = 10; in [ (builtins.length [ x 1 2 3 ]) (builtins.length [ ]) (builtins.tail [ x 1 2 ]) (builtins.tail [ x ]) ]`,
		},
		{
			name: "PERF216_static_attrValues_literal",
			rule: "PERF216",
			expr: `let x = 5; in [ (builtins.attrValues { b = 1 + 2; a = x; }) (builtins.attrValues { }) ]`,
		},
		{
			name: "PERF217_static_hasAttr_literal_set",
			rule: "PERF217",
			expr: `let x = 1; in [ ({ a = x; b = 2; } ? a) ({ a = x; b = 2; } ? c) (builtins.hasAttr "b" { a = x; b = 2; }) (builtins.hasAttr "z" { a = x; }) ]`,
		},
		{
			name: "PERF218_empty_genList_zero",
			rule: "PERF218",
			expr: `builtins.genList (i: i * 2) 0`,
		},
		{
			name: "PERF219_empty_recursive_attrset_ops",
			rule: "PERF219",
			expr: `let lib = { updateManyAttrsByPath = ups: s: s; filterAttrsRecursive = p: s: { }; mapAttrsRecursive = f: s: { }; mapAttrsRecursiveCond = c: f: s: { }; }; base = { a = 1; }; in [ (lib.updateManyAttrsByPath [ ] base) (lib.filterAttrsRecursive (_: _: true) { }) (lib.mapAttrsRecursive (_: v: v) { }) (lib.mapAttrsRecursiveCond (_: true) (_: v: v) { }) ]`,
		},
		{
			name: "PERF220_static_escape_helpers",
			rule: "PERF220",
			expr: `let lib = { escapeShellArg = s: "'${builtins.replaceStrings ["'"] ["'\\''"] s}'"; strings = { escapeNixString = s: builtins.replaceStrings ["$"] ["\\$"] (builtins.toJSON s); escapeNixIdentifier = s: if s == "hello" then s else builtins.replaceStrings ["$"] ["\\$"] (builtins.toJSON s); }; }; in [ (lib.escapeShellArg "two words") (lib.escapeShellArg "a'b") (lib.strings.escapeNixIdentifier "hello") (lib.strings.escapeNixIdentifier "if") (lib.strings.escapeNixIdentifier "a.b") (lib.strings.escapeNixString "x$y") ]`,
		},
		{
			name: "PERF221_static_sanitizeDerivationName",
			rule: "PERF221",
			expr: `let lib = { strings = { sanitizeDerivationName = s: if s == "my pkg+1.0" then "my-pkg+1.0" else if s == "...foo bar#baz" then "foo-bar-baz" else "unknown"; }; }; in [ (lib.strings.sanitizeDerivationName "my pkg+1.0") (lib.strings.sanitizeDerivationName "...foo bar#baz") (lib.strings.sanitizeDerivationName "...") ]`,
		},
		{
			name: "PERF182_empty_makeSearchPathOutput",
			rule: "PERF182",
			expr: `let lib = { makeSearchPathOutput = o: s: xs: ""; }; in lib.makeSearchPathOutput "bin" "bin" [ ]`,
		},
		{
			name: "PERF222_filterAttrs_single_key_eq",
			rule: "PERF222",
			expr: `let lib = { filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (n: if pred n set.${n} then [ { name = n; value = set.${n}; } ] else [ ]) (builtins.attrNames set)); }; s = { a = 1; "x.y" = 2; b = 3; }; in [ (lib.filterAttrs (k: _: k == "a") s) (lib.filterAttrs (k: _: "missing" == k) s) (lib.filterAttrs (k: _: k == "x.y") s) ]`,
		},
		{
			name: "PERF223_any_all_of_filter",
			rule: "PERF223",
			expr: `let xs = [ 1 2 3 10 20 ]; isEven = x: x == 10 || x == 20; in [ (builtins.any (x: x > 15) (builtins.filter (x: x > 5) xs)) (builtins.all (x: x > 5) (builtins.filter (x: x > 2) xs)) (builtins.all isEven (builtins.filter (x: x >= 10) xs)) ]`,
		},
		{
			name: "PERF224_static_normalizePath_and_empty_foldr",
			rule: "PERF224",
			expr: `let lib = { strings = { normalizePath = s: if s == "/a//b///c/" then "/a/b/c/" else s; }; foldr = f: init: xs: init; foldl = f: init: xs: init; }; in [ (lib.strings.normalizePath "/a//b///c/") (lib.foldr (a: b: a + b) 42 [ ]) (lib.foldl (a: b: a + b) "ok" [ ]) ]`,
		},
		{
			name: "PERF225_length_preserving_transform_empty_cmp",
			rule: "PERF225",
			expr: `let lib = { reverseList = xs: xs; unique = xs: xs; }; xs = [ 1 2 ]; e = [ ]; s = { a = 1; }; es = { }; in [ (builtins.map (x: x + 1) xs == [ ]) (builtins.map (x: x + 1) e == [ ]) (lib.reverseList xs != [ ]) (builtins.sort builtins.lessThan e == [ ]) (lib.unique xs == [ ]) (builtins.listToAttrs [ { name = "a"; value = 1; } ] == { }) (builtins.listToAttrs e == { }) (builtins.mapAttrs (_: v: v + 1) es == { }) (builtins.mapAttrs (_: v: v + 1) s != { }) ]`,
		},
		{
			name: "PERF226_empty_indexed_and_zip_combinators",
			rule: "PERF226",
			expr: `let lib = { zipLists = a: b: [ ]; zipListsWith = f: a: b: [ ]; imap0 = f: xs: [ ]; imap1 = f: xs: [ ]; concatImapStrings = f: xs: ""; concatImapStringsSep = sep: f: xs: ""; mutuallyExclusive = a: b: true; }; ys = [ 1 2 ]; in [ (lib.zipLists [ ] ys) (lib.zipLists ys [ ]) (lib.zipListsWith (a: b: a) [ ] ys) (lib.imap0 (i: x: i) [ ]) (lib.imap1 (i: x: i) [ ]) (lib.concatImapStrings (i: x: "") [ ]) (lib.concatImapStringsSep "," (i: x: "") [ ]) (lib.mutuallyExclusive [ ] ys) (lib.mutuallyExclusive ys [ ]) ]`,
		},
		{
			name: "PERF227_static_splitVersion",
			rule: "PERF227",
			expr: `[ (builtins.splitVersion "1.2.3") (builtins.splitVersion "1.2.3-rc1") (builtins.splitVersion "2.10.0pre2") (builtins.splitVersion "") ]`,
		},
		{
			name: "PERF231_index_of_map",
			rule: "PERF231",
			expr: `let lib = { last = xs: builtins.elemAt xs (builtins.length xs - 1); }; xs = [ { n = "a"; } { n = "b"; } ]; in [ (builtins.head (builtins.map (x: x.n) xs)) (builtins.elemAt (builtins.map (x: x.n) xs) 1) (lib.last (builtins.map (x: x.n) xs)) (builtins.head (builtins.map builtins.toString [ 10 20 ])) ]`,
		},
		{
			name: "PERF232_empty_combinatorial_and_attrsToList",
			rule: "PERF232",
			expr: `let lib = { cartesianProduct = s: if s == { } then [ { } ] else [ ]; attrsToList = s: [ ]; crossLists = f: xss: [ ]; }; in [ (lib.cartesianProduct { }) (lib.cartesianProduct { a = [ ]; b = [ 1 2 ]; }) (lib.attrsToList { }) (lib.crossLists (a: b: a + b) [ [ ] [ 1 2 ] ]) ]`,
		},
		{
			name: "PERF234_let_deforestation_fusion",
			rule: "PERF234",
			expr: `let xs = [ 1 2 3 ]; s = { a = 1; b = 2; }; f = x: [ x (x + 1) ]; in [ (let ys = builtins.map f xs; in builtins.concatLists ys) (let ks = builtins.attrNames s; in builtins.elem "a" ks) (let fs = builtins.filter (x: x > 2) xs; in fs == [ ]) (let fs = builtins.filter (x: x > 10) xs; in fs != [ ]) (let ms = builtins.map (x: x + 1) xs; in builtins.length ms) ]`,
		},
		{
			name: "PERF238_catamorphism_quantifier_concat_fusion",
			rule: "PERF238",
			expr: `let xss = [ [ 1 2 ] [ 3 4 ] ]; xs = [ 1 2 3 ]; in [ (builtins.elem 3 (builtins.concatLists xss)) (builtins.elem 9 (builtins.concatLists xss)) (builtins.any (x: x > 3) (builtins.concatLists xss)) (builtins.all (x: x > 0) (builtins.concatLists xss)) (builtins.elem 4 (builtins.concatMap (x: [ x (x * 2) ]) xs)) (builtins.any (y: y == 6) (builtins.concatMap (x: [ x (x * 2) ]) xs)) (builtins.all (y: y > 0) (builtins.concatMap (x: [ x (x * 2) ]) xs)) ]`,
		},
		{
			name: "PERF239_egraph_multi_step_fusion",
			rule: "PERF239",
			expr: `({ lib }: let objs = [ { foo = 1; } { bar = 2; } { foo = 3; } ]; xs = [ 1 2 3 4 5 ]; in [ (builtins.concatMap (x: lib.optional (x ? foo) x.foo) objs) (builtins.length (builtins.filter (x: x > 5) (lib.reverseList (builtins.map (y: y * 2) xs))) > 0) (lib.pipe xs [ (builtins.map (y: y + 1)) lib.reverseList (builtins.filter (x: x > 4)) builtins.length ] > 0) ]) { lib = { reverseList = l: let n = builtins.length l; in builtins.genList (i: builtins.elemAt l (n - 1 - i)) n; optional = c: v: if c then [ v ] else [ ]; pipe = v: fns: builtins.foldl' (x: f: f x) v fns; }; }`,
		},
	}

	evalJSON := func(t *testing.T, expr string) string {
		t.Helper()
		cmd := exec.Command("nix", "eval", "--json", "--expr", expr)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("nix eval failed for %q: %v\n%s", expr, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	// liftMockLibToFormal rewrites self-contained test harnesses `let lib = { ... }; rest... in body`
	// into `({ lib }: let rest... in body) (let lib = { ... }; in { inherit lib; })` so `lib` is passed
	// as a standard Nixpkgs `{ lib }:` formal parameter rather than a shadowed local `let lib = { ... };`.
	liftMockLibToFormal := func(expr string) string {
		f := nixparse.ParseBytes("harness.nix", []byte(expr))
		le, ok := nixparse.UnwrapParen(f.Root).(*nixparse.LetExpr)
		if !ok || len(le.Bindings) == 0 {
			return expr
		}
		libIdx := -1
		var libValSrc string
		for i, b := range le.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && ab.Path[0].Static == "lib" {
				if _, isAS := nixparse.UnwrapParen(ab.Value).(*nixparse.AttrSetExpr); isAS {
					libIdx = i
					libValSrc = f.Slice(ab.Value.GetSpan())
					break
				}
			}
		}
		if libIdx < 0 {
			return expr
		}
		bodySrc := f.Slice(le.Body.GetSpan())
		var inner string
		if len(le.Bindings) == 1 {
			inner = bodySrc
		} else {
			var rest []string
			for i, b := range le.Bindings {
				if i == libIdx {
					continue
				}
				rest = append(rest, strings.TrimSpace(f.Slice(b.GetSpan())))
			}
			inner = fmt.Sprintf("let %s in %s", strings.Join(rest, " "), bodySrc)
		}
		return fmt.Sprintf("({ lib }: %s) (let lib = %s; in { inherit lib; })", inner, libValSrc)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr := liftMockLibToFormal(tc.expr)
			diags := lintString(t, expr)
			if !hasRule(diags, tc.rule) {
				t.Fatalf("expected rule %s on %q", tc.rule, expr)
			}
			fixed, applied, _ := ApplyFixes([]byte(expr), diags, tc.includeUnsafe)
			if applied == 0 {
				t.Fatalf("expected deterministic fix to be applied for %s", tc.rule)
			}
			// Re-parse and ensure rule is resolved.
			afterDiags := lintString(t, string(fixed))
			if hasRule(afterDiags, tc.rule) {
				t.Fatalf("rule %s still triggered after fix!\nbefore: %s\nafter:  %s", tc.rule, expr, string(fixed))
			}
			// Prove semantic equivalence with real Nix evaluator!
			beforeVal := evalJSON(t, expr)
			afterVal := evalJSON(t, string(fixed))
			if beforeVal != afterVal {
				t.Fatalf("semantic mismatch after fix!\nbefore (%s): %s\nafter  (%s): %s",
					expr, beforeVal, string(fixed), afterVal)
			}
			t.Logf("verified %s: %q -> %q == %s", tc.rule, expr, string(fixed), afterVal)
		})
	}
}

func TestMinedRulesDetectionAndFalsePositives(t *testing.T) {
	// PERF044: listFilesRecursive ./.
	if diags := lintString(t, `lib.filesystem.listFilesRecursive ./.`); !hasRule(diags, "PERF044") {
		t.Errorf("expected PERF044 on listFilesRecursive ./., got %+v", diags)
	}
	if diags := lintString(t, `lib.filesystem.listFilesRecursive ./modules`); hasRule(diags, "PERF044") {
		t.Errorf("unexpected PERF044 on subdir ./modules: %+v", diags)
	}

	// PERF025 enhanced: recursive drop / init
	if diags := lintString(t, `let go = xs: if xs == [] then 0 else go (lib.drop 1 xs); in go [ 1 2 ]`); !hasRule(diags, "PERF025") {
		t.Errorf("expected PERF025 on recursive drop, got %+v", diags)
	}
	if diags := lintString(t, `let go = xs: if xs == [] then 0 else go (lib.init xs); in go [ 1 2 ]`); !hasRule(diags, "PERF025") {
		t.Errorf("expected PERF025 on recursive init, got %+v", diags)
	}

	// PERF026 enhanced: legacy lib.fold (non-quadratic body; quadratic `//` is superseded by PERF002)
	if diags := lintString(t, `lib.fold (x: acc: f acc x) init sets`); !hasRule(diags, "PERF026") {
		t.Errorf("expected PERF026 on lib.fold, got %+v", diags)
	}

	// PERF031 safety: `n != null` must NOT trigger PERF031; `n != host` triggers warning without safe auto-fix
	if diags := lintString(t, `lib.filterAttrs (n: _: n != null) s`); hasRule(diags, "PERF031") {
		t.Errorf("unexpected PERF031 on n != null: %+v", diags)
	}
	if diags := lintString(t, `lib.filterAttrs (n: _: n != host) s`); !hasRule(diags, "PERF031") {
		t.Errorf("expected PERF031 on n != host")
	} else if diags[0].Fix != nil && diags[0].Fix.Safe {
		t.Errorf("expected non-literal key in PERF031 not to be marked safe autofix")
	}

	// PERF033 / PERF031 no duplicate overlap
	if diags := lintString(t, `builtins.attrNames (lib.filterAttrs (k: _: k != "x") s)`); !hasRule(diags, "PERF033") || hasRule(diags, "PERF031") {
		t.Errorf("expected only PERF033 without duplicate PERF031, got %+v", diags)
	}

	// PERF038 threshold: 5 concats (6 operands) should not fire; 6 concats (7 operands) should fire once
	if diags := lintString(t, `a ++ b ++ c ++ d ++ e ++ f`); hasRule(diags, "PERF038") {
		t.Errorf("unexpected PERF038 on 5 concats: %+v", diags)
	}
	if diags := lintString(t, `a ++ b ++ c ++ d ++ e ++ f ++ g`); len(diags) != 1 || diags[0].RuleID != "PERF038" {
		t.Errorf("expected single PERF038 on 6 concats, got %+v", diags)
	}

	// PERF045: dynamic path must NOT trigger; empty path must NOT trigger
	if diags := lintString(t, `lib.attrByPath path false s`); hasRule(diags, "PERF045") {
		t.Errorf("unexpected PERF045 on dynamic path: %+v", diags)
	}
	if diags := lintString(t, `lib.attrByPath [ ] false s`); hasRule(diags, "PERF045") {
		t.Errorf("unexpected PERF045 on empty path: %+v", diags)
	}
	if diags := lintString(t, `lib.attrByPath [ "${dyn}" "b" ] false s`); hasRule(diags, "PERF045") {
		t.Errorf("unexpected PERF045 on interpolated path: %+v", diags)
	}

	// PERF051: non-predicate bare `count "ServiceMonitor" xs == 0` must NOT trigger
	if diags := lintString(t, `count "ServiceMonitor" without == 0`); hasRule(diags, "PERF051") {
		t.Errorf("unexpected PERF051 on user helper count with string arg: %+v", diags)
	}

	// PERF052: attrset-key comparator triggers warning, but must NOT be marked Safe autofix
	if diags := lintString(t, `lib.reverseList (builtins.sort (a: b: a.prio < b.prio) xs)`); !hasRule(diags, "PERF052") {
		t.Errorf("expected PERF052 on reverseList (sort ...)")
	} else if diags[0].Fix != nil && diags[0].Fix.Safe {
		t.Errorf("expected non-primitive comparator in PERF052 not to be safe autofix")
	}

	// PERF050 / PERF039 no duplicate overlap on `intersectLists (attrNames s) xs == []`
	if diags := lintString(t, `lib.intersectLists (builtins.attrNames s) xs == []`); !hasRule(diags, "PERF050") || hasRule(diags, "PERF039") {
		t.Errorf("expected only PERF050 without duplicate PERF039, got %+v", diags)
	}

	// PERF056 / PERF030 no duplicate overlap
	if diags := lintString(t, `lib.mapAttrsToList (_: v: v.x) (lib.filterAttrs (_: v: v.ok) s)`); !hasRule(diags, "PERF056") || hasRule(diags, "PERF030") {
		t.Errorf("expected only PERF056 without duplicate PERF030, got %+v", diags)
	}

	// PERF058: fix must be marked Safe: false (unsafe on non-attrset list elements)
	if diags := lintString(t, `builtins.map (x: x.a) (builtins.filter (x: x ? a) xs)`); !hasRule(diags, "PERF058") {
		t.Errorf("expected PERF058")
	} else if diags[0].Fix == nil || diags[0].Fix.Safe {
		t.Errorf("expected PERF058 fix to be Safe: false")
	}

	// PERF023 enhanced: flatten (attrValues ...), flatten (concatMap ...), flatten [ ... optional ... ]
	if diags := lintString(t, `lib.flatten (builtins.attrValues s)`); !hasRule(diags, "PERF023") {
		t.Errorf("expected PERF023 on lib.flatten (builtins.attrValues s)")
	}
	if diags := lintString(t, `lib.flatten (builtins.concatMap f xs)`); !hasRule(diags, "PERF023") {
		t.Errorf("expected PERF023 on lib.flatten (builtins.concatMap f xs)")
	}
	if diags := lintString(t, `lib.flatten (lib.forEach xs (x: [ x ]))`); !hasRule(diags, "PERF023") {
		t.Errorf("expected PERF023 on lib.flatten (lib.forEach ...)")
	}
	if diags := lintString(t, `lib.flatten [ "a" (lib.optional c "b") (lib.optionals d [ "e" ]) ]`); !hasRule(diags, "PERF023") {
		t.Errorf("expected PERF023 on lib.flatten [ ... optional ... ]")
	}

	// PERF002 enhanced: mergeAttrs inside fold lambda
	if diags := lintString(t, `builtins.foldl' (res: def: lib.mergeAttrs res def.value) {} defs`); !hasRule(diags, "PERF002") {
		t.Errorf("expected PERF002 on foldl' with lib.mergeAttrs in lambda")
	}

	// PERF016 enhanced: builtins.path { path = ./.; } without filter
	if diags := lintString(t, `builtins.path { path = ./.; name = "src"; }`); !hasRule(diags, "PERF016") {
		t.Errorf("expected PERF016 on unfiltered builtins.path ./.")
	}
	if diags := lintString(t, `builtins.path { path = ./.; name = "src"; filter = _: _: true; }`); hasRule(diags, "PERF016") {
		t.Errorf("unexpected PERF016 on filtered builtins.path ./.: %+v", diags)
	}

	// PERF062: imap0 using index via `inherit i` must NOT trigger!
	if diags := lintString(t, `lib.imap0 (i: x: { inherit i x; }) xs`); hasRule(diags, "PERF062") {
		t.Errorf("unexpected PERF062 when index is referenced via inherit: %+v", diags)
	}

	// PERF065: repeated static readFile on same path
	if diags := lintString(t, `{ a = builtins.readFile ./ca.pem; b = builtins.readFile ./ca.pem; }`); !hasRule(diags, "PERF065") {
		t.Errorf("expected PERF065 on repeated readFile ./ca.pem")
	}
	if diags := lintString(t, `{ a = builtins.readFile ./a.pem; b = builtins.readFile ./b.pem; }`); hasRule(diags, "PERF065") {
		t.Errorf("unexpected PERF065 on distinct readFile paths: %+v", diags)
	}

	// PERF068: optional outside loop must NOT trigger; concatMap (x: lib.optional ...) should trigger PERF048 only
	if diags := lintString(t, `lib.optionalAttrs cfg.enable { a = 1; }`); hasRule(diags, "PERF068") {
		t.Errorf("unexpected PERF068 outside loop: %+v", diags)
	}
	if diags := lintString(t, `builtins.concatMap (x: lib.optional (x > 0) x) xs`); !hasRule(diags, "PERF048") || hasRule(diags, "PERF068") {
		t.Errorf("expected only PERF048 without duplicate PERF068 on concatMap+optional, got %+v", diags)
	}

	// PERF070: strict types.attrsOf on package or nested attrsOf
	if diags := lintString(t, `lib.types.attrsOf lib.types.package`); !hasRule(diags, "PERF070") {
		t.Errorf("expected PERF070 on lib.types.attrsOf lib.types.package")
	}
	if diags := lintString(t, `lib.types.attrsOf (lib.types.attrsOf lib.types.str)`); !hasRule(diags, "PERF070") {
		t.Errorf("expected PERF070 on nested lib.types.attrsOf")
	}
	if diags := lintString(t, `lib.types.lazyAttrsOf lib.types.package`); hasRule(diags, "PERF070") {
		t.Errorf("unexpected PERF070 on lazyAttrsOf: %+v", diags)
	}

	// PERF071: length (unique xs) == length xs
	if diags := lintString(t, `builtins.length (lib.unique xs) == builtins.length xs`); !hasRule(diags, "PERF071") {
		t.Errorf("expected PERF071 on length (unique xs) == length xs")
	}

	// PERF072: system-only import nixpkgs in flake.nix or via inputs.nixpkgs
	lintNamed := func(path, src string) []Diagnostic {
		f := nixparse.ParseBytes(path, []byte(src))
		if len(f.Errors) > 0 {
			t.Fatalf("parse errors in %s: %v", path, f.Errors)
		}
		return AnalyzeFile(f, Options{})
	}
	if diags := lintNamed("flake.nix", `{ outputs = { nixpkgs, ... }: let pkgs = import nixpkgs { inherit system; }; in pkgs; }`); !hasRule(diags, "PERF072") {
		t.Errorf("expected PERF072 in flake.nix for import nixpkgs { inherit system; }")
	} else {
		fixed, applied, _ := ApplyFixes([]byte(`{ outputs = { nixpkgs, ... }: let pkgs = import nixpkgs { inherit system; }; in pkgs; }`), diags, false)
		if applied == 0 || !strings.Contains(string(fixed), "nixpkgs.legacyPackages.${system}") {
			t.Errorf("unexpected PERF072 fix: applied=%d fixed=%s", applied, string(fixed))
		}
	}
	if diags := lintNamed("modules/foo.nix", `import inputs.nixpkgs { system = "x86_64-linux"; }`); !hasRule(diags, "PERF072") {
		t.Errorf("expected PERF072 on import inputs.nixpkgs { system = ...; }")
	}
	if diags := lintNamed("default.nix", `import nixpkgs { inherit system; }`); hasRule(diags, "PERF072") {
		t.Errorf("unexpected PERF072 on bare nixpkgs outside flake.nix: %+v", diags)
	}
	if diags := lintNamed("flake.nix", `import nixpkgs { inherit system; config.allowUnfree = true; }`); hasRule(diags, "PERF072") {
		t.Errorf("unexpected PERF072 when config is passed: %+v", diags)
	}
	if diags := lintNamed("flake.nix", `import nixpkgs { inherit system; overlays = [ myOverlay ]; }`); hasRule(diags, "PERF072") {
		t.Errorf("unexpected PERF072 when overlays are passed: %+v", diags)
	}

	// PERF073: non-provably-non-null target warns without Safe autofix
	if diags := lintString(t, `lib.findFirst (x: x == target) null xs != null`); !hasRule(diags, "PERF073") {
		t.Errorf("expected PERF073 on lib.findFirst (x: x == target) null xs != null")
	} else if diags[0].Fix != nil && diags[0].Fix.Safe {
		t.Errorf("expected PERF073 with variable target not to be marked safe autofix")
	}

	// PERF076: false positive guards (select expr `b.map`, mismatched attrVals sets, attrValues (mapAttrs) overlap)
	if diags := lintString(t, `builtins.length b.map`); hasRule(diags, "PERF076") {
		t.Errorf("unexpected PERF076 on length of field select b.map: %+v", diags)
	}
	if diags := lintString(t, `lib.attrVals (builtins.attrNames a) b`); hasRule(diags, "PERF076") {
		t.Errorf("unexpected PERF076 on attrVals (attrNames a) b with distinct sets: %+v", diags)
	}
	if diags := lintString(t, `builtins.attrValues (builtins.mapAttrs (_: v: v) s)`); !hasRule(diags, "PERF030") || hasRule(diags, "PERF076") {
		t.Errorf("expected PERF030 without duplicate PERF076 on attrValues (mapAttrs (_: v: v) s), got %+v", diags)
	}

	// PERF077: unpinned builtins.fetchTarball
	if diags := lintString(t, `builtins.fetchTarball "https://example.com/a.tar.gz"`); !hasRule(diags, "PERF077") {
		t.Errorf("expected PERF077 on unpinned string fetchTarball")
	}
	if diags := lintString(t, `builtins.fetchTarball { url = "https://example.com/a.tar.gz"; }`); !hasRule(diags, "PERF077") {
		t.Errorf("expected PERF077 on fetchTarball attrset without sha256/hash")
	}
	if diags := lintString(t, `builtins.fetchTarball { url = "https://example.com/a.tar.gz"; sha256 = "0000"; }`); hasRule(diags, "PERF077") {
		t.Errorf("unexpected PERF077 on fetchTarball with sha256: %+v", diags)
	}
	if diags := lintString(t, `builtins.fetchTarball { url = "https://example.com/a.tar.gz"; inherit sha256; }`); hasRule(diags, "PERF077") {
		t.Errorf("unexpected PERF077 on fetchTarball with inherit sha256: %+v", diags)
	}

	// PERF016 upgrade: parent directory src = ../. and builtins.path { path = ../.; }
	if diags := lintString(t, `{ src = ../.; }`); !hasRule(diags, "PERF016") {
		t.Errorf("expected PERF016 on src = ../.")
	}
	if diags := lintString(t, `builtins.path { path = ../.; }`); !hasRule(diags, "PERF016") {
		t.Errorf("expected PERF016 on unfiltered builtins.path ../.")
	}

	// PERF080: parent-dir path interpolation (safe inside readFile, advisory standalone, no duplicate PERF016)
	if diags := lintString(t, `builtins.readFile "${./.}/config.toml"`); !hasRule(diags, "PERF080") || hasRule(diags, "PERF016") {
		t.Errorf("expected only PERF080 without duplicate PERF016, got %+v", diags)
	} else {
		fixed, applied, _ := ApplyFixes([]byte(`builtins.readFile "${./.}/config.toml"`), diags, false)
		if applied == 0 || string(fixed) != `builtins.readFile ./config.toml` {
			t.Errorf("unexpected PERF080 safe fix: applied=%d fixed=%q", applied, string(fixed))
		}
	}
	if diags := lintString(t, `let p = "${./.}/config.toml"; in p`); !hasRule(diags, "PERF080") || hasRule(diags, "PERF016") {
		t.Errorf("expected standalone PERF080 without PERF016, got %+v", diags)
	} else if diags[0].Fix != nil && diags[0].Fix.Safe {
		t.Errorf("expected standalone PERF080 not to be marked Safe autofix")
	}

	// PERF081: impure eval-cache busters
	for _, expr := range []string{`builtins.currentTime`, `builtins.currentSystem`, `builtins.getEnv "HOME"`} {
		if diags := lintString(t, expr); !hasRule(diags, "PERF081") {
			t.Errorf("expected PERF081 on %s", expr)
		}
	}

	// PERF082: oneOf with complex type before scalar
	if diags := lintString(t, `lib.types.oneOf [ (lib.types.attrsOf lib.types.str) lib.types.str ]`); !hasRule(diags, "PERF082") {
		t.Errorf("expected PERF082 on types.oneOf complex before scalar")
	}
	if diags := lintString(t, `lib.types.either lib.types.str (lib.types.attrsOf lib.types.str)`); hasRule(diags, "PERF082") {
		t.Errorf("unexpected PERF082 when scalar is already first: %+v", diags)
	}

	// PERF083: dynamic module imports
	if diags := lintString(t, `{ imports = lib.filesystem.listFilesRecursive ./modules; }`); !hasRule(diags, "PERF083") {
		t.Errorf("expected PERF083 on dynamic imports")
	}
	if diags := lintString(t, `{ imports = [ ./a.nix ./b.nix ]; }`); hasRule(diags, "PERF083") {
		t.Errorf("unexpected PERF083 on static imports: %+v", diags)
	}

	// PERF084: overlapping keys in mkMerge must NOT trigger
	if diags := lintString(t, `lib.mkMerge [ { a = 1; } { a = 2; } ]`); hasRule(diags, "PERF084") {
		t.Errorf("unexpected PERF084 on overlapping keys in mkMerge: %+v", diags)
	}
	if diags := lintString(t, `lib.mkMerge [ (lib.mkIf c { a = 1; }) { b = 2; } ]`); hasRule(diags, "PERF084") {
		t.Errorf("unexpected PERF084 on mkIf inside mkMerge: %+v", diags)
	}

	// PERF085: nested attrset RHS or multi-segment path must NOT trigger
	if diags := lintString(t, `lib.recursiveUpdate base { a = { x = 1; }; }`); hasRule(diags, "PERF085") {
		t.Errorf("unexpected PERF085 on nested attrset RHS: %+v", diags)
	}
	if diags := lintString(t, `lib.recursiveUpdate base { a.b = 1; }`); hasRule(diags, "PERF085") {
		t.Errorf("unexpected PERF085 on multi-segment attr path RHS: %+v", diags)
	}

	// PERF086: buried in map loop triggers PERF086 without duplicate PERF005; <12 items does not trigger PERF086
	if diags := lintString(t, `builtins.map (x: if builtins.elem x [ "a" "b" "c" "d" "e" "f" "g" "h" "i" "j" "k" "l" ] then 1 else 0) xs`); !hasRule(diags, "PERF086") || hasRule(diags, "PERF005") {
		t.Errorf("expected PERF086 without duplicate PERF005, got %+v", diags)
	}
	if diags := lintString(t, `builtins.filter (x: builtins.elem x [ "a" "b" "c" "d" ]) xs`); hasRule(diags, "PERF086") {
		t.Errorf("unexpected PERF086 on 4-element static list: %+v", diags)
	}

	// PERF087: unbounded recursive attrset walk on pkgs
	if diags := lintString(t, `lib.mapAttrsRecursive (p: v: v) pkgs`); !hasRule(diags, "PERF087") {
		t.Errorf("expected PERF087 on mapAttrsRecursive pkgs")
	}
	if diags := lintString(t, `lib.mapAttrsRecursive (p: v: v) myConfig`); hasRule(diags, "PERF087") {
		t.Errorf("unexpected PERF087 on non-pkgs set: %+v", diags)
	}

	// PERF088: expensive sort comparator (splitString triggers; versionOlder does NOT!)
	if diags := lintString(t, `builtins.sort (a: b: builtins.elemAt (lib.splitString "-" a) 1 < builtins.elemAt (lib.splitString "-" b) 1) xs`); !hasRule(diags, "PERF088") {
		t.Errorf("expected PERF088 on sort with splitString in comparator")
	}
	if diags := lintString(t, `builtins.sort lib.versionOlder xs`); hasRule(diags, "PERF088") {
		t.Errorf("unexpected PERF088 on C++ versionOlder: %+v", diags)
	}

	// PERF089: heavy runCommand for static file/symlink
	if diags := lintString(t, `pkgs.runCommand "f" {} "echo hi > $out"`); !hasRule(diags, "PERF089") {
		t.Errorf("expected PERF089 on runCommand echo > $out")
	}
	if diags := lintString(t, `pkgs.runCommand "f" {} "gcc main.c -o $out"`); hasRule(diags, "PERF089") {
		t.Errorf("unexpected PERF089 on real build command: %+v", diags)
	}

	// PERF090: mkDerivation missing dontConfigure/dontBuild
	if diags := lintString(t, `stdenv.mkDerivation { pname = "w"; version = "1"; dontUnpack = true; installPhase = "mkdir -p $out"; }`); !hasRule(diags, "PERF090") {
		t.Errorf("expected PERF090 on wrapper mkDerivation missing dontConfigure/dontBuild")
	}
	if diags := lintString(t, `stdenvNoCC.mkDerivation { pname = "w"; version = "1"; dontUnpack = true; dontConfigure = true; dontBuild = true; installPhase = "mkdir -p $out"; }`); hasRule(diags, "PERF090") {
		t.Errorf("unexpected PERF090 when dontConfigure/dontBuild are set: %+v", diags)
	}
	if diags := lintString(t, `stdenvNoCC.mkDerivation { pname = "w"; version = "1"; dontUnpack = true; phases = [ "installPhase" ]; installPhase = "mkdir -p $out"; }`); hasRule(diags, "PERF090") {
		t.Errorf("unexpected PERF090 when explicit phases list is set: %+v", diags)
	}

	// PERF091: single-core make in custom buildPhase
	if diags := lintString(t, `stdenv.mkDerivation { pname = "a"; version = "1"; buildPhase = "make all"; }`); !hasRule(diags, "PERF091") {
		t.Errorf("expected PERF091 on single-core make in buildPhase")
	}
	if diags := lintString(t, `stdenv.mkDerivation { pname = "a"; version = "1"; buildPhase = "make -j$NIX_BUILD_CORES all"; }`); hasRule(diags, "PERF091") {
		t.Errorf("unexpected PERF091 when -j$NIX_BUILD_CORES is passed: %+v", diags)
	}
	if diags := lintString(t, `stdenv.mkDerivation { pname = "a"; version = "1"; enableParallelBuilding = true; buildPhase = "make all"; }`); hasRule(diags, "PERF091") {
		t.Errorf("unexpected PERF091 when enableParallelBuilding = true: %+v", diags)
	}

	// PERF092: dockerTools.buildImage
	if diags := lintString(t, `pkgs.dockerTools.buildImage { name = "app"; }`); !hasRule(diags, "PERF092") {
		t.Errorf("expected PERF092 on dockerTools.buildImage")
	}
	if diags := lintString(t, `pkgs.dockerTools.buildLayeredImage { name = "app"; }`); hasRule(diags, "PERF092") {
		t.Errorf("unexpected PERF092 on buildLayeredImage: %+v", diags)
	}

	// PERF093: leaveDotGit = true (fetchSubmodules = true is not flagged by default)
	if diags := lintString(t, `fetchFromGitHub { owner = "o"; repo = "r"; rev = "v1"; leaveDotGit = true; }`); !hasRule(diags, "PERF093") {
		t.Errorf("expected PERF093 on leaveDotGit = true")
	}
	if diags := lintString(t, `fetchFromGitHub { owner = "o"; repo = "r"; rev = "v1"; leaveDotGit = true; postFetch = "rm -rf $out/.git"; }`); hasRule(diags, "PERF093") {
		t.Errorf("unexpected PERF093 when postFetch strips .git: %+v", diags)
	}
	if diags := lintString(t, `fetchFromGitHub { owner = "o"; repo = "r"; rev = "v1"; fetchSubmodules = true; }`); hasRule(diags, "PERF093") {
		t.Errorf("unexpected PERF093 on fetchSubmodules = true: %+v", diags)
	}
	if diags := lintString(t, `fetchFromGitHub { owner = "o"; repo = "r"; rev = "v1"; fetchSubmodules = false; }`); hasRule(diags, "PERF093") {
		t.Errorf("unexpected PERF093 on fetchSubmodules = false: %+v", diags)
	}

	// PERF095: multi-attr inherit (expr) a b; or outside loop must NOT trigger
	if diags := lintString(t, `builtins.map (x: { inherit (x) a b; }) xs`); hasRule(diags, "PERF095") {
		t.Errorf("unexpected PERF095 on multi-attr inherit: %+v", diags)
	}
	if diags := lintString(t, `{ inherit (x) a; }`); hasRule(diags, "PERF095") {
		t.Errorf("unexpected PERF095 outside loop: %+v", diags)
	}

	// PERF096: overlapping keys in chained literal update must NOT trigger
	if diags := lintString(t, `{ a = 1; } // { a = 2; }`); hasRule(diags, "PERF096") {
		t.Errorf("unexpected PERF096 on overlapping keys: %+v", diags)
	}

	// PERF098: flatten (forEach ...) should fire PERF023 without duplicate PERF098
	if diags := lintString(t, `lib.flatten (lib.forEach xs (x: [ x ]))`); !hasRule(diags, "PERF023") || hasRule(diags, "PERF098") {
		t.Errorf("expected only PERF023 without duplicate PERF098, got %+v", diags)
	}

	// PERF100: non-shallow remote fetchGit
	if diags := lintString(t, `builtins.fetchGit { url = "https://github.com/o/r.git"; rev = "abc"; }`); !hasRule(diags, "PERF100") {
		t.Errorf("expected PERF100 on remote fetchGit without shallow = true")
	}
	if diags := lintString(t, `builtins.fetchGit { url = "https://github.com/o/r.git"; rev = "abc"; shallow = true; }`); hasRule(diags, "PERF100") {
		t.Errorf("unexpected PERF100 when shallow = true is set: %+v", diags)
	}
	if diags := lintString(t, `builtins.fetchGit { url = ./.; }`); hasRule(diags, "PERF100") {
		t.Errorf("unexpected PERF100 on local path fetchGit: %+v", diags)
	}

	// PERF101: sort (a: b: a < b) vs reverseList (sort ...) and descending sort
	if diags := lintString(t, `builtins.sort (a: b: a > b) xs`); hasRule(diags, "PERF101") {
		t.Errorf("unexpected PERF101 on descending sort: %+v", diags)
	}
	if diags := lintString(t, `lib.reverseList (builtins.sort (a: b: a < b) xs)`); !hasRule(diags, "PERF052") || hasRule(diags, "PERF101") {
		t.Errorf("expected PERF052 without duplicate PERF101 on reverseList(sort), got %+v", diags)
	}

	// PERF102: complex lambda in any/all emits diagnostic without unsafe duplication fix
	if diags := lintString(t, `builtins.any (x: x.enable) (a ++ b)`); !hasRule(diags, "PERF102") {
		t.Errorf("expected PERF102 on any lambda (a ++ b)")
	} else {
		for _, d := range diags {
			if d.RuleID == "PERF102" && d.Fix != nil {
				t.Errorf("PERF102 should not duplicate complex lambda in auto-fix: %+v", d)
			}
		}
	}

	// PERF103: count pred xs == 0 must fire PERF051 without duplicate PERF103; bare local count must not fire
	if diags := lintString(t, `lib.count (x: x > 0) xs == 0`); !hasRule(diags, "PERF051") || hasRule(diags, "PERF103") {
		t.Errorf("expected PERF051 without duplicate PERF103, got %+v", diags)
	}
	if diags := lintString(t, `let count = f: xs: 0; in count (x: x) xs`); hasRule(diags, "PERF103") {
		t.Errorf("unexpected PERF103 on bare local count: %+v", diags)
	}

	// PERF104: inline attrset dispatch inside lambda vs top-level
	if diags := lintString(t, `builtins.map (x: { a = 1; b = 2; }.${x}) xs`); !hasRule(diags, "PERF104") {
		t.Errorf("expected PERF104 on inline attrset dispatch in lambda")
	}
	if diags := lintString(t, `{ a = 1; b = 2; }.${x}`); hasRule(diags, "PERF104") {
		t.Errorf("unexpected PERF104 at top-level outside lambda: %+v", diags)
	}

	// PERF105: chained string `+` vs path `+` vs numeric `+`
	if diags := lintString(t, `"a/" + s + "/b/" + t + "/c"`); !hasRule(diags, "PERF105") {
		t.Errorf("expected PERF105 on 4-op string + chain")
	}
	if diags := lintString(t, `./src + "/a" + "/b" + "/c"`); hasRule(diags, "PERF105") {
		t.Errorf("unexpected PERF105 on path + chain: %+v", diags)
	}
	if diags := lintString(t, `a + b + c + d`); hasRule(diags, "PERF105") {
		t.Errorf("unexpected PERF105 on numeric + chain without strings: %+v", diags)
	}

	// PERF106: empty let with comment must not auto-fix (preserve comment)
	if diags := lintString(t, "let # keep\nin 1"); !hasRule(diags, "PERF106") {
		t.Errorf("expected PERF106 on commented empty let")
	} else {
		for _, d := range diags {
			if d.RuleID == "PERF106" && d.Fix != nil {
				t.Errorf("PERF106 should not strip comments in auto-fix: %+v", d)
			}
		}
	}

	// PERF107: deepSeq inside fold vs outside fold
	if diags := lintString(t, `builtins.foldl' (acc: x: builtins.deepSeq acc (acc // { ${x} = 1; })) {} xs`); !hasRule(diags, "PERF107") {
		t.Errorf("expected PERF107 on deepSeq inside foldl'")
	}
	if diags := lintString(t, `builtins.deepSeq result 0`); hasRule(diags, "PERF107") {
		t.Errorf("unexpected PERF107 outside fold: %+v", diags)
	}

	// PERF108: scopedImport
	if diags := lintString(t, `builtins.scopedImport scope ./a.nix`); !hasRule(diags, "PERF108") {
		t.Errorf("expected PERF108 on builtins.scopedImport")
	}

	// PERF109: tryEval inside loop vs outside loop
	if diags := lintString(t, `builtins.map (x: (builtins.tryEval x.v).success) xs`); !hasRule(diags, "PERF109") {
		t.Errorf("expected PERF109 on tryEval inside map")
	}
	if diags := lintString(t, `builtins.tryEval pkg.drvPath`); hasRule(diags, "PERF109") {
		t.Errorf("unexpected PERF109 outside loop: %+v", diags)
	}

	// PERF110: path literal in stringLength / substring / unsafeDiscardStringContext
	if diags := lintString(t, `builtins.stringLength ./src`); !hasRule(diags, "PERF110") {
		t.Errorf("expected PERF110 on stringLength ./src")
	}
	if diags := lintString(t, `builtins.substring 0 4 ./src`); !hasRule(diags, "PERF110") {
		t.Errorf("expected PERF110 on substring on ./src")
	}
	if diags := lintString(t, `builtins.unsafeDiscardStringContext ./.`); !hasRule(diags, "PERF110") {
		t.Errorf("expected PERF110 on unsafeDiscardStringContext ./.")
	}
	if diags := lintString(t, `builtins.stringLength (builtins.toString ./src)`); hasRule(diags, "PERF110") {
		t.Errorf("unexpected PERF110 when wrapped in toString: %+v", diags)
	}

	// PERF111: multi-dynamic attrset literal vs small literal
	if diags := lintString(t, `{ s1=1; s2=2; s3=3; s4=4; s5=5; s6=6; s7=7; ${k1}=1; ${k2}=2; ${k3}=3; }`); !hasRule(diags, "PERF111") {
		t.Errorf("expected PERF111 on 7 static + 3 dynamic attrset")
	}
	if diags := lintString(t, `{ a = 1; ${k1} = 2; ${k2} = 3; }`); hasRule(diags, "PERF111") {
		t.Errorf("unexpected PERF111 on small attrset: %+v", diags)
	}

	// PERF112: unhoisted lib selects in loop callback
	if diags := lintString(t, `builtins.map (x: lib.strings.hasPrefix "a" x && lib.strings.hasSuffix "b" x) xs`); !hasRule(diags, "PERF112") {
		t.Errorf("expected PERF112 on 2 deep lib selects in map callback")
	}
	if diags := lintString(t, `builtins.map (x: lib.hasPrefix "a" x) xs`); hasRule(diags, "PERF112") {
		t.Errorf("unexpected PERF112 on single lib select: %+v", diags)
	}

	// PERF070 upgrade: types.attrsOf (types.submodule ...)
	if diags := lintString(t, `lib.types.attrsOf (lib.types.submodule { options = {}; })`); !hasRule(diags, "PERF070") {
		t.Errorf("expected PERF070 on types.attrsOf (types.submodule ...)")
	}

	// PERF071 upgrade: lib.allUnique
	if diags := lintString(t, `lib.allUnique items`); !hasRule(diags, "PERF071") {
		t.Errorf("expected PERF071 on lib.allUnique")
	}

	// PERF115: string concat `+` with "" init must NOT trigger PERF115 (only numeric init)
	if diags := lintString(t, `builtins.foldl' (a: b: a + b) "" xs`); hasRule(diags, "PERF115") {
		t.Errorf("unexpected PERF115 on string concat fold: %+v", diags)
	}

	// PERF117: duplicate key in static list must NOT trigger PERF117
	if diags := lintString(t, `lib.getAttrs [ "a" "a" ] s`); hasRule(diags, "PERF117") {
		t.Errorf("unexpected PERF117 on duplicate static keys: %+v", diags)
	}

	// PERF118: reverse order `acc ++ x` must NOT auto-fix to concatLists
	if diags := lintString(t, `lib.foldAttrs (x: acc: acc ++ x) [] sets`); !hasRule(diags, "PERF118") {
		t.Errorf("expected PERF118 advisory on reverse-order foldAttrs")
	} else {
		for _, d := range diags {
			if d.RuleID == "PERF118" && d.Fix != nil {
				t.Errorf("PERF118 must not auto-fix reverse-order acc ++ x: %+v", d)
			}
		}
	}

	// PERF120: bare local `singleton` outside `with` must NOT trigger PERF120
	if diags := lintString(t, `let singleton = x: { inherit x; }; in singleton 1`); hasRule(diags, "PERF120") {
		t.Errorf("unexpected PERF120 on bare local singleton: %+v", diags)
	}

	// PERF121: head/last/elemAt N of splitString
	if diags := lintString(t, `builtins.head (lib.splitString ":" s)`); !hasRule(diags, "PERF121") {
		t.Errorf("expected PERF121 on head (splitString ...)")
	}
	if diags := lintString(t, `builtins.elemAt (lib.splitString ":" s) 1`); !hasRule(diags, "PERF121") {
		t.Errorf("expected PERF121 on elemAt (splitString ...) 1")
	}

	// PERF122: legacy regex/glob source filter & stacked filterSource
	if diags := lintString(t, `lib.sourceByRegex ./. [ "^src" ]`); !hasRule(diags, "PERF122") {
		t.Errorf("expected PERF122 on lib.sourceByRegex")
	}
	if diags := lintString(t, `builtins.filterSource f1 (builtins.filterSource f2 ./.)`); !hasRule(diags, "PERF122") {
		t.Errorf("expected PERF122 on stacked filterSource")
	}

	// PERF123: wrapProgram repeated --prefix on same env var vs distinct vars
	if diags := lintString(t, "''wrapProgram $out/bin/app --prefix PATH : a --prefix PATH : b --prefix PATH : c --prefix PATH : d''"); !hasRule(diags, "PERF123") {
		t.Errorf("expected PERF123 on 4x repeated --prefix PATH")
	}
	if diags := lintString(t, "''wrapProgram $out/bin/app --prefix PATH : a --prefix LD_LIBRARY_PATH : b --prefix XDG_DATA_DIRS : c --prefix PYTHONPATH : d''"); hasRule(diags, "PERF123") {
		t.Errorf("unexpected PERF123 when --prefix targets distinct vars: %+v", diags)
	}

	// PERF124: lib.stringAsChars
	if diags := lintString(t, `lib.stringAsChars (c: c) s`); !hasRule(diags, "PERF124") {
		t.Errorf("expected PERF124 on lib.stringAsChars")
	}

	// PERF125: concatMapAttrs emitting multiple keys must NOT trigger
	if diags := lintString(t, `lib.concatMapAttrs (k: v: { ${k} = v; "${k}_extra" = v; }) s`); hasRule(diags, "PERF125") {
		t.Errorf("unexpected PERF125 on multi-key concatMapAttrs: %+v", diags)
	}

	// PERF127: non-atomic second arg to defaultTo must NOT trigger (avoid duplicate eval)
	if diags := lintString(t, `lib.defaultTo "fallback" (expensiveCall x)`); hasRule(diags, "PERF127") {
		t.Errorf("unexpected PERF127 on non-atomic expression: %+v", diags)
	}

	// PERF128: empty separator or > 2 check must NOT trigger
	if diags := lintString(t, `builtins.length (lib.splitString "" s) > 1`); hasRule(diags, "PERF128") {
		t.Errorf("unexpected PERF128 on empty separator: %+v", diags)
	}
	if diags := lintString(t, `builtins.length (lib.splitString ":" ip) > 2`); hasRule(diags, "PERF128") {
		t.Errorf("unexpected PERF128 on > 2 separator count: %+v", diags)
	}

	// PERF130: bare lib.compareLists lib.compare emits advisory; custom comparator must NOT trigger
	if diags := lintString(t, `lib.compareLists lib.compare a b`); !hasRule(diags, "PERF130") {
		t.Errorf("expected PERF130 advisory on bare compareLists lib.compare")
	}
	if diags := lintString(t, `lib.compareLists customCmp a b < 0`); hasRule(diags, "PERF130") {
		t.Errorf("unexpected PERF130 on custom comparator: %+v", diags)
	}

	// PERF131: lib.isDerivation outside loop must NOT trigger
	if diags := lintString(t, `lib.isDerivation pkg`); hasRule(diags, "PERF131") {
		t.Errorf("unexpected PERF131 outside traversal loop: %+v", diags)
	}

	// PERF132: lib.drop 1 triggers advisory; lib.drop 2 and head (drop 1) do NOT trigger PERF132
	if diags := lintString(t, `lib.drop 1 parts`); !hasRule(diags, "PERF132") {
		t.Errorf("expected PERF132 on lib.drop 1 parts")
	}
	if diags := lintString(t, `lib.drop 2 parts`); hasRule(diags, "PERF132") {
		t.Errorf("unexpected PERF132 on lib.drop 2: %+v", diags)
	}
	if diags := lintString(t, `builtins.head (lib.drop 1 parts)`); !hasRule(diags, "PERF059") || hasRule(diags, "PERF132") {
		t.Errorf("expected PERF059 without PERF132 on head (drop 1 parts), got %+v", diags)
	}

	// PERF076 upgrade: multi-segment `? a.b` on mapAttrs must NOT trigger
	if diags := lintString(t, `(builtins.mapAttrs (_: v: { sub = v; }) s) ? a.sub`); hasRule(diags, "PERF076") {
		t.Errorf("unexpected PERF076 on multi-segment ? a.sub over mapAttrs: %+v", diags)
	}

	// PERF016 upgrade: unfiltered builtins.path { path = ./.; } vs with filter
	if diags := lintString(t, `builtins.path { path = ./.; name = "src"; }`); !hasRule(diags, "PERF016") {
		t.Errorf("expected PERF016 on unfiltered builtins.path { path = ./.; }")
	}
	if diags := lintString(t, `builtins.path { path = ./.; filter = p: t: true; }`); hasRule(diags, "PERF016") {
		t.Errorf("unexpected PERF016 when filter is set: %+v", diags)
	}

	// PERF134: lambda comparing x to f(x) must NOT trigger
	if diags := lintString(t, `builtins.any (x: x == x.y) xs`); hasRule(diags, "PERF134") {
		t.Errorf("unexpected PERF134 when RHS references param x: %+v", diags)
	}

	// PERF136: function idents filter p (filter q xs) must NOT trigger (adds wrapper overhead)
	if diags := lintString(t, `builtins.filter isEven (builtins.filter isPos xs)`); hasRule(diags, "PERF136") {
		t.Errorf("unexpected PERF136 on function ident filters: %+v", diags)
	}

	// PERF139: duplicate keys in static listToAttrs must NOT trigger
	if diags := lintString(t, `builtins.listToAttrs [ { name = "a"; value = 1; } { name = "a"; value = 2; } ]`); hasRule(diags, "PERF139") {
		t.Errorf("unexpected PERF139 on duplicate keys in listToAttrs: %+v", diags)
	}

	// PERF141: mismatched else branch must NOT trigger
	if diags := lintString(t, `if lib.hasPrefix "a" s then lib.removePrefix "a" s else "fallback"`); hasRule(diags, "PERF141") {
		t.Errorf("unexpected PERF141 when else branch differs from s: %+v", diags)
	}

	// PERF143: empty separator must NOT trigger
	if diags := lintString(t, `lib.splitString "" "abc"`); hasRule(diags, "PERF143") {
		t.Errorf("unexpected PERF143 on empty separator: %+v", diags)
	}

	// PERF144: unknown identifier passed to lib.toList must NOT trigger
	if diags := lintString(t, `lib.toList maybeList`); hasRule(diags, "PERF144") {
		t.Errorf("unexpected PERF144 on unknown ident: %+v", diags)
	}

	// PERF145: non-constant condition must NOT trigger
	if diags := lintString(t, `lib.optionalAttrs cfg.enable { a = 1; }`); hasRule(diags, "PERF145") {
		t.Errorf("unexpected PERF145 on dynamic condition: %+v", diags)
	}

	// PERF065 upgrade: repeated static importTOML / importJSON / readDir
	if diags := lintString(t, `{ a = lib.importTOML ./foo.toml; b = lib.importTOML ./foo.toml; }`); !hasRule(diags, "PERF065") {
		t.Errorf("expected PERF065 on repeated lib.importTOML ./foo.toml")
	}
	if diags := lintString(t, `{ a = builtins.readDir ./dir; b = builtins.readDir ./dir; }`); !hasRule(diags, "PERF065") {
		t.Errorf("expected PERF065 on repeated builtins.readDir ./dir")
	}

	// PERF146: non-ASCII string must NOT trigger (Nix substring slices bytes, not code points)
	if diags := lintString(t, `lib.stringToCharacters "🦄"`); hasRule(diags, "PERF146") {
		t.Errorf("unexpected PERF146 on non-ASCII string: %+v", diags)
	}

	// PERF147: duplicate keys or <3 elements must NOT trigger
	if diags := lintString(t, `lib.lists.findFirstIndex (x: x == v) null [ "a" "b" ]`); hasRule(diags, "PERF147") {
		t.Errorf("unexpected PERF147 on 2-element list: %+v", diags)
	}
	if diags := lintString(t, `lib.lists.findFirstIndex (x: x == v) null [ "a" "b" "a" ]`); hasRule(diags, "PERF147") {
		t.Errorf("unexpected PERF147 on duplicate keys: %+v", diags)
	}

	// PERF149: different conditions or overlapping keys must NOT trigger
	if diags := lintString(t, `lib.optionalAttrs a { x = 1; } // lib.optionalAttrs b { y = 2; }`); hasRule(diags, "PERF149") {
		t.Errorf("unexpected PERF149 on different conditions: %+v", diags)
	}
	if diags := lintString(t, `lib.optionalAttrs a { x = 1; } // lib.optionalAttrs a { x = 2; }`); hasRule(diags, "PERF149") {
		t.Errorf("unexpected PERF149 on overlapping keys: %+v", diags)
	}

	// PERF150: single call or mismatched outer/inner must NOT trigger; nested toLower on static string avoids PERF148 overlap
	if diags := lintString(t, `lib.flatten xs`); hasRule(diags, "PERF150") {
		t.Errorf("unexpected PERF150 on single flatten: %+v", diags)
	}
	if diags := lintString(t, `lib.toLower (lib.toUpper s)`); hasRule(diags, "PERF150") {
		t.Errorf("unexpected PERF150 on mismatched toLower(toUpper): %+v", diags)
	}
	if diags := lintString(t, `lib.toLower (lib.toLower "ABC")`); !hasRule(diags, "PERF150") || hasRule(diags, "PERF148") {
		t.Errorf("expected PERF150 without overlapping PERF148 on toLower(toLower \"ABC\"), got %+v", diags)
	}

	// PERF043 / PERF136 deduplication: inline-lambda nested filter emits ONLY PERF136 (not duplicate PERF043)
	if diags := lintString(t, `builtins.filter (x: x < 5) (builtins.filter (x: x > 1) xs)`); !hasRule(diags, "PERF136") || hasRule(diags, "PERF043") {
		t.Errorf("expected only PERF136 without duplicate PERF043 on inline-lambda nested filter, got %+v", diags)
	}

	// PERF048 / PERF068 deduplication: concatMap (x: lib.optionals cond [ expr ]) emits ONLY PERF048 (not overlapping PERF068)
	if diags := lintString(t, `builtins.concatMap (x: lib.optionals (x > 2) [ x ]) xs`); !hasRule(diags, "PERF048") || hasRule(diags, "PERF068") {
		t.Errorf("expected only PERF048 without overlapping PERF068 on concatMap singleton optionals, got %+v", diags)
	}

	// PERF151: foldl' with lib.mergeAttrs must emit PERF002 without duplicate PERF151
	if diags := lintString(t, `builtins.foldl' (res: def: lib.mergeAttrs res def.value) {} defs`); !hasRule(diags, "PERF002") || hasRule(diags, "PERF151") {
		t.Errorf("expected PERF002 without duplicate PERF151 inside fold, got %+v", diags)
	}

	// PERF153: partially applied lib.flip (2 args) must NOT trigger
	if diags := lintString(t, `lib.flip builtins.map xs`); hasRule(diags, "PERF153") {
		t.Errorf("unexpected PERF153 on partially applied lib.flip: %+v", diags)
	}

	// PERF154: bare id/const or partially applied lib.const (1 arg) must NOT trigger
	if diags := lintString(t, `id 1`); hasRule(diags, "PERF154") {
		t.Errorf("unexpected PERF154 on bare id: %+v", diags)
	}
	if diags := lintString(t, `builtins.map (lib.const 42) xs`); hasRule(diags, "PERF154") {
		t.Errorf("unexpected PERF154 on partially applied lib.const: %+v", diags)
	}

	// PERF155: different conditions must NOT trigger
	if diags := lintString(t, `lib.optionals a [ 1 ] ++ lib.optionals b [ 2 ]`); hasRule(diags, "PERF155") {
		t.Errorf("unexpected PERF155 on different conditions: %+v", diags)
	}

	// PERF156: 3-element concatLists must NOT trigger PERF156
	if diags := lintString(t, `builtins.concatLists [ a b c ]`); hasRule(diags, "PERF156") {
		t.Errorf("unexpected PERF156 on 3-element concatLists: %+v", diags)
	}

	// PERF157: lib.max outside loop or with complex expression must NOT trigger
	if diags := lintString(t, `lib.max a b`); hasRule(diags, "PERF157") {
		t.Errorf("unexpected PERF157 outside loop: %+v", diags)
	}
	if diags := lintString(t, `builtins.map (x: lib.max (expensive x) 0) xs`); hasRule(diags, "PERF157") {
		t.Errorf("unexpected PERF157 on non-atom operand: %+v", diags)
	}

	// PERF158: large lib.range (>17 elems) or leading-zero toInt must NOT trigger
	if diags := lintString(t, `lib.range 0 100`); hasRule(diags, "PERF158") {
		t.Errorf("unexpected PERF158 on large range: %+v", diags)
	}
	if diags := lintString(t, `lib.toInt "08"`); hasRule(diags, "PERF158") {
		t.Errorf("unexpected PERF158 on leading-zero toInt: %+v", diags)
	}

	// PERF159: outside loop or eta-reducible `filter (s: lib.hasPrefix "a" s) xs` must NOT emit PERF159
	if diags := lintString(t, `lib.hasPrefix "foo" s`); hasRule(diags, "PERF159") {
		t.Errorf("unexpected PERF159 outside loop: %+v", diags)
	}
	if diags := lintString(t, `builtins.filter (s: lib.hasPrefix "foo" s) xs`); !hasRule(diags, "PERF094") || hasRule(diags, "PERF159") {
		t.Errorf("expected PERF094 without overlapping PERF159 on eta-reducible hasPrefix, got %+v", diags)
	}

	// PERF161: dynamic string payload or different conditions must NOT trigger PERF161
	if diags := lintString(t, `lib.optionalString c a + lib.optionalString c b`); hasRule(diags, "PERF161") {
		t.Errorf("unexpected PERF161 on non-literal optionalString payloads: %+v", diags)
	}

	// PERF163: dynamic mkIf must NOT trigger
	if diags := lintString(t, `lib.mkIf cfg.enable { a = 1; }`); hasRule(diags, "PERF163") {
		t.Errorf("unexpected PERF163 on dynamic mkIf: %+v", diags)
	}

	// PERF164 / PERF165: outside loop or eta-reducible callback must NOT emit PERF164/165
	if diags := lintString(t, `lib.hasSuffix ".nix" s`); hasRule(diags, "PERF164") {
		t.Errorf("unexpected PERF164 outside loop: %+v", diags)
	}
	if diags := lintString(t, `builtins.filter (s: lib.hasSuffix ".nix" s) xs`); !hasRule(diags, "PERF094") || hasRule(diags, "PERF164") {
		t.Errorf("expected PERF094 without overlapping PERF164, got %+v", diags)
	}
	if diags := lintString(t, `lib.hasInfix "pool" s`); hasRule(diags, "PERF165") {
		t.Errorf("unexpected PERF165 outside loop: %+v", diags)
	}

	// PERF166: value-dependent predicate must NOT trigger PERF166
	if diags := lintString(t, `lib.filterAttrs (k: v: v && other ? ${k}) s`); hasRule(diags, "PERF166") {
		t.Errorf("unexpected PERF166 when value param is used: %+v", diags)
	}

	// PERF167: duplicate keys or expensive lambda body across multiple keys must NOT trigger PERF167
	if diags := lintString(t, `lib.genAttrs [ "a" "a" ] f`); hasRule(diags, "PERF167") {
		t.Errorf("unexpected PERF167 on duplicate keys: %+v", diags)
	}
	if diags := lintString(t, `lib.genAttrs [ "a" "b" ] (_: expensiveCall 1 2)`); hasRule(diags, "PERF167") {
		t.Errorf("unexpected PERF167 duplicating non-cheap body: %+v", diags)
	}

	// PERF168: 2+ overlays must NOT trigger PERF168
	if diags := lintString(t, `lib.composeManyExtensions [ a b ]`); hasRule(diags, "PERF168") {
		t.Errorf("unexpected PERF168 on 2 overlays: %+v", diags)
	}

	// PERF169: chained overrideAttrs / override triggers; single overrideAttrs does NOT
	if diags := lintString(t, `(pkgs.hello.overrideAttrs f).overrideAttrs g`); !hasRule(diags, "PERF169") {
		t.Errorf("expected PERF169 on chained overrideAttrs")
	}
	if diags := lintString(t, `(pkgs.hello.override { a = 1; }).override { b = 2; }`); !hasRule(diags, "PERF169") {
		t.Errorf("expected PERF169 on chained override")
	}
	if diags := lintString(t, `pkgs.hello.overrideAttrs f`); hasRule(diags, "PERF169") {
		t.Errorf("unexpected PERF169 on single overrideAttrs: %+v", diags)
	}

	// PERF170: multi-use outer param or function ident must NOT trigger PERF170
	if diags := lintString(t, `builtins.map (y: y + y) (builtins.map (x: x * 2) xs)`); hasRule(diags, "PERF170") {
		t.Errorf("unexpected PERF170 when outer param is used twice: %+v", diags)
	}
	if diags := lintString(t, `builtins.map f (builtins.map g xs)`); hasRule(diags, "PERF170") {
		t.Errorf("unexpected PERF170 on function idents: %+v", diags)
	}

	// PERF077 upgrade: unpinned builtins.fetchurl
	if diags := lintString(t, `builtins.fetchurl "https://example.com/foo.tar.gz"`); !hasRule(diags, "PERF077") {
		t.Errorf("expected PERF077 on unpinned builtins.fetchurl")
	}

	// PERF172: out-of-bounds elemAt on literal list must NOT trigger
	if diags := lintString(t, `builtins.elemAt [ 1 2 ] 5`); hasRule(diags, "PERF172") {
		t.Errorf("unexpected PERF172 on out-of-bounds elemAt: %+v", diags)
	}

	// PERF173: empty `from` pattern in replaceStrings must NOT trigger PERF173
	if diags := lintString(t, `builtins.replaceStrings [ "" ] [ "x" ] "abc"`); hasRule(diags, "PERF173") {
		t.Errorf("unexpected PERF173 on empty from pattern: %+v", diags)
	}

	// PERF174: dynamic key or rec attrset must NOT trigger PERF174
	if diags := lintString(t, `builtins.attrNames { ${k} = 1; }`); hasRule(diags, "PERF174") {
		t.Errorf("unexpected PERF174 on dynamic key attrset: %+v", diags)
	}

	// PERF175: non-complementary conditions must NOT trigger PERF175
	if diags := lintString(t, `lib.optionalString a "x" + lib.optionalString (!b) "y"`); hasRule(diags, "PERF175") {
		t.Errorf("unexpected PERF175 on unrelated conditions: %+v", diags)
	}

	// PERF178: non-string literal comparison must NOT trigger PERF178 (1 == 1.0 edge case)
	if diags := lintString(t, `lib.findFirst (x: x == 1) null xs`); hasRule(diags, "PERF178") {
		t.Errorf("unexpected PERF178 on numeric literal: %+v", diags)
	}

	// PERF179: non-numeric version suffix or dynamic version must NOT trigger PERF179
	if diags := lintString(t, `lib.versions.majorMinor "1.2-rc1"`); hasRule(diags, "PERF179") {
		t.Errorf("unexpected PERF179 on prerelease suffix: %+v", diags)
	}

	// Malformed/truncated binary operators must never panic
	for _, bad := range []string{`a // `, `a ++ `, `a + `, `{ a = 1; } // `} {
		f := nixparse.ParseBytes("bad.nix", []byte(bad))
		_ = AnalyzeFile(f, Options{})
	}

	// PERF180: outside loop or 4+ elements must NOT trigger PERF180
	if diags := lintString(t, `builtins.elem x [ "a" "b" ]`); hasRule(diags, "PERF180") {
		t.Errorf("unexpected PERF180 outside loop: %+v", diags)
	}
	if diags := lintString(t, `builtins.filter (x: builtins.elem x [ "a" "b" "c" "d" ]) xs`); hasRule(diags, "PERF180") {
		t.Errorf("unexpected PERF180 on 4-element list: %+v", diags)
	}

	// PERF183: value-dependent filterAttrs must NOT trigger PERF183
	if diags := lintString(t, `lib.filterAttrs (k: v: v > 0) (builtins.mapAttrs (k: v: v * 2) s)`); hasRule(diags, "PERF183") {
		t.Errorf("unexpected PERF183 when value is used: %+v", diags)
	}

	// PERF184: predicate using both k and v must NOT trigger PERF184
	if diags := lintString(t, `lib.filterAttrs (k: v: k == v) s == { }`); hasRule(diags, "PERF184") {
		t.Errorf("unexpected PERF184 when both k and v are used: %+v", diags)
	}

	// PERF185: all-static path belongs to PERF045, NOT PERF185; null segment must NOT trigger PERF185
	if diags := lintString(t, `lib.attrByPath [ "a" "b" ] 0 s`); hasRule(diags, "PERF185") {
		t.Errorf("unexpected PERF185 on all-static path: %+v", diags)
	}
	if diags := lintString(t, `lib.setAttrByPath [ null ] 1`); hasRule(diags, "PERF185") {
		t.Errorf("unexpected PERF185 on null segment: %+v", diags)
	}

	// PERF186: other expr capturing k must NOT trigger PERF186
	if diags := lintString(t, `builtins.filter (k: builtins.hasAttr k (f k)) (builtins.attrNames s)`); hasRule(diags, "PERF186") {
		t.Errorf("unexpected PERF186 when other captures k: %+v", diags)
	}

	// PERF187: imap0 using both i and v must NOT trigger PERF187; imap0 unused index triggers PERF062 not PERF187
	if diags := lintString(t, `lib.imap0 (i: v: i + v) xs`); hasRule(diags, "PERF187") {
		t.Errorf("unexpected PERF187 when both i and v are used: %+v", diags)
	}
	if diags := lintString(t, `lib.imap0 (_: v: v + 1) xs`); hasRule(diags, "PERF187") {
		t.Errorf("unexpected PERF187 when index is unused (belongs to PERF062): %+v", diags)
	}

	// PERF188: concatLists with non-literal element must NOT trigger PERF188
	if diags := lintString(t, `builtins.concatLists [ [ 1 ] xs ]`); hasRule(diags, "PERF188") {
		t.Errorf("unexpected PERF188 with non-literal element: %+v", diags)
	}

	// PERF189: dynamic target with non-empty prefix must NOT trigger PERF189
	if diags := lintString(t, `lib.removePrefix "pre-" s`); hasRule(diags, "PERF189") {
		t.Errorf("unexpected PERF189 on dynamic target: %+v", diags)
	}

	// PERF190: non-constant predicate must NOT trigger PERF190
	if diags := lintString(t, `builtins.all (x: x > 0) xs`); hasRule(diags, "PERF190") {
		t.Errorf("unexpected PERF190 on dynamic predicate: %+v", diags)
	}

	// PERF191: dynamic flag arg must NOT trigger PERF191
	if diags := lintString(t, `lib.cmakeBool "TESTS" doCheck`); hasRule(diags, "PERF191") {
		t.Errorf("unexpected PERF191 on dynamic bool: %+v", diags)
	}

	// PERF192: 1-element or 3-element fileset.unions must NOT trigger PERF192
	if diags := lintString(t, `lib.fileset.unions [ ./a ]`); hasRule(diags, "PERF192") {
		t.Errorf("unexpected PERF192 on 1-element unions (coerces path): %+v", diags)
	}
	if diags := lintString(t, `lib.fileset.unions [ ./a ./b ./c ]`); hasRule(diags, "PERF192") {
		t.Errorf("unexpected PERF192 on 3-element unions: %+v", diags)
	}

	// PERF193: fixedWidthNumber overflow (len > width) must NOT trigger PERF193
	if diags := lintString(t, `lib.fixedWidthNumber 2 123`); hasRule(diags, "PERF193") {
		t.Errorf("unexpected PERF193 on width overflow: %+v", diags)
	}

	// PERF194: dynamic drv arg must NOT trigger PERF194
	if diags := lintString(t, `lib.getVersion pkg`); hasRule(diags, "PERF194") {
		t.Errorf("unexpected PERF194 on dynamic pkg: %+v", diags)
	}

	// PERF195: nested attrset pattern must NOT trigger PERF195
	if diags := lintString(t, `lib.matchAttrs { a = { b = 1; }; } s`); hasRule(diags, "PERF195") {
		t.Errorf("unexpected PERF195 on nested attrset pattern: %+v", diags)
	}

	// PERF196: mapNullable on complex expr must NOT trigger PERF196 (would evaluate expr twice)
	if diags := lintString(t, `lib.mapNullable f (expensive a b)`); hasRule(diags, "PERF196") {
		t.Errorf("unexpected PERF196 on complex mapNullable arg: %+v", diags)
	}

	// PERF197: non-zero takeEnd/dropEnd must NOT trigger PERF197
	if diags := lintString(t, `lib.dropEnd 2 xs`); hasRule(diags, "PERF197") {
		t.Errorf("unexpected PERF197 on non-zero dropEnd: %+v", diags)
	}

	// PERF198: multi-element unique must NOT trigger PERF198
	if diags := lintString(t, `lib.unique [ 1 2 ]`); hasRule(diags, "PERF198") {
		t.Errorf("unexpected PERF198 on 2-element list: %+v", diags)
	}

	// PERF199: non-identity callback must NOT trigger PERF199
	if diags := lintString(t, `builtins.concatMap (x: [ x x ]) xs`); hasRule(diags, "PERF199") {
		t.Errorf("unexpected PERF199 on non-identity concatMap: %+v", diags)
	}

	// PERF201: non-string singleton element must NOT trigger PERF201
	if diags := lintString(t, `builtins.concatStringsSep "," [ x ]`); hasRule(diags, "PERF201") {
		t.Errorf("unexpected PERF201 on non-string ident: %+v", diags)
	}

	// PERF202: deprecated overrideDerivation and no-op overrides are advisory-only
	if diags := lintString(t, `lib.overrideDerivation pkg (old: { a = 1; })`); !hasRule(diags, "PERF202") {
		t.Errorf("expected PERF202 on lib.overrideDerivation, got %+v", diags)
	}
	if diags := lintString(t, `pkg.override { }`); !hasRule(diags, "PERF202") {
		t.Errorf("expected PERF202 on pkg.override { }, got %+v", diags)
	}
	if diags := lintString(t, `pkg.overrideAttrs (_: { })`); !hasRule(diags, "PERF202") {
		t.Errorf("expected PERF202 on pkg.overrideAttrs (_: { }), got %+v", diags)
	}
	if diags := lintString(t, `pkg.overrideAttrs (old: { doCheck = false; })`); hasRule(diags, "PERF202") {
		t.Errorf("unexpected PERF202 on non-empty overrideAttrs: %+v", diags)
	}

	// PERF203: non-empty config set must NOT trigger PERF203
	if diags := lintString(t, `lib.generators.toJSON { x = 1; } val`); hasRule(diags, "PERF203") {
		t.Errorf("unexpected PERF203 on non-empty config: %+v", diags)
	}

	// PERF204: dynamic string must NOT trigger PERF204
	if diags := lintString(t, `lib.escapeXML s`); hasRule(diags, "PERF204") {
		t.Errorf("unexpected PERF204 on dynamic string: %+v", diags)
	}

	// PERF205: pre-release / non-numeric version must NOT trigger PERF205
	if diags := lintString(t, `lib.versionOlder "1.0-rc1" "1.0"`); hasRule(diags, "PERF205") {
		t.Errorf("unexpected PERF205 on pre-release version: %+v", diags)
	}

	// PERF206: multi-element sort must NOT trigger PERF206
	if diags := lintString(t, `builtins.sort builtins.lessThan [ 2 1 ]`); hasRule(diags, "PERF206") {
		t.Errorf("unexpected PERF206 on 2-element sort: %+v", diags)
	}

	// PERF207: dynamic element in showAttrPath must NOT trigger PERF207
	if diags := lintString(t, `lib.showAttrPath [ "a" k ]`); hasRule(diags, "PERF207") {
		t.Errorf("unexpected PERF207 on dynamic showAttrPath: %+v", diags)
	}

	// PERF208: trailing slash or plain filename must NOT trigger PERF208
	if diags := lintString(t, `builtins.baseNameOf "/a/b/"`); hasRule(diags, "PERF208") {
		t.Errorf("unexpected PERF208 on trailing slash: %+v", diags)
	}

	// PERF209: non-empty toJSON set or rec set in typeOf must NOT trigger PERF209
	if diags := lintString(t, `builtins.toJSON { a = 1; }`); hasRule(diags, "PERF209") {
		t.Errorf("unexpected PERF209 on non-empty toJSON: %+v", diags)
	}

	// PERF210: unlocked getFlake and trace in loop trigger advisory warning; pinned getFlake / top-level trace do not
	if diags := lintString(t, `builtins.getFlake "github:NixOS/nixpkgs"`); !hasRule(diags, "PERF210") {
		t.Errorf("expected PERF210 on unlocked getFlake, got %+v", diags)
	}
	if diags := lintString(t, `builtins.getFlake "github:NixOS/nixpkgs?rev=abc123&narHash=sha256-xyz"`); hasRule(diags, "PERF210") {
		t.Errorf("unexpected PERF210 on pinned getFlake: %+v", diags)
	}
	if diags := lintString(t, `builtins.map (x: builtins.trace x x) xs`); !hasRule(diags, "PERF210") {
		t.Errorf("expected PERF210 on trace inside loop, got %+v", diags)
	}
	if diags := lintString(t, `builtins.trace "hi" 1`); hasRule(diags, "PERF210") {
		t.Errorf("unexpected PERF210 on top-level trace: %+v", diags)
	}

	// PERF211: take 0 belongs to PERF076, empty init throws -> must NOT trigger PERF211
	if diags := lintString(t, `lib.take 0 [ 1 2 ]`); hasRule(diags, "PERF211") {
		t.Errorf("unexpected PERF211 on take 0: %+v", diags)
	}
	if diags := lintString(t, `lib.init [ ]`); hasRule(diags, "PERF211") {
		t.Errorf("unexpected PERF211 on empty init: %+v", diags)
	}

	// PERF212: multi-element naturalSort must NOT trigger PERF212
	if diags := lintString(t, `lib.naturalSort [ "b" "a" ]`); hasRule(diags, "PERF212") {
		t.Errorf("unexpected PERF212 on 2-element naturalSort: %+v", diags)
	}

	// PERF213: non-empty toShellVars must NOT trigger PERF213
	if diags := lintString(t, `lib.toShellVars { A = "1"; }`); hasRule(diags, "PERF213") {
		t.Errorf("unexpected PERF213 on non-empty toShellVars: %+v", diags)
	}

	// PERF214: multi-char string must NOT trigger PERF214
	if diags := lintString(t, `lib.strings.charToInt "AB"`); hasRule(diags, "PERF214") {
		t.Errorf("unexpected PERF214 on 2-char string: %+v", diags)
	}

	// PERF215: empty tail throws -> must NOT trigger PERF215
	if diags := lintString(t, `builtins.tail [ ]`); hasRule(diags, "PERF215") {
		t.Errorf("unexpected PERF215 on empty tail: %+v", diags)
	}

	// PERF216: rec attrset must NOT trigger PERF216
	if diags := lintString(t, `builtins.attrValues (rec { a = 1; b = a; })`); hasRule(diags, "PERF216") {
		t.Errorf("unexpected PERF216 on rec attrset: %+v", diags)
	}

	// PERF217: dynamic key in set must NOT trigger PERF217
	if diags := lintString(t, `{ ${k} = 1; } ? a`); hasRule(diags, "PERF217") {
		t.Errorf("unexpected PERF217 on dynamic-key attrset: %+v", diags)
	}

	// PERF218: non-zero genList must NOT trigger PERF218
	if diags := lintString(t, `builtins.genList (i: i) 5`); hasRule(diags, "PERF218") {
		t.Errorf("unexpected PERF218 on non-zero genList: %+v", diags)
	}
}

func TestFlakeLockDuplicateNixpkgsAndCrossFileGraph(t *testing.T) {
	// PERF078: flake.lock with duplicate nixpkgs node triggers advisory warning (Fix MUST be nil!)
	dir := t.TempDir()
	flakeNix := `{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    home-manager.url = "github:nix-community/home-manager";
    clean-tool = {
      url = "github:example/clean-tool";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };
  outputs = { self, nixpkgs, ... }: {};
}
`
	flakeLock := `{
  "root": "root",
  "nodes": {
    "root": {
      "inputs": {
        "nixpkgs": "nixpkgs",
        "home-manager": "home-manager",
        "determinate": "determinate",
        "clean-tool": "clean-tool"
      }
    },
    "nixpkgs": {
      "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "1111111111111111111111111111111111111111" }
    },
    "nixpkgs_2": {
      "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "2222222222222222222222222222222222222222" }
    },
    "home-manager": {
      "inputs": { "nixpkgs": "nixpkgs_2" },
      "locked": { "type": "github", "owner": "nix-community", "repo": "home-manager", "rev": "3333333" }
    },
    "determinate": {
      "inputs": { "nix": "det_nix" },
      "locked": { "type": "github", "owner": "DeterminateSystems", "repo": "determinate", "rev": "5555555" }
    },
    "det_nix": {
      "inputs": { "nixpkgs": "nixpkgs_3" },
      "locked": { "type": "github", "owner": "DeterminateSystems", "repo": "nix-src", "rev": "6666666" }
    },
    "nixpkgs_3": {
      "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "7777777777777777777777777777777777777777" }
    },
    "clean-tool": {
      "inputs": { "nixpkgs": ["nixpkgs"] },
      "locked": { "type": "github", "owner": "example", "repo": "clean-tool", "rev": "4444444" }
    }
  }
}
`
	if err := os.WriteFile(filepath.Join(dir, "flake.nix"), []byte(flakeNix), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "flake.lock"), []byte(flakeLock), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunPaths([]string{dir}, RunOptions{})
	if err != nil {
		t.Fatalf("RunPaths failed: %v", err)
	}
	var perf078 []Diagnostic
	for _, d := range res.Diagnostics {
		if d.RuleID == "PERF078" {
			perf078 = append(perf078, d)
		}
	}
	if len(perf078) != 2 {
		t.Fatalf("expected 2 PERF078 (home-manager 1-hop + determinate.nix 2-hop, not clean-tool), got %d: %+v", len(perf078), perf078)
	}
	if perf078[0].Fix != nil || perf078[1].Fix != nil {
		t.Errorf("PERF078 must NOT have an auto-fix because .follows can change behavior")
	}
	foundHM, foundDet := false, false
	for _, d := range perf078 {
		if strings.Contains(d.Message, "home-manager") {
			foundHM = true
		}
		if strings.Contains(d.Message, "determinate.inputs.nix.inputs.nixpkgs") {
			foundDet = true
		}
	}
	if !foundHM || !foundDet {
		t.Errorf("expected both 1-hop home-manager and 2-hop determinate.inputs.nix.inputs.nixpkgs, got %+v", perf078)
	}

	// PERF079: cross-file repeated `import nixpkgs` and parameterized local imports
	dir2 := t.TempDir()
	files := map[string]string{
		"a.nix":      `let pkgs = import <nixpkgs> {}; h = import ./helper.nix { inherit pkgs; }; in h`,
		"b.nix":      `let pkgs = import <nixpkgs> {}; h1 = import ./helper.nix { inherit pkgs; }; h2 = import ./helper.nix { inherit pkgs; }; in [ h1 h2 ]`,
		"helper.nix": `{ pkgs }: pkgs.hello`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir2, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res2, err := RunPaths([]string{dir2}, RunOptions{})
	if err != nil {
		t.Fatalf("RunPaths failed on dir2: %v", err)
	}
	nixpkgsHits, helperHits := 0, 0
	for _, d := range res2.Diagnostics {
		if d.RuleID == "PERF079" {
			if strings.Contains(d.Message, "<nixpkgs>") {
				nixpkgsHits++
			}
			if strings.Contains(d.Message, "helper.nix") {
				helperHits++
			}
		}
	}
	if nixpkgsHits != 2 || helperHits != 2 {
		t.Errorf("expected 2 cross-file nixpkgs hits and 2 helper.nix hits, got nixpkgs=%d helper=%d (all: %+v)", nixpkgsHits, helperHits, res2.Diagnostics)
	}
}

func TestParallelLintSpeedRealCorpus(t *testing.T) {
	target := "/home/ryantm/p/nixarchy-eval-perf"
	if _, err := os.Stat(target); err != nil {
		t.Skip("real corpus not present")
	}
	res, err := RunPaths([]string{target}, RunOptions{})
	if err != nil {
		t.Fatalf("RunPaths failed: %v", err)
	}
	t.Logf("Linted %d files (%.1f KiB) in %s -> %d diagnostics, %d parse errors",
		res.FilesScanned, float64(res.BytesScanned)/1024.0, res.Duration, len(res.Diagnostics), res.ParseErrors)
	if res.ParseErrors > 0 {
		t.Errorf("expected 0 parse errors on nixarchy-eval-perf, got %d", res.ParseErrors)
	}
}

func TestCatalogIntegrityAndCrossRuleDedup(t *testing.T) {
	rules := Catalog()
	if len(rules) < 242 {
		t.Fatalf("expected at least 242 rules, got %d", len(rules))
	}
	seenID := make(map[string]bool, len(rules))
	seenName := make(map[string]bool, len(rules))
	for i, r := range rules {
		wantID := fmt.Sprintf("PERF%03d", i+1)
		if r.ID != wantID {
			t.Errorf("rule index %d: expected sequential ID %s, got %s", i, wantID, r.ID)
		}
		if seenID[r.ID] {
			t.Errorf("duplicate rule ID %s", r.ID)
		}
		seenID[r.ID] = true
		if seenName[r.Name] {
			t.Errorf("duplicate rule slug %q (%s)", r.Name, r.ID)
		}
		seenName[r.Name] = true
		if r.ID == "PERF078" && r.AutoFixable {
			t.Errorf("PERF078 (nixpkgs.follows) MUST remain advisory-only (AutoFixable=false)")
		}
	}

	// Cross-rule overlap deduplication regression checks from full-nixpkgs 218-rule audit:
	// 1. PERF036 / PERF134 must not emit overlapping fixes on `all (x: x != "q") (attrValues s)`
	if diags := lintString(t, `builtins.all (x: x != "quit") (builtins.attrValues s)`); hasRule(diags, "PERF036") && hasRule(diags, "PERF134") {
		t.Errorf("overlapping PERF036 and PERF134 on same span: %+v", diags)
	}
	// 2. PERF037 / PERF135 must not emit overlapping fixes on `elem v (map (x: x.k) xs)`
	if diags := lintString(t, `builtins.elem v (builtins.map (x: x.k) xs)`); hasRule(diags, "PERF037") && hasRule(diags, "PERF135") {
		t.Errorf("overlapping PERF037 and PERF135 on same span: %+v", diags)
	}
	// 3. PERF032 / PERF074 must not emit overlapping fixes on `filterAttrs (k: _: !(elem k [ "a" ])) s`
	if diags := lintString(t, `lib.filterAttrs (k: _: !(builtins.elem k [ "a" ])) s`); hasRule(diags, "PERF032") && hasRule(diags, "PERF074") {
		t.Errorf("overlapping PERF032 and PERF074 on same span: %+v", diags)
	}
	// 4. Nested PERF068 inside loop must not emit overlapping fixes
	if diags := lintString(t, `builtins.map (x: lib.optionalString x.a (lib.optionalString x.b "hi")) xs`); countRule(diags, "PERF068") > 1 {
		t.Errorf("nested overlapping PERF068 edits emitted: %+v", diags)
	}
}

func countRule(diags []Diagnostic, id string) int {
	n := 0
	for _, d := range diags {
		if d.RuleID == id {
			n++
		}
	}
	return n
}

func TestApplyFixesConverge(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "nested_forEach",
			src:  `lib.forEach xs (x: lib.forEach x.ys (y: y + 1))`,
		},
		{
			name: "nested_mkMerge_and_nameValuePair",
			src:  `lib.mkMerge [ (lib.mkIf cond (builtins.listToAttrs [ (lib.nameValuePair "a" 1) ])) ]`,
		},
		{
			name: "cascading_length_of_reverseList_literal",
			src:  `builtins.length (lib.reverseList [ 1 2 3 ])`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parsed := nixparse.ParseBytes(tc.name+".nix", []byte(tc.src))
			diags := AnalyzeFile(parsed, Options{})
			if len(diags) == 0 {
				t.Fatalf("expected initial diagnostics for %q", tc.src)
			}
			newSrc, finalDiags, applied, skipped := ApplyFixesConverge(tc.name+".nix", []byte(tc.src), diags, Options{}, false, 5)
			if applied < 2 {
				t.Errorf("expected at least 2 converged fixes, got applied=%d (out=%q)", applied, string(newSrc))
			}
			if skipped != 0 {
				t.Errorf("expected 0 remaining skipped fixes after convergence, got %d", skipped)
			}
			for _, d := range finalDiags {
				if d.Fix != nil && d.Fix.Safe {
					t.Errorf("unexpected remaining safe fix after convergence: %s (%s) in %q", d.RuleID, d.Message, string(newSrc))
				}
			}
		})
	}
}

func TestCrossExpressionAndCrossFileDataflowRules(t *testing.T) {
	// PERF228: loop-invariant expensive call inside traversal callback triggers; loop-dependent call does NOT
	if diags := lintString(t, `builtins.map (x: lib.splitString ":" envPath ++ [ x ]) items`); !hasRule(diags, "PERF228") {
		t.Errorf("expected PERF228 for loop-invariant splitString, got %+v", diags)
	}
	if diags := lintString(t, `builtins.map (x: lib.splitString ":" x) items`); hasRule(diags, "PERF228") {
		t.Errorf("unexpected PERF228 when splitString depends on loop param x: %+v", diags)
	}
	if diags := lintString(t, `builtins.map (x: let y = x + ":a"; in lib.splitString ":" y) items`); hasRule(diags, "PERF228") {
		t.Errorf("unexpected PERF228 when splitString depends on loop-local let binding y: %+v", diags)
	}

	// PERF229: repeated fromJSON on same input in one file
	if diags := lintString(t, `{ a = (builtins.fromJSON raw).a; b = (builtins.fromJSON raw).b; }`); !hasRule(diags, "PERF229") {
		t.Errorf("expected PERF229 for repeated fromJSON on same var, got %+v", diags)
	}
	if diags := lintString(t, `{ a = (builtins.fromJSON raw1).a; b = (builtins.fromJSON raw2).b; }`); hasRule(diags, "PERF229") {
		t.Errorf("unexpected PERF229 for distinct inputs: %+v", diags)
	}

	// PERF230: same local data file read across >= 2 distinct files
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.nix")
	bPath := filepath.Join(dir, "b.nix")
	if err := os.WriteFile(aPath, []byte(`let d = builtins.fromJSON (builtins.readFile ./meta.json); in d.a`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte(`let d = builtins.fromJSON (builtins.readFile ./meta.json); in d.b`), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := RunPaths([]string{dir}, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasRule(res.Diagnostics, "PERF230") {
		t.Errorf("expected PERF230 for cross-file repeated data read, got %+v", res.Diagnostics)
	}
}

func TestFoldlWHNFThunkLeakDataflow(t *testing.T) {
	// 1. Classic named-acc attrset thunk leak: must trigger PERF233 with opt-in Safe:false fix
	src1 := `builtins.foldl' (acc: x: { sum = acc.sum + x; count = acc.count + 1; }) { sum = 0; count = 0; } xs`
	diags1 := lintString(t, src1)
	if !hasRule(diags1, "PERF233") {
		t.Fatalf("expected PERF233 on attrset foldl' thunk leak, got %+v", diags1)
	}
	for _, d := range diags1 {
		if d.RuleID == "PERF233" {
			if d.Fix == nil || d.Fix.Safe {
				t.Fatalf("expected Safe:false opt-in fix for PERF233, got %+v", d.Fix)
			}
			// Verify opt-in unsafe fix preserves semantics and eliminates stack overflow!
			fixed, applied, _ := ApplyFixes([]byte(src1), diags1, true)
			if applied == 0 {
				t.Fatalf("expected unsafe fix to apply")
			}
			if !strings.Contains(string(fixed), "builtins.seq acc.count") || !strings.Contains(string(fixed), "builtins.seq acc.sum") {
				t.Errorf("expected builtins.seq on acc.count and acc.sum, got %s", string(fixed))
			}
			if _, err := exec.LookPath("nix-instantiate"); err == nil {
				expr := fmt.Sprintf("let xs = builtins.genList (i: i) 5000; in (%s).sum", string(fixed))
				cmd := exec.Command("nix-instantiate", "--eval", "--strict", "-E", expr)
				out, err := cmd.Output()
				if err != nil || strings.TrimSpace(string(out)) != "12497500" {
					t.Errorf("expected fixed foldl' to evaluate to 12497500, err=%v out=%s", err, string(out))
				}
			}
		}
	}

	// 2. Destructured acc formal `{ sum, count }: x: ...` must trigger PERF233 with Safe:false fix using `builtins.seq sum`
	src2 := `builtins.foldl' ({ sum, count }: x: { sum = sum + x; count = count + 1; }) { sum = 0; count = 0; } xs`
	diags2 := lintString(t, src2)
	if !hasRule(diags2, "PERF233") {
		t.Fatalf("expected PERF233 on destructured attrset foldl' thunk leak, got %+v", diags2)
	}
	fixed2, _, _ := ApplyFixes([]byte(src2), diags2, true)
	if !strings.Contains(string(fixed2), "builtins.seq sum") || !strings.Contains(string(fixed2), "builtins.seq count") {
		t.Errorf("expected builtins.seq on destructured fields, got %s", string(fixed2))
	}

	// 3. Let-bound tainted field without builtins.seq must trigger PERF233
	src3 := `builtins.foldl' (acc: x: let next = acc.sum + x; in { sum = next; }) { sum = 0; } xs`
	if diags := lintString(t, src3); !hasRule(diags, "PERF233") {
		t.Errorf("expected PERF233 on unforced let-bound accumulator field, got %+v", diags)
	}

	// 4. foldlAttrs container accumulator thunk leak must trigger PERF233
	src4 := `lib.foldlAttrs (acc: k: v: { sum = acc.sum + v; len = acc.len + builtins.stringLength k; }) { sum = 0; len = 0; } set`
	if diags := lintString(t, src4); !hasRule(diags, "PERF233") {
		t.Errorf("expected PERF233 on foldlAttrs thunk leak, got %+v", diags)
	}

	// 5. Tuple list accumulator thunk leak must trigger PERF233
	src5 := `builtins.foldl' (acc: x: [ (builtins.head acc + x) (builtins.elemAt acc 1 + 1) ]) [ 0 0 ] xs`
	if diags := lintString(t, src5); !hasRule(diags, "PERF233") {
		t.Errorf("expected PERF233 on tuple list accumulator thunk leak, got %+v", diags)
	}

	// NEGATIVE CASES (zero false positives!):
	// N1. Already forced via `builtins.seq acc.sum ...` must NOT trigger
	if diags := lintString(t, `builtins.foldl' (acc: x: builtins.seq acc.sum (builtins.seq acc.count { sum = acc.sum + x; count = acc.count + 1; })) { sum = 0; count = 0; } xs`); hasRule(diags, "PERF233") {
		t.Errorf("unexpected PERF233 when accumulator fields are already forced via builtins.seq: %+v", diags)
	}
	// N2. Already forced via let + builtins.seq must NOT trigger
	if diags := lintString(t, `builtins.foldl' (acc: x: let next = acc.sum + x; in builtins.seq next { sum = next; }) { sum = 0; } xs`); hasRule(diags, "PERF233") {
		t.Errorf("unexpected PERF233 when let-bound next value is forced via builtins.seq: %+v", diags)
	}
	// N3. Non-self-referential findFirst-style attrset (`{ found = true; result = el; }`) must NOT trigger
	if diags := lintString(t, `builtins.foldl' (acc: el: if !acc.found && pred el then { found = true; result = el; } else acc) { found = false; result = null; } xs`); hasRule(diags, "PERF233") {
		t.Errorf("unexpected PERF233 on non-growing attrset replacement: %+v", diags)
	}
	// N4. Passthrough field (`cfg = acc.cfg;`) must NOT trigger
	if diags := lintString(t, `builtins.foldl' (acc: x: { cfg = acc.cfg; last = x; }) { cfg = base; last = null; } xs`); hasRule(diags, "PERF233") {
		t.Errorf("unexpected PERF233 on passthrough field without growing expression: %+v", diags)
	}
	// N5. Scalar accumulator must NOT trigger
	if diags := lintString(t, `builtins.foldl' (acc: x: acc + x) 0 xs`); hasRule(diags, "PERF233") {
		t.Errorf("unexpected PERF233 on scalar accumulator: %+v", diags)
	}
}

func TestPLTProgramAnalyses(t *testing.T) {
	// PERF234: demand cardinality must NOT deforest multi-use (ω) or lambda-captured bindings
	if diags := lintString(t, `let ys = builtins.map f xs; in [ (builtins.concatLists ys) (builtins.length ys) ]`); hasRule(diags, "PERF234") {
		t.Errorf("unexpected PERF234 on multi-use (ω) binding: %+v", diags)
	}
	if diags := lintString(t, `let ys = builtins.map f xs; in (_: builtins.concatLists ys)`); hasRule(diags, "PERF234") {
		t.Errorf("unexpected PERF234 on lambda-captured (ω) binding: %+v", diags)
	}

	// PERF235: Safe-for-Space closure Env leak
	if diags := lintString(t, `let huge = builtins.fromJSON (builtins.readFile ./big.json); fn = x: x + 1; in fn`); !hasRule(diags, "PERF235") {
		t.Errorf("expected PERF235 on unreferenced heavy sibling in escaping closure let: %+v", diags)
	}
	if diags := lintString(t, `let huge = builtins.fromJSON (builtins.readFile ./big.json); fn = k: huge.${k}; in fn`); hasRule(diags, "PERF235") {
		t.Errorf("unexpected PERF235 when escaping closure legitimately uses heavy binding: %+v", diags)
	}

	// PERF236: Abstract taint propagation (indirect repo-root src & hidden IFD)
	if diags := lintString(t, `let root = ./.; in pkgs.stdenv.mkDerivation { name = "app"; src = root; }`); !hasRule(diags, "PERF236") {
		t.Errorf("expected PERF236 on indirect repo-root src taint: %+v", diags)
	}
	if diags := lintString(t, `let root = lib.fileset.toSource { root = ./.; fileset = ./src; }; in pkgs.stdenv.mkDerivation { name = "app"; src = root; }`); hasRule(diags, "PERF236") {
		t.Errorf("unexpected PERF236 after lib.fileset.toSource sanitizer: %+v", diags)
	}
	if diags := lintString(t, `let drv = pkgs.runCommand "gen" { } "echo 1 > $out"; outPath = "${drv}"; in builtins.readFile outPath`); !hasRule(diags, "PERF236") {
		t.Errorf("expected PERF236 on hidden multi-hop IFD taint: %+v", diags)
	}

	// PERF237: Inter-procedural quadratic fold helper summary
	if diags := lintString(t, `let merge = acc: x: acc // x; in builtins.foldl' merge { } sets`); !hasRule(diags, "PERF237") {
		t.Errorf("expected PERF237 on inter-procedural quadratic // fold helper: %+v", diags)
	}
	if diags := lintString(t, `let append = acc: x: acc ++ [ x ]; in builtins.foldl' append [ ] xs`); !hasRule(diags, "PERF237") {
		t.Errorf("expected PERF237 on inter-procedural quadratic ++ fold helper: %+v", diags)
	}
	if diags := lintString(t, `let add = acc: x: acc + x; in builtins.foldl' add 0 xs`); hasRule(diags, "PERF237") {
		t.Errorf("unexpected PERF237 on numeric addition helper: %+v", diags)
	}

	// PERF239: E-Graph multi-step fusion (must trigger on map-filter-concatMap fusion & multi-step pipe deforestation, NOT plain pipe!)
	if diags := lintString(t, `builtins.map (x: x * 2) (builtins.filter (x: x > 0) xs)`); !hasRule(diags, "PERF239") {
		t.Errorf("expected PERF239 on map-filter-concatMap fusion: %+v", diags)
	}
	if diags := lintString(t, `lib.pipe xs [ (builtins.map (y: y * 2)) lib.reverseList (builtins.filter (x: x > 5)) builtins.length ] > 0`); !hasRule(diags, "PERF239") {
		t.Errorf("expected PERF239 on multi-step lib.pipe deforestation: %+v", diags)
	}
	if diags := lintString(t, `lib.pipe x [ f g h ]`); hasRule(diags, "PERF239") {
		t.Errorf("unexpected PERF239 on plain stylistic lib.pipe without fusion: %+v", diags)
	}

	// PERF240: Cross-file inter-procedural quadratic fold summary propagation
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "util.nix"), []byte(`{ mergeStep = acc: x: acc // x; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.nix"), []byte(`let util = import ./util.nix; in builtins.foldl' util.mergeStep { } items`), 0o644); err != nil {
		t.Fatal(err)
	}
	res240, err := RunPaths([]string{dir}, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasRule(res240.Diagnostics, "PERF240") {
		t.Errorf("expected PERF240 for cross-file quadratic fold helper, got %+v", res240.Diagnostics)
	}

	// PERF241: Cross-file unshared parameterized import of heavy I/O module
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "heavy.nix"), []byte(`{ lib }: lib.importJSON ./data.json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "a.nix"), []byte(`{ lib }: import ./heavy.nix { inherit lib; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "b.nix"), []byte(`{ lib }: import ./heavy.nix { inherit lib; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	res241, err := RunPaths([]string{dir2}, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !hasRule(res241.Diagnostics, "PERF241") {
		t.Errorf("expected PERF241 for repeated parameterized import of heavy I/O module, got %+v", res241.Diagnostics)
	}

	// PERF242: NixOS module eager top-level I/O referenced in imports
	modBad := `{ config, lib, ... }:
let files = builtins.readDir ./mods;
in {
  imports = map (f: ./mods + "/${f}") (builtins.attrNames files);
  options.my.enable = lib.mkEnableOption "my";
  config = lib.mkIf config.my.enable { };
}`
	if diags := lintString(t, modBad); !hasRule(diags, "PERF242") {
		t.Errorf("expected PERF242 on NixOS module eager readDir in imports: %+v", diags)
	}
	modGood := `{ config, lib, ... }:
let files = builtins.readDir ./mods;
in {
  imports = [ ./mods/a.nix ];
  options.my.enable = lib.mkEnableOption "my";
  config = lib.mkIf config.my.enable { env = files; };
}`
	if diags := lintString(t, modGood); hasRule(diags, "PERF242") {
		t.Errorf("unexpected PERF242 when readDir is only used lazily inside mkIf config: %+v", diags)
	}
}

func TestWave10SoundnessAndPrecisionCalibration(t *testing.T) {
	// P0.1: Lexical & `with` shadowing safety
	shadowedCases := []struct {
		name string
		rule string
		src  string
	}{
		{"PERF076_map_let", "PERF076", `let map = f: xs: [ 999 ]; in map (x: x) [ 1 2 3 ]`},
		{"PERF120_lib_let", "PERF120", `let lib = { singleton = x: [ x x ]; }; in lib.singleton 1`},
		{"PERF120_lib_with", "PERF120", `with { lib = { singleton = x: [ x x ]; }; }; lib.singleton 1`},
		{"PERF009_elem_let", "PERF009", `let elem = a: b: false; in elem "a" (builtins.attrNames { a = 1; })`},
		{"PERF098_forEach_lib_let", "PERF098", `let lib = { forEach = xs: f: [ 99 ]; }; in lib.forEach [ 1 2 ] (x: x + 1)`},
		{"PERF098_forEach_local_nsd", "PERF098", `{ lib }: let forEach = pre: l: lib.concatMapStrings (x: pre + x) l; in forEach "  k: " [ "a" ]`},
		{"PERF152_replicate_local", "PERF152", `{ lib }: let replicate = n: c: lib.concatStrings (builtins.genList (_: c) n); in replicate 4 " "`},
		{"PERF136_filter_let", "PERF136", `let filter = p: xs: [ 42 ]; in filter (x: x > 1) (filter (x: x < 5) [ 1 2 3 ])`},
		{"PERF006_filter_with", "PERF006", `with { filter = p: xs: [ ]; }; builtins.length (filter (x: x > 0) [ 1 2 ]) > 0`},
	}
	for _, tc := range shadowedCases {
		t.Run("shadow_"+tc.name, func(t *testing.T) {
			diags := lintString(t, tc.src)
			if hasRule(diags, tc.rule) {
				t.Errorf("shadowed call must NOT trigger %s: %+v", tc.rule, diags)
			}
		})
	}
	// Standard `let lib = pkgs.lib;` and `inherit (lib) forEach;` MUST still be recognized (NOT shadowed).
	if diags := lintString(t, `{ pkgs }: let lib = pkgs.lib; in lib.singleton 1`); !hasRule(diags, "PERF120") {
		t.Errorf("expected PERF120 through standard `let lib = pkgs.lib;` alias")
	}
	if diags := lintString(t, `{ lib }: let inherit (lib) forEach; in forEach [ 1 2 ] (x: x + 1)`); !hasRule(diags, "PERF098") {
		t.Errorf("expected PERF098 through standard `inherit (lib) forEach;` alias")
	}

	// P0.2: Proper unescaping of double-quoted & indented `''...''` strings in auto-fixes
	strFixCases := []struct {
		name string
		rule string
		src  string
		want string
	}{
		{
			name: "PERF159_escaped_quote",
			rule: "PERF159",
			src:  `{ lib }: builtins.map (s: lib.hasPrefix "\"" s && s != "") xs`,
			want: `{ lib }: builtins.map (s: builtins.substring 0 1 s == "\"" && s != "") xs`,
		},
		{
			name: "PERF164_escaped_quote",
			rule: "PERF164",
			src:  `{ lib }: builtins.map (s: lib.hasSuffix "\"" s && s != "") xs`,
			want: `{ lib }: builtins.map (s: builtins.match ".*\"" s != null && s != "") xs`,
		},
		{
			name: "PERF146_backslash_and_tab",
			rule: "PERF146",
			src:  `{ lib }: lib.stringToCharacters "\\a\t"`,
			want: `{ lib }: [ "\\" "a" "\t" ]`,
		},
		{
			name: "PERF173_indented_replaceStrings",
			rule: "PERF173",
			src:  "{ lib }: builtins.replaceStrings [ \"\\n\" ] [ \"\" ] ''\n    a\n    b\n  ''",
			want: `{ lib }: "ab"`,
		},
		{
			name: "PERF161_indented_optionalString",
			rule: "PERF161",
			src:  "{ lib, flag }: lib.optionalString flag ''\n  foo\n'' + lib.optionalString flag ''\n  bar\n''",
			want: `{ lib, flag }: lib.optionalString flag "foo\nbar\n"`,
		},
	}
	for _, tc := range strFixCases {
		t.Run(tc.name, func(t *testing.T) {
			diags := lintString(t, tc.src)
			if !hasRule(diags, tc.rule) {
				t.Fatalf("expected %s on %q, got %+v", tc.rule, tc.src, diags)
			}
			fixed, applied, _ := ApplyFixes([]byte(tc.src), diags, false)
			if applied == 0 {
				t.Fatalf("expected Safe fix for %s", tc.rule)
			}
			if string(fixed) != tc.want {
				t.Errorf("%s fix mismatch:\n got: %s\nwant: %s", tc.rule, string(fixed), tc.want)
			}
		})
	}

	// P0.3: PERF002 must NOT emit `lib.mergeAttrsList` fix when `lib` is not in scope
	diagsNoLib := lintString(t, `{ pkgs }: let inherit (pkgs.lib) foldl' mergeAttrs; in foldl' mergeAttrs {} xs`)
	if !hasRule(diagsNoLib, "PERF002") {
		t.Fatalf("expected PERF002 advisory even without `lib` in scope")
	}
	for _, d := range diagsNoLib {
		if d.RuleID == "PERF002" && d.Fix != nil {
			t.Errorf("PERF002 must NOT emit a Fix referencing undefined `lib`: %+v", d.Fix)
		}
	}

	// P0.4: Empty-attrset laziness safety (`PERF031`, `PERF032`, `PERF066`, `PERF166`)
	lazyThrowCases := []string{
		`{ lib, emptyAttrs }: lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) emptyAttrs`,
		`{ lib, emptyAttrs }: lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) emptyAttrs`,
		`{ lib, emptyAttrs }: lib.overrideExisting emptyAttrs (throw "boom")`,
	}
	for _, src := range lazyThrowCases {
		diags := lintString(t, src)
		fixed, applied, _ := ApplyFixes([]byte(src), diags, false)
		if applied != 0 || string(fixed) != src {
			t.Errorf("must NOT auto-fix throwing rhs on potentially empty attrset:\n orig: %s\nfixed: %s", src, string(fixed))
		}
	}

	// P1: Precision calibration checks
	// PERF018: skip leaf metadata `with` namespaces inside outer `with`
	if diags := lintString(t, `{ lib }: with lib; { meta = { licenses = with lib.licenses; [ mit ]; maintainers = with maintainers; [ alice ]; }; type = with types; nullOr str; }`); hasRule(diags, "PERF018") {
		t.Errorf("unexpected PERF018 on leaf metadata with scopes: %+v", diags)
	}
	// PERF014: exact `<nixpkgs>` only, skip `<nixpkgs/...>` subpaths and formal defaults
	if diags := lintString(t, `xs: map (x: import <nixpkgs/nixos/modules/testing/test-instrumentation.nix> x) xs`); hasRule(diags, "PERF014") {
		t.Errorf("unexpected PERF014 on <nixpkgs/...> subpath: %+v", diags)
	}
	if diags := lintString(t, `{ pkgs ? import <nixpkgs> {} }: pkgs`); hasRule(diags, "PERF014") {
		t.Errorf("unexpected PERF014 on formal default: %+v", diags)
	}
	// PERF090: skip dontBuild = true and stdenvNoCC
	if diags := lintString(t, `{ stdenv }: stdenv.mkDerivation { pname = "x"; version = "1"; dontUnpack = true; dontBuild = true; installPhase = "true"; }`); hasRule(diags, "PERF090") {
		t.Errorf("unexpected PERF090 when dontBuild = true: %+v", diags)
	}
	if diags := lintString(t, `{ stdenvNoCC }: stdenvNoCC.mkDerivation { pname = "x"; version = "1"; dontUnpack = true; installPhase = "true"; }`); hasRule(diags, "PERF090") {
		t.Errorf("unexpected PERF090 on stdenvNoCC: %+v", diags)
	}
	// PERF104: skip top-level file lambdas and finalAttrs lambdas
	if diags := lintString(t, `{ stdenv, arch }: stdenv.mkDerivation (finalAttrs: { name = "x"; f = { x86 = 1; arm = 2; }.${arch}; })`); hasRule(diags, "PERF104") {
		t.Errorf("unexpected PERF104 in finalAttrs lambda: %+v", diags)
	}
	// PERF023: exclude optional-dependencies
	if diags := lintString(t, `{ lib, finalAttrs }: lib.flatten (builtins.attrValues finalAttrs.passthru.optional-dependencies)`); hasRule(diags, "PERF023") {
		t.Errorf("unexpected PERF023 on optional-dependencies: %+v", diags)
	}
	// PERF081: skip formal default `system ? builtins.currentSystem`
	if diags := lintString(t, `{ system ? builtins.currentSystem }: system`); hasRule(diags, "PERF081") {
		t.Errorf("unexpected PERF081 on formal default system ? builtins.currentSystem: %+v", diags)
	}
	if diags := lintString(t, `let s = builtins.currentSystem; in s`); !hasRule(diags, "PERF081") {
		t.Errorf("expected PERF081 on unconditional builtins.currentSystem")
	}
	// PERF123: count flags per wrapProgram invocation
	multiWrap := "''\nwrapProgram $out/bin/a --prefix PATH : x --prefix PATH : y\nwrapProgram $out/bin/b --prefix PATH : z --prefix PATH : w\n''"
	if diags := lintString(t, multiWrap); hasRule(diags, "PERF123") {
		t.Errorf("unexpected PERF123 across separate wrapProgram invocations: %+v", diags)
	}
	// PERF016: skip `src = ./.;` inside cleanSourceWith / fileset.toSource
	if diags := lintString(t, `{ lib }: lib.cleanSourceWith { src = ./.; filter = p: t: true; }`); hasRule(diags, "PERF016") {
		t.Errorf("unexpected PERF016 inside cleanSourceWith: %+v", diags)
	}
	// PERF004: skip tiny literal lists (len <= 3)
	if diags := lintString(t, `{ lib }: builtins.foldl' lib.recursiveUpdate {} [ a b c ]`); hasRule(diags, "PERF004") {
		t.Errorf("unexpected PERF004 on 3-element literal list: %+v", diags)
	}
	if diags := lintString(t, `{ lib }: builtins.foldl' lib.recursiveUpdate {} [ a b c d ]`); !hasRule(diags, "PERF004") {
		t.Errorf("expected PERF004 on 4-element literal list")
	}
	// PERF229: track lexical binding scope (separate lambdas with same param name `value:`)
	if diags := lintString(t, `[ (value: builtins.fromJSON value) (value: builtins.fromJSON value) ]`); hasRule(diags, "PERF229") {
		t.Errorf("unexpected PERF229 across distinct lambda parameter scopes: %+v", diags)
	}
	// PERF021: constant-path `import ./const.nix` is memoized by Nix
	if diags := lintString(t, `xs: builtins.map (x: import ./const.nix) xs`); hasRule(diags, "PERF021") {
		t.Errorf("unexpected PERF021 on memoized constant-path import: %+v", diags)
	}
	// PERF070: also detect types.attrsOf types.str
	if diags := lintString(t, `{ lib }: lib.types.attrsOf lib.types.str`); !hasRule(diags, "PERF070") {
		t.Errorf("expected PERF070 on lib.types.attrsOf lib.types.str")
	}

	// P1: PERF079 cross-file precision (subpaths, formal defaults, different args)
	dir79 := t.TempDir()
	files79 := map[string]string{
		"a.nix":       `{ pkgs ? import <nixpkgs> {} }: import ./factory.nix { v = "1"; }`,
		"b.nix":       `{ pkgs ? import <nixpkgs> {} }: import ./factory.nix { v = "2"; }`,
		"c.nix":       `import <nixpkgs/lib> {}`,
		"d.nix":       `import <nixpkgs/nixos> {}`,
		"e.nix":       `import ./factory.nix { v = "3"; }`,
		"factory.nix": `{ v }: v`,
	}
	for name, body := range files79 {
		if err := os.WriteFile(filepath.Join(dir79, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res79, err := RunPaths([]string{dir79}, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hasRule(res79.Diagnostics, "PERF079") {
		t.Errorf("unexpected PERF079 on subpaths/formal-defaults/different-args: %+v", res79.Diagnostics)
	}

	// P2: Metadata & comment hygiene
	if m, ok := LookupRule("PERF058"); !ok || !m.AutoFixable {
		t.Errorf("PERF058 AutoFixable should be true, got %+v", m)
	}
	if m, ok := LookupRule("PERF233"); !ok || !m.AutoFixable {
		t.Errorf("PERF233 AutoFixable should be true, got %+v", m)
	}
	if m, ok := LookupRule("PERF078"); !ok || m.AutoFixable {
		t.Errorf("PERF078 AutoFixable MUST remain false, got %+v", m)
	}
	if m, ok := LookupRule("PERF222"); !ok || m.Category != "complexity" {
		t.Errorf("PERF222 Category should be complexity, got %+v", m)
	}
	if m, ok := LookupRule("PERF196"); !ok || m.Severity != SeverityInfo {
		t.Errorf("PERF196 Severity should be info, got %+v", m)
	}
	// PERF043 must fire cleanly on its own BadExample
	if m, ok := LookupRule("PERF043"); !ok || !hasRule(lintString(t, m.BadExample), "PERF043") {
		t.Errorf("PERF043 must fire on its own BadExample %q", m.BadExample)
	}
	// Inline comment preservation: PERF038, PERF175, PERF069, PERF239 must skip auto-fix when comments sit inside span
	commentFixCases := []struct {
		rule string
		src  string
	}{
		{"PERF038", "a ++ b ++ c ++\n# keep comment\nd ++ e ++ f ++ g"},
		{"PERF175", "{ lib, c }: lib.optionalString c \"a\" +\n# keep comment\nlib.optionalString (!c) \"b\""},
		{"PERF069", "{ lib, xs }: lib.pipe xs [\n# keep comment\n  (x: x + 1)\n]"},
		{"PERF239", "{ lib, xs }: lib.pipe xs [\n# keep comment\n  (builtins.map (y: y + 1))\n  lib.reverseList\n  (builtins.filter (x: x > 4))\n  builtins.length\n] > 0"},
	}
	for _, tc := range commentFixCases {
		diags := lintString(t, tc.src)
		if !hasRule(diags, tc.rule) {
			t.Errorf("expected advisory %s on commented span %q", tc.rule, tc.src)
		}
		for _, d := range diags {
			if d.RuleID == tc.rule && d.Fix != nil {
				t.Errorf("%s must skip auto-fix when inline comments exist inside replaced span", tc.rule)
			}
		}
	}
}
