package egraph

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func evalWithBinary(t *testing.T, bin string, expr string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch bin {
	case "nix":
		strictExpr := fmt.Sprintf("let __v = (%s); in builtins.deepSeq __v __v", expr)
		cmd = exec.CommandContext(ctx, bin, "eval", "--impure", "--expr", strictExpr)
	case "iets":
		cmd = exec.CommandContext(ctx, bin, "eval", "--strict", "--expr", expr)
	default:
		t.Fatalf("unsupported evaluator binary %q", bin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return strings.TrimSpace(stderr.String()), ee.ExitCode()
		}
		t.Fatalf("%s failed to execute: %v", bin, err)
	}
	return strings.TrimSpace(stdout.String()), 0
}

func assertLiveEquiv(t *testing.T, prelude, origExpr, optExpr string) {
	t.Helper()
	fullOrig := origExpr
	fullOpt := optExpr
	if strings.TrimSpace(prelude) != "" {
		fullOrig = prelude + "\n(" + origExpr + ")"
		fullOpt = prelude + "\n(" + optExpr + ")"
	}

	testedAny := false
	for _, bin := range []string{"nix", "iets"} {
		if _, err := exec.LookPath(bin); err != nil {
			continue
		}
		testedAny = true
		origOut, origCode := evalWithBinary(t, bin, fullOrig)
		optOut, optCode := evalWithBinary(t, bin, fullOpt)
		if (origCode == 0) != (optCode == 0) {
			t.Errorf("[%s] MISCOMPILE exit parity mismatch:\n  orig (%d): %s\n  opt  (%d): %s\n  orig out: %s\n  opt  out: %s",
				bin, origCode, origExpr, optCode, optExpr, origOut, optOut)
			continue
		}
		if origCode == 0 && origOut != optOut {
			t.Errorf("[%s] MISCOMPILE value mismatch:\n  orig: %s -> %s\n  opt:  %s -> %s",
				bin, origExpr, origOut, optExpr, optOut)
		}
	}
	if !testedAny {
		t.Skip("neither nix nor iets found in PATH")
	}
}

