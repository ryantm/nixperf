package complexity

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHuntASTInferenceUnit(t *testing.T) {
	tmp := t.TempDir()
	libPath := filepath.Join(tmp, "sample.nix")
	src := `
{ lib }:
rec {
  inherit (builtins) length filter;
  quadList = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [ ] xs;
  pointFreeQuad = builtins.foldl' (acc: x: acc ++ [ x ]) [ ];
  joinStrs = strs: builtins.concatStringsSep "," strs;
  mapSet = attrs: builtins.attrNames attrs;
  strLen = str: builtins.stringLength str;
  fib = n: if n <= 1 then n else fib (n - 1) + fib (n - 2);
}
`
	if err := os.WriteFile(libPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	meta := parseLibraryAST(libPath)
	if meta == nil {
		t.Fatal("expected non-nil AST metadata")
	}
	if !meta.ExpectsLib {
		t.Error("expected ExpectsLib=true for `{ lib }:` file")
	}

	checks := map[string]string{
		"quadList":      "list<int>",
		"pointFreeQuad": "list<int>",
		"joinStrs":      "list<str>",
		"mapSet":        "attrs<int>",
		"strLen":        "str(len=n)",
		"fib":           "int(n)",
		"length":        "list<int>",
		"filter":        "pred(x: x > 0)",
	}
	for fn, wantFirstShape := range checks {
		fm := meta.Funcs[fn]
		if fm == nil {
			t.Errorf("missing AST metadata for %s", fn)
			continue
		}
		cands := synthesizeCandidates(fn, fm)
		if len(cands) == 0 || len(cands[0].shapes) == 0 {
			t.Errorf("%s: no candidates synthesized", fn)
			continue
		}
		if got := cands[0].shapes[0].label; got != wantFirstShape {
			t.Errorf("%s: first inferred shape = %q, want %q (call=%s)", fn, got, wantFirstShape, cands[0].call)
		}
	}

	// Verify nixPathExpr safely escapes paths with spaces and ${.
	p := nixPathExpr("/tmp/my dir/${weird}/lib.nix")
	if !strings.Contains(p, `\$`) || !strings.Contains(p, "my dir") {
		t.Errorf("unexpected nixPathExpr output: %s", p)
	}

	// Verify formatting and JSON serialization on a synthetic HuntReport.
	rep := &HuntReport{
		File:             libPath,
		Evaluator:        "nix",
		Sizes:            []int{20, 40, 80, 160},
		TotalExported:    2,
		TestedCount:      2,
		SuperlinearCount: 1,
		Superlinear: []HuntFinding{
			{
				Name:           "quadList",
				Line:           5,
				InferredShapes: []string{"list<int>"},
				Harness:        "n: ...",
				OverallBigO:    "O(N^2)",
				Superlinear:    true,
				DominantMetric: "list.elements",
				DominantFit:    FitComplexity([]int{20, 40, 80, 160}, []float64{400, 1600, 6400, 25600}),
			},
		},
		LinearBaselines: []HuntFinding{
			{
				Name:           "length",
				InferredShapes: []string{"list<int>"},
				OverallBigO:    "O(N)",
				DominantMetric: "list.elements",
				DominantFit:    FitComplexity([]int{20, 40, 80, 160}, []float64{20, 40, 80, 160}),
			},
		},
	}
	llm := FormatHuntLLM(rep)
	if !strings.Contains(llm, "quadList") || !strings.Contains(llm, "O(N^2)") || !strings.Contains(llm, "Linear / Sublinear Baselines") {
		t.Errorf("unexpected FormatHuntLLM output:\n%s", llm)
	}
	js, err := FormatHuntJSON(rep)
	if err != nil {
		t.Fatalf("FormatHuntJSON error: %v", err)
	}
	var decoded HuntReport
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("invalid HuntReport JSON: %v", err)
	}
	if decoded.SuperlinearCount != 1 || len(decoded.Superlinear) != 1 || decoded.Superlinear[0].Name != "quadList" {
		t.Errorf("unexpected decoded HuntReport: %+v", decoded)
	}
}

