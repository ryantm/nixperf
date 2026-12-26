package absint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestPolyOperations(t *testing.T) {
	c1 := PolyConst(1)
	n := PolyN(1)
	n2 := PolyN2(1)
	n3 := PolyN3(1)
	exp := PolyExp()

	if c1.BigO() != "O(1)" || c1.DominantDegree() != 0 {
		t.Fatalf("expected O(1)/0, got %s/%d", c1.BigO(), c1.DominantDegree())
	}
	if n.BigO() != "O(N)" || n.DominantDegree() != 1 {
		t.Fatalf("expected O(N)/1, got %s/%d", n.BigO(), n.DominantDegree())
	}
	prod := n.Mul(n)
	if prod.BigO() != "O(N^2)" || prod.DominantDegree() != 2 || prod.C2 != 1 {
		t.Fatalf("expected N*N = N^2, got %+v (%s)", prod, prod.String())
	}
	cube := prod.Mul(n)
	if cube.BigO() != "O(N^3)" || cube.DominantDegree() != 3 || cube.C3 != 1 {
		t.Fatalf("expected N^2*N = N^3, got %+v (%s)", cube, cube.String())
	}
	// Degree > 3 saturates into C3 rather than dropping degree.
	quartic := n2.Mul(n2)
	if quartic.DominantDegree() != 3 || quartic.BigO() != "O(N^3)" {
		t.Fatalf("expected degree saturation to O(N^3), got %s", quartic.BigO())
	}
	if exp.BigO() != "O(2^N)" || exp.DominantDegree() != DegreeExp {
		t.Fatalf("expected O(2^N), got %s/%d", exp.BigO(), exp.DominantDegree())
	}
	sum := c1.Add(n).Add(n2)
	if got := sum.String(); got != "N^2 + N + 1" {
		t.Fatalf("expected 'N^2 + N + 1', got %q", got)
	}
	joined := n.Max(n3)
	if joined.BigO() != "O(N^3)" || joined.C1 != 1 || joined.C3 != 1 {
		t.Fatalf("unexpected Max: %+v", joined)
	}
	if !PolyZero().Mul(exp).IsZero() {
		t.Fatalf("expected 0 * 2^N == 0")
	}
}

func TestMultiHopQuadraticFoldThreeHops(t *testing.T) {
	cases := []struct {
		name string
		expr string
		op   string
	}{
		{
			name: "3-hop list concat ++",
			expr: `
xs:
let
  hop1 = acc: x: acc ++ [ x ];
  hop2 = acc: x: hop1 acc x;
  hop3 = acc: x: hop2 acc x;
in
builtins.foldl' hop3 [] xs
`,
			op: "++",
		},
		{
			name: "3-hop attrset update //",
			expr: `
xs:
let
  hop1 = acc: x: acc // { ${x} = 1; };
  hop2 = acc: x: hop1 acc x;
  hop3 = acc: x: hop2 acc x;
in
builtins.foldl' hop3 {} xs
`,
			op: "//",
		},
		{
			name: "3-hop string concat +",
			expr: `
xs:
let
  hop1 = acc: x: acc + x;
  hop2 = acc: x: hop1 acc x;
  hop3 = acc: x: hop2 acc x;
in
builtins.foldl' hop3 "" xs
`,
			op: "+",
		},
		{
			name: "3-hop foldr list concat",
			expr: `
xs:
let
  hop1 = x: acc: [ x ] ++ acc;
  hop2 = x: acc: hop1 x acc;
  hop3 = x: acc: hop2 x acc;
in
lib.foldr hop3 [] xs
`,
			op: "++",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			found := findByKind(rep.Findings, KindQuadraticFold)
			if found == nil {
				t.Fatalf("expected %q finding, got %+v", KindQuadraticFold, rep.Findings)
			}
			if found.BigO != "O(N^2)" {
				t.Fatalf("expected O(N^2), got %s (poly=%s)", found.BigO, found.Polynomial)
			}
			if !strings.Contains(found.Explanation, tc.op) {
				t.Fatalf("expected explanation to mention %q, got %q", tc.op, found.Explanation)
			}
		})
	}
}