func TestAdversarialAlphaRenamingAndCaptureTraps(t *testing.T) {
	cfg := DefaultSaturateConfig()
	cases := []struct {
		name    string
		prelude string
		expr    string
	}{
		{
			name:    "beta reduce capture avoidance with shadowed param",
			prelude: `let y = 100; y1 = 200; y2 = 300; in`,
			expr:    `((x: y: x + y + y1 + y2) y) 7`,
		},
		{
			name:    "nested shadowed lambda params x: x: x",
			prelude: `let a = 42; in`,
			expr:    `(x: (x: x + 1)) a 9`,
		},
		{
			name:    "let linear inline colliding with fresh vars x1 y1",
			prelude: `let x = 10; x1 = 20; y1 = 30; in`,
			expr:    `let a = x + x1; in let x = 99; in a + x + y1`,
		},
		{
			name:    "map-map fusion with x x1 x2 in scope",
			prelude: `let x = 100; x1 = 200; x2 = 300; xs = [ 1 2 3 ]; in`,
			expr:    `builtins.map (a: a + x + x1 + x2) (builtins.map (b: b * 2) xs)`,
		},
		{
			name:    "filter-filter fusion with x x1 in scope",
			prelude: `let x = 5; x1 = 2; xs = [ 1 2 3 4 5 6 ]; in`,
			expr:    `builtins.filter (a: a < x) (builtins.filter (b: b > x1) xs)`,
		},
		{
			name:    "mapAttrs-mapAttrs fusion with k k1 v v1 in scope",
			prelude: `let k = "outerK"; k1 = "outerK1"; v = 10; v1 = 20; s = { a = 1; b = 2; }; in`,
			expr:    `builtins.mapAttrs (a: b: b + v + v1) (builtins.mapAttrs (c: d: d + builtins.stringLength k + builtins.stringLength k1) s)`,
		},
		{
			name:    "let-float out of lambda when inner binding name collides with lambda param",
			prelude: `let xs = [ 1 2 3 4 ]; in`,
			expr:    `(x: let x = builtins.length (builtins.map (z: z) xs); in x + 1) 999`,
		},
		{
			name:    "nested let with outer y used before inner y shadows it",
			prelude: `let f =`,
			expr:    `y: let a = y + 1; in let y = builtins.length (builtins.map (z: z) [ 1 2 3 ]); in a + a + y + y`,
		},
		{
			name:    "nested duplicate let binding names both multi-use",
			prelude: `let f =`,
			expr:    `y: let x = y + 1; in let a = x + x; in let x = builtins.length (builtins.map (z: z) [ 1 2 3 ]); in a + a + x + x`,
		},
		{
			name:    "listToAttrs map attrNames with underscore as key param",
			prelude: `let s = { a = "hello"; b = "world"; }; in`,
			expr:    `builtins.listToAttrs (builtins.map (_: { name = _; value = _ + "!"; }) (builtins.attrNames s))`,
		},
		{
			name:    "listToAttrs map attrNames with outer underscore free variable",
			prelude: `let _ = "OUTER:"; s = { a = "innerA"; b = "innerB"; }; in`,
			expr:    `builtins.listToAttrs (builtins.map (k: { name = k; value = _ + k; }) (builtins.attrNames s))`,
		},
		{
			name:    "formal attrset lambda returning attrset inside map",
			prelude: `let xs = [ { a = 1; b = 2; } { a = 3; b = 4; } ]; in`,
			expr:    `builtins.map ({ a, b }: { sum = a + b; }) (builtins.map (x: x) xs)`,
		},
		{
			name:    "mapAttrsToList with bare inherit of key must not drop key",
			prelude: `let lib = { mapAttrsToList = f: attrs: builtins.map (name: f name attrs.${name}) (builtins.attrNames attrs); }; s = { alice = { id = 1; }; bob = { id = 2; }; }; in`,
			expr:    `lib.mapAttrsToList (handle: m: m // { inherit handle; }) s`,
		},
		{
			name:    "attrValues mapAttrs with bare inherit of key must not drop key",
			prelude: `let s = { alice = { id = 1; }; bob = { id = 2; }; }; in`,
			expr:    `builtins.attrValues (builtins.mapAttrs (handle: m: m // { inherit handle; }) s)`,
		},
		{
			name:    "15-way concat chain must not drop trailing elements",
			prelude: `let a1 = [1]; a2 = [2]; a3 = [3]; a4 = [4]; a5 = [5]; a6 = [6]; a7 = [7]; a8 = [8]; a9 = [9]; a10 = [10]; a11 = [11]; a12 = [12]; a13 = [13]; a14 = [14]; a15 = [15]; in`,
			expr:    `a1 ++ a2 ++ a3 ++ a4 ++ a5 ++ a6 ++ a7 ++ a8 ++ a9 ++ a10 ++ a11 ++ a12 ++ a13 ++ a14 ++ a15`,
		},
		{
			name:    "70-way concat chain overflow guard must not drop elements",
			prelude: `let x = [1]; in`,
			expr:    strings.Repeat("x ++ ", 69) + "x",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, target := range []string{TargetNix, TargetIets, TargetBoth} {
				res, err := OptimizeExprForTarget(tc.expr, cfg, target, 3)
				if err != nil {
					t.Fatalf("target=%s OptimizeExpr error: %v", target, err)
				}
				// Verify extracted code parses cleanly.
				rp := nixparse.ParseBytes("<check>", []byte(res.Optimized))
				if len(rp.Errors) > 0 || rp.Root == nil {
					t.Fatalf("target=%s produced unparseable Nix: %q (errors=%v)", target, res.Optimized, rp.Errors)
				}
				// Special handling for lambda prelude cases
				if tc.prelude == `let f =` {
					assertLiveEquiv(t, "", fmt.Sprintf("(%s) 10", tc.expr), fmt.Sprintf("(%s) 10", res.Optimized))
				} else if tc.prelude == `let res =` {
					assertLiveEquiv(t, "", tc.expr, res.Optimized)
				} else {
					assertLiveEquiv(t, tc.prelude, tc.expr, res.Optimized)
				}
			}
		})
	}
}

