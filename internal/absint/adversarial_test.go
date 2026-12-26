package absint

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestAdversarialMutualRecursionCycles(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "two_way_mutual_recursion_let",
			src: `
let
  f = x: g x;
  g = x: f x;
in f 1
`,
		},
		{
			name: "three_way_mutual_recursion_with_branches",
			src: `
let
  a = n: if n == 0 then 0 else b (n - 1) + c (n - 1);
  b = n: if n == 0 then 1 else c (n - 1) + a (n - 1);
  c = n: if n == 0 then 2 else a (n - 1) + b (n - 1);
in a
`,
		},
		{
			name: "mutual_recursion_inside_rec_attrset",
			src: `
rec {
  f = x: g x;
  g = x: f x;
  h = x: f (g x);
}
`,
		},
		{
			name: "self_referential_rec_value_cycles",
			src: `
rec {
  a = b;
  b = c;
  c = a;
  self = self;
  listCycle = [ listCycle ];
  setCycle = { x = setCycle; };
}
`,
		},
		{
			name: "let_value_cycle_and_lambda_cycle",
			src: `
let
  x = y;
  y = x;
  fix = f: let r = f r; in r;
in fix (self: n: self n)
`,
		},
		{
			name: "y_combinator_self_application",
			src: `
let
  omega = x: x x;
in omega omega
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			rep, err := AnalyzeExpr(tc.src)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if rep == nil {
				t.Fatalf("expected non-nil report")
			}
			if elapsed > 2*time.Second {
				t.Fatalf("cycle analysis took too long: %v", elapsed)
			}
			if rep.TotalCost.C0 < 0 || rep.TotalCost.C1 < 0 || rep.TotalCost.C2 < 0 || rep.TotalCost.C3 < 0 {
				t.Fatalf("negative polynomial coefficient: %+v", rep.TotalCost)
			}
		})
	}
}

func TestAdversarialDeepLetAndWithShadowing(t *testing.T) {
	// Build deeply nested let and with shadowing chains.
	var sb strings.Builder
	const depth = 150
	for i := 0; i < depth; i++ {
		if i%2 == 0 {
			sb.WriteString("let x = 1; map = y: y; in\n")
		} else {
			sb.WriteString("with { x = 2; elem = a: b: false; };\n")
		}
	}
	sb.WriteString("x\n")

	start := time.Now()
	rep, err := AnalyzeExpr(sb.String())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if rep == nil {
		t.Fatalf("expected non-nil report")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("deep nesting took too long: %v", elapsed)
	}
	if len(rep.Findings) != 0 {
		t.Fatalf("expected 0 findings on shadowed constant expression, got %+v", rep.Findings)
	}

	// Verify lexical binding shadows `with` binding per Nix scoping rules.
	shadowSrc := `
with { f = xs: builtins.foldl' (acc: x: acc ++ [x]) [] xs; };
let
  f = xs: map (x: x + 1) xs;
in
xs: f xs
`
	rep2, err := AnalyzeExpr(shadowSrc)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	for _, f := range rep2.Findings {
		if f.Kind == KindQuadraticFold {
			t.Fatalf("lexical binding should shadow `with` binding, got false-positive finding: %+v", f)
		}
	}
}

func TestAdversarialPolynomialSaturationAndHugeNestedLoops(t *testing.T) {
	// Direct Poly saturation checks against int64 overflow.
	huge := Poly{
		C0: math.MaxInt64,
		C1: math.MaxInt64,
		C2: math.MaxInt64,
		C3: math.MaxInt64,
	}
	sum := huge.Add(huge)
	for name, c := range map[string]int64{"C0": sum.C0, "C1": sum.C1, "C2": sum.C2, "C3": sum.C3} {
		if c < 0 || c > polyMaxCoeff {
			t.Fatalf("Add overflowed/out-of-range %s=%d", name, c)
		}
	}
	prod := huge.Mul(huge)
	for name, c := range map[string]int64{"C0": prod.C0, "C1": prod.C1, "C2": prod.C2, "C3": prod.C3} {
		if c < 0 || c > polyMaxCoeff {
			t.Fatalf("Mul overflowed/out-of-range %s=%d", name, c)
		}
	}

	// Repeated squaring must saturate cleanly without negative wrap-around.
	p := PolyConst(10).Add(PolyN(10)).Add(PolyN2(10)).Add(PolyN3(10))
	for i := 0; i < 64; i++ {
		p = p.Mul(p)
		if p.C0 < 0 || p.C1 < 0 || p.C2 < 0 || p.C3 < 0 {
			t.Fatalf("iteration %d wrapped negative: %+v", i, p)
		}
		if p.C0 > polyMaxCoeff || p.C1 > polyMaxCoeff || p.C2 > polyMaxCoeff || p.C3 > polyMaxCoeff {
			t.Fatalf("iteration %d exceeded polyMaxCoeff: %+v", i, p)
		}
	}
	if p.BigO() != "O(N^3)" {
		t.Fatalf("expected O(N^3) after saturation, got %s", p.BigO())
	}

	// Negative clamping on constructors.
	if c := PolyConst(-999); !c.IsZero() {
		t.Fatalf("expected negative PolyConst to clamp to zero, got %+v", c)
	}
	if c := PolyN(math.MinInt64); !c.IsZero() {
		t.Fatalf("expected MinInt64 PolyN to clamp to zero, got %+v", c)
	}

	// Huge nested loops (8 levels of nested map) must saturate cleanly and quickly.
	nested := `
xs:
  map (a:
    map (b:
      map (c:
        map (d:
          map (e:
            map (f:
              map (g:
                map (h: a + b + c + d + e + f + g + h) xs
              ) xs
            ) xs
          ) xs
        ) xs
      ) xs
    ) xs
  ) xs
`
	start := time.Now()
	rep, err := AnalyzeExpr(nested)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("huge nested loops took too long")
	}
	if rep.TotalCost.C3 <= 0 || rep.TotalCost.C3 > polyMaxCoeff {
		t.Fatalf("expected saturated positive C3, got %+v", rep.TotalCost)
	}
	if rep.BigO != "O(N^3)" {
		t.Fatalf("expected BigO O(N^3), got %s", rep.BigO)
	}
}

func TestAdversarialMalformedEmptyAndNilASTs(t *testing.T) {
	// Nil file and nil root.
	if rep := AnalyzeFile(nil); rep == nil || rep.BigO != "O(1)" || len(rep.Findings) != 0 {
		t.Fatalf("AnalyzeFile(nil) unexpected: %+v", rep)
	}
	if rep := AnalyzeFile(&nixparse.File{Path: "empty.nix", Root: nil}); rep == nil || rep.BigO != "O(1)" {
		t.Fatalf("AnalyzeFile(nil root) unexpected: %+v", rep)
	}
	// Synthetic AST with nil child nodes.
	syntheticFiles := []*nixparse.File{
		{Path: "nil-if.nix", Root: &nixparse.IfExpr{}},
		{Path: "nil-let.nix", Root: &nixparse.LetExpr{Bindings: []nixparse.Binding{&nixparse.AttrBinding{Path: []nixparse.AttrSegment{{Static: "a"}}}}}},
		{Path: "nil-app.nix", Root: &nixparse.AppExpr{}},
		{Path: "nil-bin.nix", Root: &nixparse.BinaryExpr{Op: nixparse.TokConcat}},
		{Path: "nil-sel.nix", Root: &nixparse.SelectExpr{}},
		{Path: "nil-lam.nix", Root: &nixparse.LambdaExpr{Param: "x"}},
		{Path: "nil-with.nix", Root: &nixparse.WithExpr{}},
	}
	for _, sf := range syntheticFiles {
		rep := AnalyzeFile(sf)
		if rep == nil {
			t.Fatalf("AnalyzeFile(%s) returned nil", sf.Path)
		}
	}

	// Empty, whitespace, comments-only, and broken syntax Nix inputs.
	malformedInputs := []string{
		"",
		"   \n\t  ",
		"# only a comment\n",
		"/* unterminated block comment",
		"let a = ; in",
		"if true then",
		"rec { a = ; b = }",
		"(((((((",
		"xs: map (x: [",
		`builtins.foldl' (acc: x: acc ++ [x]) [] (`,
		`"unterminated ${ string`,
		"1 / 0",
		"-9223372036854775808 / -1",
	}
	for i, src := range malformedInputs {
		rep, _ := AnalyzeExpr(src)
		if rep == nil {
			t.Fatalf("case %d (%q) returned nil report", i, src)
		}
	}

	// Formatters must handle nil reports cleanly.
	if out := FormatLLM(nil); !strings.Contains(out, "No files analyzed") {
		t.Fatalf("FormatLLM(nil) unexpected: %q", out)
	}
	if out, err := FormatJSON(nil); err != nil || !strings.Contains(out, `"findings": []`) {
		t.Fatalf("FormatJSON(nil) unexpected: err=%v out=%q", err, out)
	}

	// AnalyzePaths on unreadable file and empty directory.
	tmp := t.TempDir()
	rep, err := AnalyzePaths([]string{tmp}, nil)
	if err != nil || rep.FilesScanned != 0 {
		t.Fatalf("AnalyzePaths(empty dir) unexpected: rep=%+v err=%v", rep, err)
	}
	badFile := filepath.Join(tmp, "broken.nix")
	if err := os.WriteFile(badFile, []byte("let x = ; in x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err = AnalyzePaths([]string{tmp}, nil)
	if err != nil || rep.FilesScanned != 1 || rep.ParseErrors == 0 {
		t.Fatalf("AnalyzePaths(broken file) unexpected: rep=%+v err=%v", rep, err)
	}
}

func TestAdversarialSafeIdiomsZeroFalsePositives(t *testing.T) {
	safeIdioms := []struct {
		name string
		src  string
	}{
		{
			name: "lib_pipe_linear_pipeline",
			src: `
{ lib, xs }:
lib.pipe xs [
  (builtins.filter (x: x != null))
  (map (x: x + 1))
  (builtins.concatStringsSep ",")
]
`,
		},
		{
			name: "foldl_prime_with_builtins_seq_container",
			src: `
xs:
builtins.foldl' (acc: x:
  let
    nextSum = acc.sum + x;
    nextCount = acc.count + 1;
  in
  builtins.seq nextSum (builtins.seq nextCount {
    sum = nextSum;
    count = nextCount;
  })
) { sum = 0; count = 0; } xs
`,
		},
		{
			name: "foldl_prime_scalar_sum",
			src: `
xs: builtins.foldl' (acc: x: acc + x) 0 xs
`,
		},
		{
			name: "concatStringsSep_over_map",
			src: `
xs: builtins.concatStringsSep "\n" (map (x: "entry-${x}") xs)
`,
		},
		{
			name: "listToAttrs_over_map",
			src: `
xs: builtins.listToAttrs (map (x: { name = x; value = true; }) xs)
`,
		},
		{
			name: "binary_search_mutually_exclusive_branches",
			src: `
{ xs, target }:
let
  bsearch = lo: hi:
    if lo >= hi then -1
    else
      let
        mid = (lo + hi) / 2;
        val = builtins.elemAt xs mid;
      in
      if val == target then mid
      else if val < target then bsearch (mid + 1) hi
      else bsearch lo mid;
in
bsearch 0 (builtins.length xs)
`,
		},
		{
			name: "divide_and_conquer_mergesort",
			src: `
{ lib, merge }:
let
  msort = xs:
    let n = builtins.length xs; in
    if n <= 1 then xs
    else
      let
        half = n / 2;
        left = msort (lib.take half xs);
        right = msort (lib.drop half xs);
      in
      merge left right;
in
msort
`,
		},
		{
			name: "preindexed_attrset_lookup_inside_filter",
			src: `
{ xs, allowed }:
let
  idx = builtins.listToAttrs (map (k: { name = k; value = true; }) allowed);
in
builtins.filter (x: idx ? ${x}) xs
`,
		},
	}

	for _, tc := range safeIdioms {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := AnalyzeExpr(tc.src)
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if len(rep.Findings) != 0 {
				t.Fatalf("false positive(s) on safe idiom %s: %+v", tc.name, rep.Findings)
			}
		})
	}
}