func TestCustomRecursiveQuadratic(t *testing.T) {
	cases := []struct {
		name string
		expr string
	}{
		{
			name: "tail recursive list acc ++ [i]",
			expr: `
n:
let
  go = acc: i:
    if i <= 0 then acc
    else go (acc ++ [ i ]) (i - 1);
in
go [] n
`,
		},
		{
			name: "tail recursive attrset acc // {...}",
			expr: `
n:
let
  go = acc: i:
    if i <= 0 then acc
    else go (acc // { k = i; }) (i - 1);
in
go {} n
`,
		},
		{
			name: "tail recursive string acc + s",
			expr: `
n:
let
  go = acc: i:
    if i <= 0 then acc
    else go (acc + "a") (i - 1);
in
go "" n
`,
		},
		{
			name: "non-tail recursive list concat",
			expr: `
xs:
let
  go = l:
    if l == [] then []
    else [ (builtins.head l) ] ++ go (builtins.tail l);
in
go xs
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			found := findByKind(rep.Findings, KindRecursiveQuadratic)
			if found == nil {
				t.Fatalf("expected %q finding, got %+v", KindRecursiveQuadratic, rep.Findings)
			}
			if found.BigO != "O(N^2)" {
				t.Fatalf("expected O(N^2), got %s (poly=%s)", found.BigO, found.Polynomial)
			}
		})
	}
}

func TestExponentialRecursionFib(t *testing.T) {
	expr := `
x:
let
  fib = n:
    if n <= 1 then n
    else fib (n - 1) + fib (n - 2);
in
fib x
`
	rep, err := AnalyzeExpr(expr)
	if err != nil {
		t.Fatalf("AnalyzeExpr error: %v", err)
	}
	found := findByKind(rep.Findings, KindExponentialRecursion)
	if found == nil {
		t.Fatalf("expected %q finding, got %+v", KindExponentialRecursion, rep.Findings)
	}
	if found.BigO != "O(2^N)" {
		t.Fatalf("expected O(2^N), got %s (poly=%s)", found.BigO, found.Polynomial)
	}
}

func TestNonExponentialRecursionNotFlagged(t *testing.T) {
	cases := []struct {
		name string
		expr string
	}{
		{
			name: "binary search mutually exclusive branches",
			expr: `
xs: target:
let
  search = lo: hi:
    if lo >= hi then -1
    else if target < lo then search lo (hi - 1)
    else search (lo + 1) hi;
in
search 0 100
`,
		},
		{
			name: "divide and conquer halving",
			expr: `
n:
let
  dc = start: len:
    if len <= 1 then start
    else dc start (len / 2) + dc (start + len / 2) (len - len / 2);
in
dc 0 n
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			if f := findByKind(rep.Findings, KindExponentialRecursion); f != nil {
				t.Fatalf("unexpected exponential_recursion finding: %+v", f)
			}
		})
	}
}

func TestNestedLinearScan(t *testing.T) {
	cases := []struct {
		name     string
		expr     string
		wantBigO string
	}{
		{
			name:     "map with elem",
			expr:     `xs: ys: map (x: builtins.elem x ys) xs`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "filter with elem",
			expr:     `xs: ys: builtins.filter (x: builtins.elem x ys) xs`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "mapAttrs with elem",
			expr:     `s: ys: builtins.mapAttrs (k: v: builtins.elem k ys) s`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "filterAttrs with elem",
			expr:     `s: ys: lib.filterAttrs (k: v: builtins.elem k ys) s`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "any with elem",
			expr:     `xs: ys: builtins.any (x: builtins.elem x ys) xs`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "genList with elem",
			expr:     `n: ys: builtins.genList (i: builtins.elem i ys) n`,
			wantBigO: "O(N^2)",
		},
		{
			name:     "triple nested map + map + elem",
			expr:     `xs: ys: zs: map (x: map (y: builtins.elem y zs) ys) xs`,
			wantBigO: "O(N^2)", // inner map+elem emits O(N^2); total file cost is O(N^3)
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			found := findByKind(rep.Findings, KindNestedLinearScan)
			if found == nil {
				t.Fatalf("expected %q finding, got %+v", KindNestedLinearScan, rep.Findings)
			}
			if found.BigO != tc.wantBigO {
				t.Fatalf("expected %s, got %s", tc.wantBigO, found.BigO)
			}
		})
	}

	// Verify triple-nested total cost reaches O(N^3).
	rep3, err := AnalyzeExpr(`xs: ys: zs: map (x: map (y: builtins.elem y zs) ys) xs`)
	if err != nil {
		t.Fatalf("AnalyzeExpr error: %v", err)
	}
	if rep3.BigO != "O(N^3)" {
		t.Fatalf("expected total cost O(N^3) for triple-nested scan, got %s (poly=%s)", rep3.BigO, rep3.Polynomial)
	}
}