func TestAdversarialDirectSubstFreshVarCollision(t *testing.T) {
	// Directly construct an EGraph where `y1` is free in the lambda body, and substitute `x := y`
	// into `y: x + y + y1`. Even without LowerExpr populating OuterScope, Subst MUST NOT capture `y1`!
	g := New()
	x := g.Add(ENode{Op: OpIdent, Label: "x"})
	y := g.Add(ENode{Op: OpIdent, Label: "y"})
	y1 := g.Add(ENode{Op: OpIdent, Label: "y1"})
	sum1 := g.Add(ENode{Op: OpBin, Label: "+", Children: []EClassID{x, y}})
	sum2 := g.Add(ENode{Op: OpBin, Label: "+", Children: []EClassID{sum1, y1}})
	lam := g.Add(ENode{Op: OpLam, Label: "y", Children: []EClassID{sum2}})

	res := g.Subst(lam, "x", y)
	if res == InvalidClass {
		t.Fatalf("Subst returned InvalidClass unexpectedly")
	}
	tree, _ := g.ExtractBest(res, DefaultCostModel())
	if tree == nil {
		t.Fatalf("ExtractBest returned nil")
	}
	rendered := tree.Render()
	// Evaluate `(let y = 10; y1 = 100; in (<rendered>) 1)` -> must be 10 + 1 + 100 = 111!
	// If `y1` was captured by the alpha-renamed param, `(<rendered>) 1` would be 10 + 1 + 1 = 12!
	assertLiveEquiv(t, `let y = 10; y1 = 100; in`, `((x: y: x + y + y1) y) 1`, fmt.Sprintf("(%s) 1", rendered))
}

func TestAdversarialCyclicUnions(t *testing.T) {
	g := New()
	a := g.Add(ENode{Op: OpIdent, Label: "a"})
	f := g.Add(ENode{Op: OpIdent, Label: "f"})
	gFn := g.Add(ENode{Op: OpIdent, Label: "g"})
	fa := g.Add(ENode{Op: OpApp, Children: []EClassID{f, a}})
	// Self-referential cycle: a == f a
	g.Union(a, fa)

	// Mutual 2-cycle: b == g c, c == f b
	b := g.Add(ENode{Op: OpIdent, Label: "b"})
	c := g.Add(ENode{Op: OpIdent, Label: "c"})
	gb := g.Add(ENode{Op: OpApp, Children: []EClassID{gFn, b}})
	fc := g.Add(ENode{Op: OpApp, Children: []EClassID{f, c}})
	g.Union(b, fc)
	g.Union(c, gb)

	// Cycle over ++ chain: l == l ++ l
	l := g.Add(ENode{Op: OpIdent, Label: "xs"})
	ll := g.Add(ENode{Op: OpBin, Label: "++", Children: []EClassID{l, l}})
	g.Union(l, ll)

	g.Rebuild()

	// All operations must terminate quickly without panic or stack overflow.
	stats := g.Saturate(SaturateConfig{MaxIterations: 6, MaxNodes: 500})
	if stats.Nodes == 0 {
		t.Fatalf("expected non-zero nodes after saturation")
	}

	cm := DefaultCostModel()
	for _, root := range []EClassID{a, b, c, l} {
		_ = g.ClassFreeVars(root)
		_ = g.CountVarOccurrences(root, "a")
		_ = g.isStrictIn(root, "a")
		_ = g.DeduplicateCSE(root, cm)
		tree, cost := g.ExtractBest(root, cm)
		if tree == nil {
			t.Fatalf("ExtractBest returned nil for cyclic class %d", root)
		}
		if cost <= 0 {
			t.Fatalf("expected positive cost, got %f", cost)
		}
		code := tree.Render()
		if rp := nixparse.ParseBytes("<cyclic>", []byte(code)); len(rp.Errors) > 0 {
			t.Fatalf("cyclic extraction produced invalid Nix %q: %v", code, rp.Errors)
		}
		_ = g.ExtractTopK(root, cm, 5)
	}
}

