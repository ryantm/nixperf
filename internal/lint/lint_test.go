package lint

import (
	"os"
	"os/exec"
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

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := lintString(t, tc.expr)
			if !hasRule(diags, tc.rule) {
				t.Fatalf("expected rule %s on %q", tc.rule, tc.expr)
			}
			fixed, applied, _ := ApplyFixes([]byte(tc.expr), diags, tc.includeUnsafe)
			if applied == 0 {
				t.Fatalf("expected deterministic fix to be applied for %s", tc.rule)
			}
			// Re-parse and ensure rule is resolved.
			afterDiags := lintString(t, string(fixed))
			if hasRule(afterDiags, tc.rule) {
				t.Fatalf("rule %s still triggered after fix!\nbefore: %s\nafter:  %s", tc.rule, tc.expr, string(fixed))
			}
			// Prove semantic equivalence with real Nix evaluator!
			beforeVal := evalJSON(t, tc.expr)
			afterVal := evalJSON(t, string(fixed))
			if beforeVal != afterVal {
				t.Fatalf("semantic mismatch after fix!\nbefore (%s): %s\nafter  (%s): %s",
					tc.expr, beforeVal, string(fixed), afterVal)
			}
			t.Logf("verified %s: %q -> %q == %s", tc.rule, tc.expr, string(fixed), afterVal)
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

	// PERF026 enhanced: legacy lib.fold
	if diags := lintString(t, `lib.fold (x: acc: acc // x) {} sets`); !hasRule(diags, "PERF026") {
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