func TestThunkTowerDetectionAndSeqSuppression(t *testing.T) {
	t.Run("foldl' container accumulator without seq", func(t *testing.T) {
		expr := `
xs:
builtins.foldl' (acc: x: { sum = acc.sum + x; count = acc.count + 1; }) { sum = 0; count = 0; } xs
`
		rep, err := AnalyzeExpr(expr)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		found := findByKind(rep.Findings, KindThunkTower)
		if found == nil {
			t.Fatalf("expected %q finding, got %+v", KindThunkTower, rep.Findings)
		}
		if found.BigO != "O(N)" {
			t.Fatalf("expected O(N) thunk depth, got %s", found.BigO)
		}
	})

	t.Run("foldl' container accumulator WITH builtins.seq -> zero findings", func(t *testing.T) {
		expr := `
xs:
builtins.foldl' (acc: x:
  let
    s = acc.sum + x;
    c = acc.count + 1;
  in builtins.seq s (builtins.seq c { sum = s; count = c; })
) { sum = 0; count = 0; } xs
`
		rep, err := AnalyzeExpr(expr)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if len(rep.Findings) != 0 {
			t.Fatalf("expected 0 findings when seq forces container fields, got %+v", rep.Findings)
		}
	})

	t.Run("lazy foldl without prime", func(t *testing.T) {
		expr := `xs: lib.foldl (acc: x: acc + x) 0 xs`
		rep, err := AnalyzeExpr(expr)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if findByKind(rep.Findings, KindThunkTower) == nil {
			t.Fatalf("expected %q finding for lazy foldl, got %+v", KindThunkTower, rep.Findings)
		}
	})

	t.Run("unforced recursive accumulator thunk tower", func(t *testing.T) {
		expr := `
n:
let
  go = acc: i:
    if i <= 0 then acc
    else go (acc + i) (i - 1);
in
go 0 n
`
		rep, err := AnalyzeExpr(expr)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if findByKind(rep.Findings, KindThunkTower) == nil {
			t.Fatalf("expected %q finding for unforced recursive acc, got %+v", KindThunkTower, rep.Findings)
		}
	})

	t.Run("forced recursive accumulator with builtins.seq -> zero findings", func(t *testing.T) {
		expr := `
n:
let
  go = acc: i:
    if i <= 0 then acc
    else builtins.seq acc (go (acc + i) (i - 1));
in
go 0 n
`
		rep, err := AnalyzeExpr(expr)
		if err != nil {
			t.Fatalf("AnalyzeExpr error: %v", err)
		}
		if len(rep.Findings) != 0 {
			t.Fatalf("expected 0 findings for seq-forced recursion, got %+v", rep.Findings)
		}
	})
}