func TestAdversarialHugeNestedMaxNodes(t *testing.T) {
	// Build a deeply nested expression that exercises MaxNodes limits cleanly.
	expr := "xs"
	for i := 0; i < 40; i++ {
		expr = fmt.Sprintf("builtins.map (x%d: x%d + %d) (%s)", i, i, i, expr)
	}

	for _, maxNodes := range []int{50, 200, 1000} {
		t.Run(fmt.Sprintf("maxNodes=%d", maxNodes), func(t *testing.T) {
			res, err := OptimizeExpr(expr, SaturateConfig{MaxIterations: 12, MaxNodes: maxNodes})
			if err != nil {
				t.Fatalf("OptimizeExpr failed: %v", err)
			}
			rp := nixparse.ParseBytes("<huge>", []byte(res.Optimized))
			if len(rp.Errors) > 0 || rp.Root == nil {
				t.Fatalf("produced invalid Nix: %v", rp.Errors)
			}
		})
	}

	// Huge 50-way ++ chain
	parts := make([]string, 50)
	for i := range parts {
		parts[i] = fmt.Sprintf("a%d", i)
	}
	chainExpr := strings.Join(parts, " ++ ")
	res, err := OptimizeExpr(chainExpr, SaturateConfig{MaxIterations: 10, MaxNodes: 300})
	if err != nil {
		t.Fatalf("50-way concat chain failed: %v", err)
	}
	if rp := nixparse.ParseBytes("<chain>", []byte(res.Optimized)); len(rp.Errors) > 0 {
		t.Fatalf("50-way concat chain produced invalid Nix: %v", rp.Errors)
	}
}

