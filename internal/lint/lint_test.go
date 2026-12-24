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