func TestLinearOperationsZeroFalsePositives(t *testing.T) {
	linearCases := []struct {
		name string
		expr string
	}{
		{
			name: "linear map",
			expr: `xs: map (x: x + 1) xs`,
		},
		{
			name: "linear concatMap with fixed small list",
			expr: `xs: builtins.concatMap (x: [ x (x + 1) ]) xs`,
		},
		{
			name: "linear listToAttrs over map",
			expr: `xs: builtins.listToAttrs (map (x: { name = x; value = 1; }) xs)`,
		},
		{
			name: "linear foldl' integer sum",
			expr: `xs: builtins.foldl' (acc: x: acc + x) 0 xs`,
		},
		{
			name: "linear attrNames + attrValues + length",
			expr: `s: (builtins.length (builtins.attrNames s)) + (builtins.length (builtins.attrValues s))`,
		},
		{
			name: "linear mapAttrs and filterAttrs",
			expr: `s: builtins.mapAttrs (k: v: v + 1) (lib.filterAttrs (k: v: v != null) s)`,
		},
		{
			name: "linear genList",
			expr: `n: builtins.genList (i: i * 2) n`,
		},
		{
			name: "linear concatStringsSep",
			expr: `xs: builtins.concatStringsSep "," xs`,
		},
		{
			name: "findFirst constant-shape attrset foldl'",
			expr: `
pred: default: list:
let
  result = builtins.foldl' (
    acc: el:
    if !acc.found && pred el then { found = true; value = el; } else acc
  ) { found = false; } list;
in
if result.found then result.value else default
`,
		},
	}

	for _, tc := range linearCases {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.expr)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			if len(rep.Findings) != 0 {
				t.Fatalf("expected 0 findings (zero false positives) for %s, got: %+v", tc.name, rep.Findings)
			}
			if rep.TotalCost.DominantDegree() > 1 {
				t.Fatalf("expected <= O(N) cost for %s, got %s (%s)", tc.name, rep.BigO, rep.Polynomial)
			}
		})
	}
}

func TestCyclicAndInfiniteRecursionTermination(t *testing.T) {
	cyclicExprs := []struct {
		name string
		expr string
	}{
		{
			name: "direct infinite recursion",
			expr: `let f = x: f x; in f 1`,
		},
		{
			name: "mutual infinite recursion",
			expr: `let a = x: b x; b = x: a x; in a 1`,
		},
		{
			name: "3-way mutual infinite recursion",
			expr: `let a = x: b x; b = x: c x; c = x: a x; in a 1`,
		},
		{
			name: "cyclic non-function let binding",
			expr: `let x = x; in x`,
		},
		{
			name: "cyclic rec attrset",
			expr: `rec { a = b; b = a; }`,
		},
		{
			name: "self-applying Y-combinator style loop",
			expr: `let omega = f: f f; in omega omega`,
		},
	}

	for _, tc := range cyclicExprs {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			rep, err := AnalyzeExpr(tc.expr)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("AnalyzeExpr error: %v", err)
			}
			if rep == nil {
				t.Fatalf("expected non-nil report")
			}
			if elapsed > 10*time.Millisecond {
				t.Fatalf("widening termination took %s (must be < 10ms)", elapsed)
			}
		})
	}
}