func TestAdversarialUnicodeAndEscapes(t *testing.T) {
	cfg := DefaultSaturateConfig()
	cases := []struct {
		name    string
		prelude string
		expr    string
	}{
		{
			name: "unicode emoji and CJK string concat folding",
			expr: `"hello 🚀 日本語 " + "world 🎉\nline2"`,
		},
		{
			name: "escaped quotes backslashes tabs and dollar-brace",
			expr: `"quote:\" slash:\\ tab:\t " + "interp:\${not_eval}\n"`,
		},
		{
			name: "concatStringsSep with unicode and escapes",
			expr: `builtins.concatStringsSep "\n--\${sep}\"" [ "α" "β 🚀" "γ\\δ" ]`,
		},
		{
			name: "attrset with keyword and special-char keys",
			expr: `{ "if" = 1; "a-b" = 2; "foo\"bar" = 3; "\${x}" = 4; "🚀" = 5; }."foo\"bar"`,
		},
		{
			name: "attrNames on attrset with escaped and unicode keys",
			expr: `builtins.attrNames { "if" = 1; "a b" = 2; "🚀" = 3; "\${k}" = 4; "a\"b" = 5; "x\ny" = 6; }`,
		},
		{
			name: "select and hasAttr on escaped keys",
			expr: `if { "a\"b" = 10; "\${k}" = 20; } ? "\${k}" then { "a\"b" = 10; "\${k}" = 20; }."\${k}" else 0`,
		},
		{
			name:    "interpolated string preserved as opaque",
			prelude: `let x = "world 🚀"; in`,
			expr:    `builtins.head [ "hi ${x}" "bye" ]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := OptimizeExpr(tc.expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr error: %v", err)
			}
			rp := nixparse.ParseBytes("<unicode>", []byte(res.Optimized))
			if len(rp.Errors) > 0 || rp.Root == nil {
				t.Fatalf("produced invalid Nix: %q (errors=%v)", res.Optimized, rp.Errors)
			}
			assertLiveEquiv(t, tc.prelude, tc.expr, res.Optimized)
		})
	}
}

func TestAdversarialOrDefaultsAndRecAttrsets(t *testing.T) {
	cfg := DefaultSaturateConfig()
	cases := []struct {
		name    string
		prelude string
		expr    string
	}{
		{
			name:    "select or default on missing attr",
			prelude: `let a = { x = 1; }; in`,
			expr:    `builtins.map (s: s.missing or (1 + 2)) (builtins.map (z: z) [ a ])`,
		},
		{
			name:    "multi-segment select or default",
			prelude: `let a = { b = { }; }; in`,
			expr:    `builtins.head [ (a.b.c or 42) 99 ]`,
		},
		{
			name:    "dynamic select or default with app default",
			prelude: `let a = { }; k = "z"; f = x: x + 10; in`,
			expr:    `builtins.head (builtins.map (m: m.${k} or (f 5)) [ a ])`,
		},
		{
			name:    "nested or default precedence",
			prelude: `let a = { }; b = { c = { d = 7; }; }; in`,
			expr:    `(a.x or b.c).d + (1 + 2)`,
		},
		{
			name: "rec attrset self-reference preserved",
			expr: `(rec { a = 10; b = a + 5; c = b * 2; }).c + (1 + 2)`,
		},
		{
			name:    "rec attrset inside map fusion",
			prelude: `let xs = [ 1 2 3 ]; in`,
			expr:    `builtins.map (n: (rec { a = n; b = a * 2; }).b) (builtins.map (x: x + 1) xs)`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := OptimizeExpr(tc.expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr error: %v", err)
			}
			rp := nixparse.ParseBytes("<or-rec>", []byte(res.Optimized))
			if len(rp.Errors) > 0 || rp.Root == nil {
				t.Fatalf("produced invalid Nix: %q (errors=%v)", res.Optimized, rp.Errors)
			}
			assertLiveEquiv(t, tc.prelude, tc.expr, res.Optimized)
		})
	}
}

func TestAdversarialNonStrictLambdaHeadMapMustNotMiscompile(t *testing.T) {
	cfg := DefaultSaturateConfig()

	// All of these MUST throw in Nix when evaluated on [], so optimizing them
	// MUST NOT rewrite `head (map f [])` into `f (head [])` when f is non-strict!
	nonStrictCases := []struct {
		name    string
		prelude string
		expr    string
	}{
		{
			name: "head (map (_: 1) [])",
			expr: `builtins.head (builtins.map (_: 1) [ ])`,
		},
		{
			name: "head (map (x: 42) [])",
			expr: `builtins.head (builtins.map (x: 42) [ ])`,
		},
		{
			name: "head (map (x: [ x ]) [])",
			expr: `builtins.head (builtins.map (x: [ x ]) [ ])`,
		},
		{
			name: "head (map (x: { a = x; }) [])",
			expr: `builtins.head (builtins.map (x: { a = x; }) [ ])`,
		},
		{
			name: "head (map (x: if true then 1 else x + 1) [])",
			expr: `builtins.head (builtins.map (x: if true then 1 else x + 1) [ ])`,
		},
		{
			name: "head (map (x: (y: 1) (x + 1)) [])",
			expr: `builtins.head (builtins.map (x: (y: 1) (x + 1)) [ ])`,
		},
		{
			name: "elemAt (map (_: 1) []) 0",
			expr: `builtins.elemAt (builtins.map (_: 1) [ ]) 0`,
		},
		{
			name:    "head (map (_: 1) xs) with runtime empty list",
			prelude: `let xs = [ ]; in`,
			expr:    `builtins.head (builtins.map (_: 1) xs)`,
		},
		{
			name:    "head (map (x: x + 1) xs) strict lambda still throws on empty list",
			prelude: `let xs = [ ]; in`,
			expr:    `builtins.head (builtins.map (x: x + 1) xs)`,
		},
	}

	for _, tc := range nonStrictCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, target := range []string{TargetNix, TargetIets} {
				res, err := OptimizeExprForTarget(tc.expr, cfg, target, 3)
				if err != nil {
					t.Fatalf("target=%s OptimizeExpr error: %v", target, err)
				}
				// Ensure live Nix + iets both still throw (identical non-zero exit)!
				assertLiveEquiv(t, tc.prelude, tc.expr, res.Optimized)
			}
		})
	}
}