func TestHuntSyntheticLibraryLive(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}

	tmp := t.TempDir()
	libPath := filepath.Join(tmp, "mylib.nix")
	src := `
rec {
  # O(N^2) list concatenation
  quadConcat = list: builtins.foldl' (acc: x: acc ++ [ x ]) [ ] list;

  # O(N^2) attrset update accumulation
  quadAttrUpdate = attrs: builtins.foldl' (acc: k: acc // { ${k} = attrs.${k}; }) { } (builtins.attrNames attrs);

  # O(1.62^N) exponential Fibonacci
  expFib = n:
    let go = k: if k <= 1 then k else go (k - 1) + go (k - 2);
    in go n;

  # Linear / sublinear baselines
  linMap = xs: builtins.map (x: x + 1) xs;
  joinStrs = strs: builtins.concatStringsSep "," strs;
  strLen = str: builtins.stringLength str;
  filterPred = pred: list: builtins.filter pred list;
  sortList = cmp: list: builtins.sort cmp list;

  # Non-functions and throwing aliases must be safely ignored
  version = "1.0";
  removedFn = throw "deprecated alias";
}
`
	if err := os.WriteFile(libPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := RunHunt(context.Background(), HuntOptions{
		File:           libPath,
		Evaluator:      "nix",
		Sizes:          []int{20, 40, 80, 160},
		Strict:         true,
		PerFuncTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunHunt failed: %v", err)
	}

	t.Log("Synthetic hunt report:\n" + FormatHuntLLM(rep))

	superByName := make(map[string]HuntFinding)
	for _, f := range rep.Superlinear {
		superByName[f.Name] = f
	}
	linByName := make(map[string]HuntFinding)
	for _, f := range rep.LinearBaselines {
		linByName[f.Name] = f
	}

	for _, wantSuper := range []string{"quadConcat", "quadAttrUpdate", "expFib"} {
		f, ok := superByName[wantSuper]
		if !ok {
			t.Errorf("expected %s to be discovered as superlinear; super=%v lin=%v skipped=%v",
				wantSuper, mapKeys(superByName), mapKeys(linByName), rep.Skipped)
		} else if !f.Superlinear {
			t.Errorf("expected %s.Superlinear=true, got %+v", wantSuper, f)
		}
	}

	// Exponential fib should be ranked #1 (worst) above quadratic functions.
	if len(rep.Superlinear) > 0 && rep.Superlinear[0].Name != "expFib" {
		t.Errorf("expected expFib ranked #1 worst bottleneck, got %s (%s)", rep.Superlinear[0].Name, rep.Superlinear[0].OverallBigO)
	}

	for _, wantLin := range []string{"linMap", "joinStrs", "strLen", "filterPred", "sortList"} {
		if _, ok := linByName[wantLin]; !ok {
			t.Errorf("expected %s in LinearBaselines; got super=%v lin=%v skipped=%v",
				wantLin, mapKeys(superByName), mapKeys(linByName), rep.Skipped)
		}
	}

	// Ensure JSON marshals cleanly (even with exponential fit).
	js, err := FormatHuntJSON(rep)
	if err != nil {
		t.Fatalf("FormatHuntJSON failed: %v", err)
	}
	if !json.Valid([]byte(js)) {
		t.Fatalf("FormatHuntJSON produced invalid JSON")
	}

	// Also verify iets backend if available on PATH.
	if _, err := exec.LookPath("iets"); err == nil {
		ietsRep, err := RunHunt(context.Background(), HuntOptions{
			File:           libPath,
			Evaluator:      "iets",
			Include:        []string{"quadConcat", "linMap"},
			Sizes:          []int{20, 40, 80, 160},
			Strict:         true,
			PerFuncTimeout: 3 * time.Second,
		})
		if err != nil {
			t.Fatalf("iets RunHunt failed: %v", err)
		}
		if ietsRep.Evaluator != "iets" || ietsRep.SuperlinearCount != 1 || ietsRep.Superlinear[0].Name != "quadConcat" {
			t.Errorf("expected iets hunt to flag quadConcat only, got:\n%s", FormatHuntLLM(ietsRep))
		}
	}
}

func TestHuntRealNixpkgsListsLive(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}
	listsPath := "/home/ryantm/p/nixpkgs/lib/lists.nix"
	if _, err := os.Stat(listsPath); err != nil {
		t.Skipf("nixpkgs lists.nix not available at %s", listsPath)
	}

	rep, err := RunHunt(context.Background(), HuntOptions{
		File:           listsPath,
		Evaluator:      "nix",
		Sizes:          []int{20, 40, 80, 160},
		Strict:         true,
		PerFuncTimeout: 4 * time.Second,
		Timeout:        60 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunHunt on nixpkgs/lib/lists.nix failed: %v", err)
	}

	t.Log("Real nixpkgs/lib/lists.nix hunt report:\n" + FormatHuntLLM(rep))

	superByName := make(map[string]HuntFinding)
	for _, f := range rep.Superlinear {
		superByName[f.Name] = f
	}
	linByName := make(map[string]HuntFinding)
	for _, f := range rep.LinearBaselines {
		linByName[f.Name] = f
	}

	u, ok := superByName["unique"]
	if !ok {
		t.Fatalf("expected nixpkgs lib.lists.unique to be discovered as superlinear!\n%s", FormatHuntLLM(rep))
	}
	if u.OverallBigO != "O(N^2)" {
		t.Errorf("expected unique to be classified as O(N^2), got %s (exp=%.2f, tail=%.2f, metric=%s)",
			u.OverallBigO, u.DominantFit.Exponent, u.DominantFit.TailExponent, u.DominantMetric)
	}

	for _, linFn := range []string{"reverseList", "length"} {
		f, ok := linByName[linFn]
		if !ok {
			t.Errorf("expected nixpkgs lib.lists.%s to be classified as linear/sublinear, got super=%v skipped=%v",
				linFn, superByName[linFn], rep.Skipped)
		} else if f.Superlinear {
			t.Errorf("expected %s.Superlinear=false, got %s", linFn, f.OverallBigO)
		}
	}

	if rep.TestedCount < 20 {
		t.Errorf("expected autonomous hunt to test at least 20 nixpkgs/lib/lists.nix functions, got %d", rep.TestedCount)
	}

	if _, err := FormatHuntJSON(rep); err != nil {
		t.Fatalf("FormatHuntJSON failed on real nixpkgs hunt: %v", err)
	}
}

func mapKeys(m map[string]HuntFinding) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