func TestAnalyzePathsAndFormatters(t *testing.T) {
	dir := t.TempDir()
	goodFile := filepath.Join(dir, "linear.nix")
	badFile := filepath.Join(dir, "quad.nix")
	excludedDir := filepath.Join(dir, "vendor")
	if err := os.MkdirAll(excludedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	excludedFile := filepath.Join(excludedDir, "ignored.nix")

	if err := os.WriteFile(goodFile, []byte(`xs: map (x: x + 1) xs`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badFile, []byte(`xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(excludedFile, []byte(`xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs`), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := AnalyzePaths([]string{dir}, []string{"vendor"})
	if err != nil {
		t.Fatalf("AnalyzePaths error: %v", err)
	}
	if rep.FilesScanned != 2 {
		t.Fatalf("expected 2 files scanned (vendor excluded), got %d", rep.FilesScanned)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Kind != KindQuadraticFold {
		t.Fatalf("expected 1 quadratic_fold finding, got %+v", rep.Findings)
	}

	llm := FormatLLM(rep)
	if !strings.Contains(llm, "quadratic_fold") || !strings.Contains(llm, "O(N^2)") {
		t.Fatalf("FormatLLM output missing expected content:\n%s", llm)
	}

	js, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON error: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(js), &parsed); err != nil {
		t.Fatalf("FormatJSON produced invalid JSON: %v\n%s", err, js)
	}
	if int(parsed["files_scanned"].(float64)) != 2 {
		t.Fatalf("unexpected files_scanned in JSON: %v", parsed["files_scanned"])
	}
}

func TestRealNixpkgsLibLists(t *testing.T) {
	listsPath := "/home/ryantm/p/nixpkgs/lib/lists.nix"
	if _, err := os.Stat(listsPath); err != nil {
		t.Skipf("nixpkgs not present at %s: %v", listsPath, err)
	}

	start := time.Now()
	rep, err := AnalyzePaths([]string{listsPath}, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("AnalyzePaths(%s) failed: %v", listsPath, err)
	}
	if rep.FilesScanned != 1 {
		t.Fatalf("expected 1 file scanned, got %d", rep.FilesScanned)
	}
	if rep.ParseErrors != 0 {
		t.Fatalf("expected 0 parse errors on nixpkgs/lib/lists.nix, got %d", rep.ParseErrors)
	}

	t.Logf("Scanned nixpkgs/lib/lists.nix in %s: %d findings", elapsed, len(rep.Findings))
	for _, f := range rep.Findings {
		t.Logf("  %s:%d:%d [%s] %s (%s, poly=%s) — %s",
			filepath.Base(f.File), f.Line, f.Col, f.Kind, f.FunctionName, f.BigO, f.Polynomial, f.Explanation)
	}

	// Verify known real O(N^2) functions in nixpkgs/lib/lists.nix are detected!
	wantFns := map[string]bool{
		"unique":         false,
		"intersectLists": false,
		"subtractLists":  false,
	}
	for _, f := range rep.Findings {
		if _, ok := wantFns[f.FunctionName]; ok {
			wantFns[f.FunctionName] = true
		}
	}
	for fn, hit := range wantFns {
		if !hit {
			t.Errorf("expected real nixpkgs/lib/lists.nix quadratic function %q to be detected", fn)
		}
	}

	// Verify linear `count`, `findFirst`, `findFirstIndex`, and `uniqueStrings` are NOT falsely flagged.
	for _, f := range rep.Findings {
		if f.FunctionName == "count" || f.FunctionName == "findFirst" || f.FunctionName == "findFirstIndex" || f.FunctionName == "uniqueStrings" {
			t.Errorf("unexpected false positive on linear nixpkgs function %q: %+v", f.FunctionName, f)
		}
	}
}

func TestNilAndMalformedASTResilience(t *testing.T) {
	if rep := AnalyzeFile(nil); rep == nil || rep.BigO != "O(1)" {
		t.Fatalf("expected non-nil O(1) report for nil file, got %+v", rep)
	}
	if rep := AnalyzeFile(&nixparse.File{Path: "empty.nix"}); rep == nil || rep.BigO != "O(1)" {
		t.Fatalf("expected non-nil O(1) report for nil root, got %+v", rep)
	}
	// Synthetic partial/nil-child AST nodes must never panic.
	nilRoots := []nixparse.Expr{
		&nixparse.AppExpr{},
		&nixparse.IfExpr{},
		&nixparse.BinaryExpr{Op: nixparse.TokConcat},
		&nixparse.BinaryExpr{Op: nixparse.TokUpdate},
		&nixparse.BinaryExpr{Op: nixparse.TokPlus},
		&nixparse.UnaryExpr{Op: nixparse.TokNot},
		&nixparse.SelectExpr{},
		&nixparse.HasAttrExpr{},
		&nixparse.LetExpr{Bindings: []nixparse.Binding{&nixparse.AttrBinding{}, &nixparse.InheritBinding{}}},
		&nixparse.AttrSetExpr{Rec: true, Bindings: []nixparse.Binding{&nixparse.AttrBinding{}, &nixparse.InheritBinding{}}},
		&nixparse.LambdaExpr{Param: "x"},
		&nixparse.WithExpr{},
		&nixparse.AssertExpr{},
		&nixparse.ParenExpr{},
	}
	for i, root := range nilRoots {
		rep := AnalyzeFile(&nixparse.File{Path: "partial.nix", Root: root})
		if rep == nil {
			t.Fatalf("case %d returned nil report", i)
		}
	}
	// Malformed Nix syntax returns error and partial report without panicking.
	rep, err := AnalyzeExpr(`let x = [ 1 2`)
	if err == nil || rep == nil {
		t.Fatalf("expected parse error + non-nil partial report, got rep=%+v err=%v", rep, err)
	}
}

func findByKind(findings []Finding, kind string) *Finding {
	for i := range findings {
		if findings[i].Kind == kind {
			return &findings[i]
		}
	}
	return nil
}
