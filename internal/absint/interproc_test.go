package absint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInterprocDirectCrossFilePropagation(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.nix")
	bPath := filepath.Join(dir, "b.nix")

	aSrc := `
{
  quad = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;
  linear = xs: map (x: x + 1) xs;
  constFn = x: x + 1;
}
`
	bSrc := `
let
  a = import ./a.nix;
in
{
  runQuad = groups: map (g: a.quad g) groups;
  runLinear = groups: map (g: a.linear g) groups;
  runConst = items: map (x: a.constFn x) items;
}
`
	if err := os.WriteFile(aPath, []byte(aSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte(bSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := AnalyzeRepo([]string{dir}, nil)
	if err != nil {
		t.Fatalf("AnalyzeRepo error: %v", err)
	}
	if rep.FilesScanned != 2 {
		t.Fatalf("expected 2 files scanned, got %d", rep.FilesScanned)
	}

	var gotQuad, gotLinear, gotConst *Finding
	for i := range rep.Findings {
		f := &rep.Findings[i]
		if f.File != bPath {
			continue
		}
		switch f.FunctionName {
		case "runQuad":
			gotQuad = f
		case "runLinear":
			gotLinear = f
		case "runConst":
			gotConst = f
		}
	}

	if gotQuad == nil {
		t.Fatalf("expected cross_file_superlinear finding for runQuad, got findings: %+v", rep.Findings)
	}
	if gotQuad.Kind != KindCrossFileSuperlinear || gotQuad.BigO != "O(N^3)" {
		t.Fatalf("expected runQuad cross_file_superlinear O(N^3), got kind=%s bigO=%s", gotQuad.Kind, gotQuad.BigO)
	}
	wantQuadChain := []string{"b.nix:runQuad", "a.nix:quad"}
	if !reflect.DeepEqual(gotQuad.CallChain, wantQuadChain) {
		t.Fatalf("expected runQuad CallChain %v, got %v", wantQuadChain, gotQuad.CallChain)
	}

	if gotLinear == nil {
		t.Fatalf("expected cross_file_superlinear finding for runLinear, got findings: %+v", rep.Findings)
	}
	if gotLinear.Kind != KindCrossFileSuperlinear || gotLinear.BigO != "O(N^2)" {
		t.Fatalf("expected runLinear cross_file_superlinear O(N^2), got kind=%s bigO=%s", gotLinear.Kind, gotLinear.BigO)
	}
	wantLinearChain := []string{"b.nix:runLinear", "a.nix:linear"}
	if !reflect.DeepEqual(gotLinear.CallChain, wantLinearChain) {
		t.Fatalf("expected runLinear CallChain %v, got %v", wantLinearChain, gotLinear.CallChain)
	}

	if gotConst != nil {
		t.Fatalf("unexpected false positive on O(1) cross-file helper runConst: %+v", gotConst)
	}
}

func TestInterprocMultiHopChainABC(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.nix")
	bPath := filepath.Join(dir, "b.nix")
	cPath := filepath.Join(dir, "c.nix")

	aSrc := `
let
  dedup = xs: builtins.foldl' (acc: x: if builtins.elem x acc then acc else acc ++ [ x ]) [] xs;
in
{
  inherit dedup;
}
`
	bSrc := `
let
  a = import ./a.nix;
in
{
  normalize = ys: a.dedup ys;
}
`
	cSrc := `
let
  b = import ./b.nix;
in
{
  processAll = groups: map (g: b.normalize g) groups;
}
`
	for p, src := range map[string]string{aPath: aSrc, bPath: bSrc, cPath: cSrc} {
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rep, err := AnalyzePaths([]string{dir}, nil)
	if err != nil {
		t.Fatalf("AnalyzePaths error: %v", err)
	}

	// b.nix is a simple wrapper without a loop: should NOT emit a redundant cross_file_superlinear finding.
	for _, f := range rep.Findings {
		if f.File == bPath {
			t.Fatalf("unexpected finding in non-looping wrapper b.nix: %+v", f)
		}
	}

	// c.nix must emit O(N^3) cross_file_superlinear with full 3-hop chain C -> B -> A.
	var cFinding *Finding
	for i := range rep.Findings {
		if rep.Findings[i].File == cPath && rep.Findings[i].Kind == KindCrossFileSuperlinear {
			cFinding = &rep.Findings[i]
			break
		}
	}
	if cFinding == nil {
		t.Fatalf("expected cross_file_superlinear finding in c.nix, got: %+v", rep.Findings)
	}
	if cFinding.BigO != "O(N^3)" {
		t.Fatalf("expected O(N^3) in c.nix, got %s (poly=%s)", cFinding.BigO, cFinding.Polynomial)
	}
	wantChain := []string{"c.nix:processAll", "b.nix:normalize", "a.nix:dedup"}
	if !reflect.DeepEqual(cFinding.CallChain, wantChain) {
		t.Fatalf("expected 3-hop CallChain %v, got %v", wantChain, cFinding.CallChain)
	}

	// Verify FormatLLM and FormatJSON render CallChain cleanly.
	llm := FormatLLM(rep)
	if !strings.Contains(llm, "cross_file_superlinear") ||
		!strings.Contains(llm, "c.nix:processAll -> b.nix:normalize -> a.nix:dedup") {
		t.Fatalf("FormatLLM missing expected cross-file call chain:\n%s", llm)
	}
	js, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON error: %v", err)
	}
	var parsed struct {
		Findings []Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(js), &parsed); err != nil {
		t.Fatalf("FormatJSON invalid JSON: %v", err)
	}
	foundChainJSON := false
	for _, f := range parsed.Findings {
		if reflect.DeepEqual(f.CallChain, wantChain) {
			foundChainJSON = true
			break
		}
	}
	if !foundChainJSON {
		t.Fatalf("FormatJSON missing call_chain %v:\n%s", wantChain, js)
	}
}

func TestInterprocDirDefaultCallPackageAndAllLoopCombinators(t *testing.T) {
	dir := t.TempDir()
	libDir := filepath.Join(dir, "helpers")
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Factory file imported via directory (`../helpers` -> `../helpers/default.nix`) and `callPackage`.
	helperSrc := `
{ lib ? null, ... }:
{
  quad = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;
}
`
	// Top-level lambda export.
	topLambdaSrc := `
xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs
`
	callerSrc := `
{ pkgs, lib }:
let
  h = import ../helpers { inherit lib; };
  pkgH = pkgs.callPackage ../helpers { };
  topQ = import ../top.nix;
in
{
  inFilter = groups: builtins.filter (g: (builtins.length (h.quad g)) > 0) groups;
  inConcatMap = groups: builtins.concatMap (g: pkgH.quad g) groups;
  inMapAttrs = attrs: builtins.mapAttrs (k: v: h.quad v) attrs;
  inGenList = n: builtins.genList (i: topQ i) n;
  inFoldl = groups: builtins.foldl' (acc: g: acc + (builtins.length (h.quad g))) 0 groups;
  inRecursion = groups:
    let
      go = xs:
        if xs == [] then 0
        else (builtins.length (h.quad (builtins.head xs))) + go (builtins.tail xs);
    in
    go groups;
}
`
	if err := os.WriteFile(filepath.Join(libDir, "default.nix"), []byte(helperSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "top.nix"), []byte(topLambdaSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	callerPath := filepath.Join(subDir, "caller.nix")
	if err := os.WriteFile(callerPath, []byte(callerSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := AnalyzeRepo([]string{dir}, nil)
	if err != nil {
		t.Fatalf("AnalyzeRepo error: %v", err)
	}

	wantFns := map[string]bool{
		"inFilter":       false,
		"inConcatMap":    false,
		"inMapAttrs":     false,
		"inGenList":      false,
		"inFoldl":        false,
		"inRecursion.go": false,
	}
	for _, f := range rep.Findings {
		if f.File != callerPath || f.Kind != KindCrossFileSuperlinear {
			continue
		}
		if f.BigO != "O(N^3)" {
			t.Errorf("expected O(N^3) for %s, got %s (chain=%v)", f.FunctionName, f.BigO, f.CallChain)
		}
		if len(f.CallChain) < 2 {
			t.Errorf("expected CallChain length >= 2 for %s, got %v", f.FunctionName, f.CallChain)
		}
		if _, ok := wantFns[f.FunctionName]; ok {
			wantFns[f.FunctionName] = true
		}
	}
	for fn, seen := range wantFns {
		if !seen {
			t.Errorf("expected cross_file_superlinear finding for %s; all caller findings: %+v", fn, rep.Findings)
		}
	}

	// Verify single-file invocation resolves relative imports on demand without inflating FilesScanned.
	singleRep, err := AnalyzePaths([]string{callerPath}, nil)
	if err != nil {
		t.Fatalf("AnalyzePaths single file error: %v", err)
	}
	if singleRep.FilesScanned != 1 {
		t.Fatalf("expected FilesScanned=1, got %d", singleRep.FilesScanned)
	}
	crossCount := 0
	for _, f := range singleRep.Findings {
		if f.Kind == KindCrossFileSuperlinear {
			crossCount++
		}
	}
	if crossCount < 5 {
		t.Fatalf("expected on-demand import resolution to emit cross_file_superlinear findings, got %d (%+v)", crossCount, singleRep.Findings)
	}
}

func TestInterprocCyclicImportsTermination(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.nix")
	bPath := filepath.Join(dir, "b.nix")
	cPath := filepath.Join(dir, "c.nix")
	selfPath := filepath.Join(dir, "self.nix")

	// 2-way mutual import cycle + 3-way cycle + self-import.
	aSrc := `
let
  b = import ./b.nix;
in
{
  quadA = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;
  useB = groups: map (g: b.quadB g) groups;
}
`
	bSrc := `
let
  a = import ./a.nix;
  c = import ./c.nix;
in
{
  quadB = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;
  useA = groups: map (g: a.quadA g) groups;
  useC = x: c.id x;
}
`
	cSrc := `
let
  a = import ./a.nix;
in
{
  id = x: x;
  refA = a;
}
`
	selfSrc := `
let
  me = import ./self.nix;
in
{
  f = x: me.f x;
}
`
	for p, s := range map[string]string{aPath: aSrc, bPath: bSrc, cPath: cSrc, selfPath: selfSrc} {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	start := time.Now()
	rep, err := AnalyzeRepo([]string{dir}, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("AnalyzeRepo on cyclic imports failed: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cyclic import analysis took too long: %s", elapsed)
	}
	if rep.FilesScanned != 4 {
		t.Fatalf("expected 4 files scanned, got %d", rep.FilesScanned)
	}

	// Verify 2-pass SCC propagation still catches useA and useB!
	foundUseA, foundUseB := false, false
	for _, f := range rep.Findings {
		if f.Kind == KindCrossFileSuperlinear && f.FunctionName == "useA" && f.BigO == "O(N^3)" {
			foundUseA = true
		}
		if f.Kind == KindCrossFileSuperlinear && f.FunctionName == "useB" && f.BigO == "O(N^3)" {
			foundUseB = true
		}
	}
	if !foundUseA || !foundUseB {
		t.Fatalf("expected cyclic SCC 2-pass propagation to detect useA=%v useB=%v; findings=%+v", foundUseA, foundUseB, rep.Findings)
	}
}

func TestKnownLibSummariesPropagation(t *testing.T) {
	cases := []struct {
		name       string
		expr       string
		wantCallee string
	}{
		{
			name:       "lib.unique in map",
			expr:       `{ lib }: groups: map (g: lib.unique g) groups`,
			wantCallee: "nixpkgs/lib:unique",
		},
		{
			name:       "lib.lists.unique in filter",
			expr:       `{ lib }: groups: builtins.filter (g: (builtins.length (lib.lists.unique g)) > 1) groups`,
			wantCallee: "nixpkgs/lib:unique",
		},
		{
			name:       "lib.allUnique in map",
			expr:       `{ lib }: groups: map (g: lib.allUnique g) groups`,
			wantCallee: "nixpkgs/lib:allUnique",
		},
		{
			name:       "lib.intersectLists in map",
			expr:       `{ lib }: groups: ys: map (g: lib.intersectLists g ys) groups`,
			wantCallee: "nixpkgs/lib:intersectLists",
		},
		{
			name:       "lib.subtractLists in concatMap",
			expr:       `{ lib }: groups: ys: builtins.concatMap (g: lib.subtractLists g ys) groups`,
			wantCallee: "nixpkgs/lib:subtractLists",
		},
		{
			name:       "lib.mutuallyExclusive in filter",
			expr:       `{ lib }: groups: ys: builtins.filter (g: lib.mutuallyExclusive g ys) groups`,
			wantCallee: "nixpkgs/lib:mutuallyExclusive",
		},
		{
			name:       "lib.toposort in mapAttrs",
			expr:       `{ lib }: cmp: sets: builtins.mapAttrs (k: v: lib.toposort cmp v) sets`,
			wantCallee: "nixpkgs/lib:toposort",
		},
		{
			name:       "lib.listDfs in map",
			expr:       `{ lib }: op: groups: map (g: lib.listDfs true op g) groups`,
			wantCallee: "nixpkgs/lib:listDfs",
		},
		{
			name:       "lib.levenshtein in map",
			expr:       `{ lib }: target: words: map (w: lib.levenshtein target w) words`,
			wantCallee: "nixpkgs/lib:levenshtein",
		},
		{
			name:       "with lib unique in map",
			expr:       `{ lib }: with lib; groups: map (g: unique g) groups`,
			wantCallee: "nixpkgs/lib:unique",
		},
		{
			name:       "inherit (lib) unique in map",
			expr:       `{ lib }: let inherit (lib) unique; in groups: map (g: unique g) groups`,
			wantCallee: "nixpkgs/lib:unique",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			f := findByKind(rep.Findings, KindCrossFileSuperlinear)
			if f == nil {
				t.Fatalf("expected %q finding, got: %+v", KindCrossFileSuperlinear, rep.Findings)
			}
			if f.BigO != "O(N^3)" {
				t.Fatalf("expected O(N^3), got %s (poly=%s)", f.BigO, f.Polynomial)
			}
			foundCallee := false
			for _, c := range f.CallChain {
				if c == tc.wantCallee {
					foundCallee = true
					break
				}
			}
			if !foundCallee {
				t.Fatalf("expected CallChain to include %q, got %v", tc.wantCallee, f.CallChain)
			}
		})
	}

	// Negative FP checks: standalone lib.unique outside a loop, and constant-size literal arg inside map.
	t.Run("standalone lib.unique not flagged as cross_file_superlinear", func(t *testing.T) {
		rep, err := AnalyzeExpr(`{ lib }: xs: lib.unique xs`)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if f := findByKind(rep.Findings, KindCrossFileSuperlinear); f != nil {
			t.Fatalf("unexpected cross_file_superlinear on non-loop call: %+v", f)
		}
	})

	t.Run("constant-size literal arg to lib.unique inside map has zero FP", func(t *testing.T) {
		rep, err := AnalyzeExpr(`{ lib }: xs: map (x: lib.unique [ x ]) xs`)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if len(rep.Findings) != 0 {
			t.Fatalf("expected 0 findings on constant-size literal arg, got: %+v", rep.Findings)
		}
	})
}
