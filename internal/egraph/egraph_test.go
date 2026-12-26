package egraph

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func TestEGraphMultiStepDeforestationAndFusion(t *testing.T) {
	cases := []struct {
		name         string
		expr         string
		wantSubstr   string
		forbidSubstr string
		wantImproved bool
	}{
		{
			name:         "multi-step length filter reverse map == 0 -> !(any ...)",
			expr:         `builtins.length (builtins.filter (x: x > 10) (lib.reverseList (builtins.map (y: y * 2) xs))) == 0`,
			wantSubstr:   `!(builtins.any`,
			forbidSubstr: `reverseList`,
			wantImproved: true,
		},
		{
			name:         "cross-let deforestation + catamorphism fusion",
			expr:         `let ys = builtins.map (x: [ x (x + 1) ]) xs; zs = builtins.concatLists ys; in builtins.elem target zs`,
			wantSubstr:   `builtins.any`,
			forbidSubstr: `concatLists`,
			wantImproved: true,
		},
		{
			name:         "map-filter-catAttrs discovery on statically-proven attrset list",
			expr:         `builtins.map (x: x.foo) (builtins.filter (x: x ? foo) [ { foo = 1; } { bar = 2; } ])`,
			wantSubstr:   `builtins.catAttrs "foo" [ { foo = 1; } { bar = 2; } ]`,
			forbidSubstr: `filter`,
			wantImproved: true,
		},
		{
			name:         "map-filter on unknown list fuses safely to concatMap (not unsafe catAttrs)",
			expr:         `builtins.map (x: x.foo) (builtins.filter (x: x ? foo) xs)`,
			wantSubstr:   `builtins.concatMap`,
			forbidSubstr: `catAttrs`,
			wantImproved: true,
		},
		{
			name:         "concatMap + lib.optional -> catAttrs on statically-proven attrset list",
			expr:         `builtins.concatMap (x: lib.optional (x ? bar) x.bar) [ { bar = 1; } { foo = 2; } ]`,
			wantSubstr:   `builtins.catAttrs "bar" [ { bar = 1; } { foo = 2; } ]`,
			forbidSubstr: `optional`,
			wantImproved: true,
		},
		{
			name:         "concatMap + lib.optional on unknown list unfolds safely (not unsafe catAttrs)",
			expr:         `builtins.concatMap (x: lib.optional (x ? bar) x.bar) xs`,
			wantSubstr:   `builtins.concatMap`,
			forbidSubstr: `catAttrs`,
			wantImproved: true,
		},
		{
			name:         "lib.pipe full pipeline deforestation",
			expr:         `lib.pipe xs [ (builtins.map (x: x + 1)) lib.reverseList (builtins.filter (y: y > 5)) builtins.length ] > 0`,
			wantSubstr:   `builtins.any`,
			forbidSubstr: `pipe`,
			wantImproved: true,
		},
		{
			name:         "map of map with inline lambdas fuses + beta-reduces",
			expr:         `builtins.map (x: x + 1) (builtins.map (y: y * 2) xs)`,
			wantSubstr:   `builtins.map`,
			wantImproved: true,
		},
		{
			name:         "map of map with opaque vars does NOT regress",
			expr:         `builtins.map f (builtins.map g xs)`,
			wantImproved: false,
		},
		{
			name:         "quadratic foldl' append singleton -> map",
			expr:         `builtins.foldl' (acc: x: acc ++ [ (x * 3) ]) [ ] xs`,
			wantSubstr:   `builtins.map`,
			forbidSubstr: `foldl'`,
			wantImproved: true,
		},
		{
			name:         "quadratic foldl' ++ list -> concatMap",
			expr:         `builtins.foldl' (acc: x: acc ++ [ x (x + 1) ]) [ ] xs`,
			wantSubstr:   `builtins.concatMap`,
			forbidSubstr: `foldl'`,
			wantImproved: true,
		},
		{
			name:         "filterAttrs hasAttr pure attrset -> intersectAttrs",
			expr:         `lib.filterAttrs (k: _: builtins.hasAttr k { b = true; d = true; }) attrs`,
			wantSubstr:   `builtins.intersectAttrs { b = true; d = true; } attrs`,
			forbidSubstr: `filterAttrs`,
			wantImproved: true,
		},
		{
			name:         "filterAttrs hasAttr non-empty target -> intersectAttrs",
			expr:         `lib.filterAttrs (k: _: builtins.hasAttr k mask) { a = 1; b = 2; }`,
			wantSubstr:   `builtins.intersectAttrs mask { a = 1; b = 2; }`,
			forbidSubstr: `filterAttrs`,
			wantImproved: true,
		},
		{
			name:         "filterAttrs not elem pure string list -> removeAttrs",
			expr:         `lib.filterAttrs (k: _: !(builtins.elem k [ "a" "c" ])) attrs`,
			wantSubstr:   `builtins.removeAttrs attrs [ "a" "c" ]`,
			forbidSubstr: `filterAttrs`,
			wantImproved: true,
		},
		{
			name:         "4-way concat chain flattens to concatLists",
			expr:         `((a ++ b) ++ c) ++ d`,
			wantSubstr:   `builtins.concatLists [ a b c d ]`,
			wantImproved: true,
		},
		{
			name:         "map (k: s.${k}) (attrNames s) -> attrValues s",
			expr:         `builtins.map (k: s.${k}) (builtins.attrNames s)`,
			wantSubstr:   `builtins.attrValues s`,
			forbidSubstr: `attrNames`,
			wantImproved: true,
		},
		{
			name:         "elem over unique + reverseList + filter -> short-circuiting any",
			expr:         `builtins.elem 42 (lib.unique (lib.reverseList (builtins.filter (x: x > 0) xs)))`,
			wantSubstr:   `builtins.any`,
			forbidSubstr: `unique`,
			wantImproved: true,
		},
	}

	cfg := DefaultSaturateConfig()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := OptimizeExpr(tc.expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr error: %v", err)
			}
			if res.Improved != tc.wantImproved {
				t.Fatalf("Improved=%v, want %v (origCost=%.1f, bestCost=%.1f, out=%s)",
					res.Improved, tc.wantImproved, res.OriginalCost, res.BestCost, res.Optimized)
			}
			if tc.wantSubstr != "" && !strings.Contains(res.Optimized, tc.wantSubstr) {
				t.Errorf("optimized %q does not contain %q", res.Optimized, tc.wantSubstr)
			}
			if tc.forbidSubstr != "" && strings.Contains(res.Optimized, tc.forbidSubstr) {
				t.Errorf("optimized %q should not contain %q", res.Optimized, tc.forbidSubstr)
			}
		})
	}
}

func TestEGraphLiveNixSemanticEquivalence(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}

	prelude := `
let
  lib = {
    reverseList = xs: let n = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (n - 1 - i)) n;
    unique = xs: builtins.foldl' (acc: x: if builtins.elem x acc then acc else acc ++ [ x ]) [ ] xs;
    optional = c: v: if c then [ v ] else [ ];
    optionals = c: xs: if c then xs else [ ];
    filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (n: if pred n set.${n} then [ { name = n; value = set.${n}; } ] else [ ]) (builtins.attrNames set));
    pipe = val: fns: builtins.foldl' (x: f: f x) val fns;
    mergeAttrsList = builtins.foldl' (a: b: a // b) { };
    mapAttrsToList = f: set: builtins.map (n: f n set.${n}) (builtins.attrNames set);
  };
  xs = [ 1 2 3 4 5 6 7 8 ];
  objs = [ { foo = 1; bar = 10; } { bar = 20; } { foo = 3; } ];
  attrs = { a = 1; b = 2; c = 3; d = 4; };
  mask = { b = true; d = true; z = true; };
  dropKeys = [ "a" "c" ];
  target = 10;
  a = [ 1 2 ]; b = [ 3 ]; c = [ 4 5 ]; d = [ 6 ];
in
`
	exprs := []string{
		`builtins.length (builtins.filter (x: x > 10) (lib.reverseList (builtins.map (y: y * 2) xs))) == 0`,
		`builtins.length (builtins.filter (x: x > 5) (lib.reverseList (builtins.map (y: y * 2) xs))) > 0`,
		`let ys = builtins.map (x: [ x (x + 1) ]) xs; zs = builtins.concatLists ys; in builtins.elem target zs`,
		`builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs)`,
		`builtins.concatMap (x: lib.optional (x ? bar) x.bar) objs`,
		`lib.pipe xs [ (builtins.map (x: x + 1)) lib.reverseList (builtins.filter (y: y > 5)) builtins.length ] > 0`,
		`builtins.map (x: x + 1) (builtins.map (y: y * 2) xs)`,
		`builtins.foldl' (acc: x: acc ++ [ (x * 3) ]) [ ] xs`,
		`builtins.foldl' (acc: x: acc ++ [ x (x + 1) ]) [ ] xs`,
		`lib.filterAttrs (k: _: builtins.hasAttr k { b = true; d = true; z = true; }) attrs`,
		`lib.filterAttrs (k: _: builtins.hasAttr k mask) { a = 1; b = 2; }`,
		`lib.filterAttrs (k: _: !(builtins.elem k [ "a" "c" ])) attrs`,
		`((a ++ b) ++ c) ++ d`,
		`builtins.map (k: attrs.${k}) (builtins.attrNames attrs)`,
		`builtins.elem 4 (lib.unique (lib.reverseList (builtins.filter (x: x > 0) xs)))`,
		`builtins.elem "b" (builtins.attrNames attrs)`,
		`builtins.foldl' (acc: x: acc || (x == 6)) false xs`,
		`builtins.foldl' (acc: x: acc && (x > 0)) true xs`,
		`builtins.attrNames (builtins.mapAttrs (k: v: v * 10) attrs)`,
		`builtins.hasAttr "b" (builtins.mapAttrs (k: v: v * 10) attrs)`,
		`builtins.mapAttrs (k: v: v + 1) (builtins.mapAttrs (k: v: v * 2) attrs)`,
		`builtins.attrValues (builtins.mapAttrs (_: v: v + 1) attrs)`,
		`lib.mapAttrsToList (_: v: v * 3) attrs`,
		`lib.mapAttrsToList (k: _: k) attrs`,
	}

	cfg := DefaultSaturateConfig()
	for _, e := range exprs {
		res, err := OptimizeExpr(e, cfg)
		if err != nil {
			t.Fatalf("OptimizeExpr(%q) failed: %v", e, err)
		}
		if !res.Improved {
			t.Fatalf("expected improvement for %q (orig=%.1f, best=%.1f)", e, res.OriginalCost, res.BestCost)
		}
		// Evaluate both in live nix-instantiate and assert structural equality!
		checkExpr := prelude + "let orig = (" + e + "); opt = (" + res.Optimized + "); in orig == opt"
		out, err := exec.Command("nix-instantiate", "--eval", "--strict", "-E", checkExpr).Output()
		if err != nil {
			t.Fatalf("nix-instantiate failed for %q -> %q: %v", e, res.Optimized, err)
		}
		if strings.TrimSpace(string(out)) != "true" {
			t.Fatalf("SEMANTIC MISMATCH:\n  orig: %s\n  opt : %s\n  eq  : %s", e, res.Optimized, string(out))
		}
		t.Logf("VERIFIED [%.0f -> %.0f]: %s  ==>  %s", res.OriginalCost, res.BestCost, e, res.Optimized)
	}
}

func TestEGraphLatticeStrictnessAndSoundRewrites(t *testing.T) {
	cfg := DefaultSaturateConfig()

	t.Run("strictness lattice classification", func(t *testing.T) {
		strictLams := []string{
			`x: x.foo`,
			`x: x + 1`,
			`x: !x`,
			`x: -x`,
			`x: x == 0`,
			`x: if x then 1 else 2`,
			`x: builtins.length x`,
			`x: builtins.head x`,
			`x: x ? bar`,
			`x: x && y`,
		}
		for _, s := range strictLams {
			g := New()
			res, err := OptimizeExpr(s, cfg)
			if err != nil {
				t.Fatalf("parse/opt %q: %v", s, err)
			}
			_ = res
			// Lower directly to inspect ClassData.IsStrictLam
			id := lowerTestExpr(t, g, s)
			if !g.Class(id).Data.IsStrictLam {
				t.Errorf("expected IsStrictLam=true for %q", s)
			}
		}

		nonStrictLams := []string{
			`x: 42`,
			`_: "const"`,
			`x: [ x ]`,
			`x: { a = x; }`,
			`x: y: x + y`,
			`x: y && x`, // short-circuits if y is false
		}
		for _, s := range nonStrictLams {
			g := New()
			id := lowerTestExpr(t, g, s)
			if g.Class(id).Data.IsStrictLam {
				t.Errorf("expected IsStrictLam=false for non-strict lambda %q", s)
			}
		}
	})

	t.Run("non-empty list lattice propagation", func(t *testing.T) {
		nonEmpty := []string{
			`[ 1 2 3 ]`,
			`builtins.map (x: x + 1) [ 1 2 ]`,
			`lib.reverseList [ a ]`,
			`builtins.map f (lib.reverseList [ 1 ])`,
			`xs ++ [ 1 ]`,
			`builtins.genList (i: i) 5`,
		}
		for _, s := range nonEmpty {
			g := New()
			id := lowerTestExpr(t, g, s)
			if !g.Class(id).Data.IsNonEmptyList {
				t.Errorf("expected IsNonEmptyList=true for %q", s)
			}
		}

		maybeEmpty := []string{
			`[ ]`,
			`xs`,
			`builtins.filter (x: x > 0) [ 1 2 3 ]`,
			`builtins.genList (i: i) 0`,
		}
		for _, s := range maybeEmpty {
			g := New()
			id := lowerTestExpr(t, g, s)
			if g.Class(id).Data.IsNonEmptyList {
				t.Errorf("expected IsNonEmptyList=false for %q", s)
			}
		}
	})

	t.Run("head and elemAt over map sound rewrites and negative soundness guards", func(t *testing.T) {
		cases := []struct {
			name         string
			expr         string
			wantImproved bool
			wantSubstr   string
			forbidSubstr string
		}{
			{
				name:         "head (map strict-add xs) -> (head xs) + 1",
				expr:         `builtins.head (builtins.map (x: x + 1) xs)`,
				wantImproved: true,
				wantSubstr:   `builtins.head xs + 1`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "head (map strict-select xs) -> (head xs).foo",
				expr:         `builtins.head (builtins.map (x: x.foo) xs)`,
				wantImproved: true,
				wantSubstr:   `(builtins.head xs).foo`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "head (map strict-not xs) -> !(head xs)",
				expr:         `builtins.head (builtins.map (x: !x) xs)`,
				wantImproved: true,
				wantSubstr:   `!(builtins.head xs)`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "head (map multi-use strict xs) -> shared let binding",
				expr:         `builtins.head (builtins.map (x: x * x) xs)`,
				wantImproved: true,
				wantSubstr:   `let x = builtins.head xs; in x * x`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "head (map non-strict nonEmpty) -> sound because list is non-empty",
				expr:         `builtins.head (builtins.map (_: 42) (lib.reverseList [ a b ]))`,
				wantImproved: true,
				wantSubstr:   `42`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "head (map non-strict unknown xs) -> MUST NOT rewrite (unsound on [])",
				expr:         `builtins.head (builtins.map (_: 42) xs)`,
				wantImproved: false,
			},
			{
				name:         "head (map non-strict list-wrap unknown xs) -> MUST NOT rewrite",
				expr:         `builtins.head (builtins.map (x: [ x ]) xs)`,
				wantImproved: false,
			},
			{
				name:         "elemAt (map strict xs) i -> (elemAt xs i) * 3",
				expr:         `builtins.elemAt (builtins.map (x: x * 3) xs) i`,
				wantImproved: true,
				wantSubstr:   `builtins.elemAt xs i * 3`,
				forbidSubstr: `builtins.map`,
			},
			{
				name:         "elemAt (map non-strict unknown xs) i -> MUST NOT rewrite (unsound OOB)",
				expr:         `builtins.elemAt (builtins.map (_: 42) xs) i`,
				wantImproved: false,
			},
			{
				name:         "elemAt (map non-strict known-len) in-bounds -> folds cleanly",
				expr:         `builtins.elemAt (builtins.map (x: [ x ]) [ a b c ]) 1`,
				wantImproved: true,
				wantSubstr:   `[ b ]`,
				forbidSubstr: `builtins.map`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := OptimizeExpr(tc.expr, cfg)
				if err != nil {
					t.Fatalf("OptimizeExpr(%q): %v", tc.expr, err)
				}
				if res.Improved != tc.wantImproved {
					t.Fatalf("Improved=%v, want %v (orig=%.1f, best=%.1f, out=%q)",
						res.Improved, tc.wantImproved, res.OriginalCost, res.BestCost, res.Optimized)
				}
				if tc.wantSubstr != "" && !strings.Contains(res.Optimized, tc.wantSubstr) {
					t.Errorf("out=%q does not contain %q", res.Optimized, tc.wantSubstr)
				}
				if tc.forbidSubstr != "" && strings.Contains(res.Optimized, tc.forbidSubstr) {
					t.Errorf("out=%q should not contain %q", res.Optimized, tc.forbidSubstr)
				}
			})
		}
	})
}

func TestEGraphConstantFoldingAndCSE(t *testing.T) {
	cfg := DefaultSaturateConfig()

	cases := []struct {
		name         string
		expr         string
		wantExact    string
		wantSubstr   string
		forbidSubstr string
	}{
		{name: "int add", expr: `1 + 2`, wantExact: `3`},
		{name: "int expr", expr: `(2 + 3) * 4 - 6 / 2`, wantExact: `17`},
		{name: "int neg", expr: `1 - 5`, wantExact: `-4`},
		{name: "str concat", expr: `"a" + "b"`, wantExact: `"ab"`},
		{name: "str concat chain", expr: `"hello" + " " + "world"`, wantExact: `"hello world"`},
		{name: "bool ops", expr: `!(true && false) && (3 < 5)`, wantExact: `true`},
		{name: "length static list", expr: `builtins.length [ a b ]`, wantExact: `2`},
		{name: "length map static list", expr: `builtins.length (builtins.map f [ a b c ])`, wantExact: `3`},
		{name: "concatStringsSep const", expr: `builtins.concatStringsSep "," [ "a" "b" "c" ]`, wantExact: `"a,b,c"`},
		{name: "attr select const", expr: `{ a = 1; b = 2; }.b`, wantExact: `2`},
		{name: "attr hasAttr const", expr: `{ a = 1; } ? b`, wantExact: `false`},
		{
			name:         "CSE deduplicates repeated filter expression",
			expr:         `(builtins.filter (x: x > 0) xs) ++ (builtins.filter (x: x > 0) xs)`,
			wantSubstr:   `let cse`,
			forbidSubstr: `) ++ (builtins.filter`,
		},
		{
			name:       "let-cse-binding merges duplicate let definitions",
			expr:       `let a = builtins.filter (x: x > 0) xs; b = builtins.filter (x: x > 0) xs; in a ++ b`,
			wantSubstr: `a ++ a`,
		},
		{
			name:       "LICM floats loop-invariant collection call out of map lambda",
			expr:       `builtins.map (x: x + builtins.length (builtins.filter (y: y > 0) ys)) xs`,
			wantSubstr: `let inv`,
		},
		{
			name:       "let-float-lam hoists invariant let binding out of lambda",
			expr:       `builtins.map (x: let c = builtins.filter (y: y > 0) ys; in x + builtins.length c) xs`,
			wantSubstr: `let c = builtins.filter (y: y > 0) ys; in builtins.map`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := OptimizeExpr(tc.expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr(%q): %v", tc.expr, err)
			}
			if !res.Improved {
				t.Fatalf("expected Improved=true for %q (orig=%.1f, best=%.1f, out=%q)",
					tc.expr, res.OriginalCost, res.BestCost, res.Optimized)
			}
			if tc.wantExact != "" && res.Optimized != tc.wantExact {
				t.Errorf("got %q, want %q", res.Optimized, tc.wantExact)
			}
			if tc.wantSubstr != "" && !strings.Contains(res.Optimized, tc.wantSubstr) {
				t.Errorf("got %q, want substring %q", res.Optimized, tc.wantSubstr)
			}
			if tc.forbidSubstr != "" && strings.Contains(res.Optimized, tc.forbidSubstr) {
				t.Errorf("got %q, should not contain %q", res.Optimized, tc.forbidSubstr)
			}
		})
	}
}

func TestDualEvaluatorCostModels(t *testing.T) {
	nixCM := CostModelForTarget(TargetNix)
	ietsCM := CostModelForTarget(TargetIets)
	bothCM := CostModelForTarget(TargetBoth)

	if nixCM.Target != TargetNix || ietsCM.Target != TargetIets || bothCM.Target != TargetBoth {
		t.Fatalf("unexpected target names: %+v %+v %+v", nixCM.Target, ietsCM.Target, bothCM.Target)
	}
	if ietsCM.AllocScale < 1.79 || ietsCM.AllocScale > 1.81 {
		t.Errorf("expected iets AllocScale ~1.8, got %.2f", ietsCM.AllocScale)
	}
	if !(ietsCM.LambdaEnvCost < bothCM.LambdaEnvCost && bothCM.LambdaEnvCost < nixCM.LambdaEnvCost) {
		t.Errorf("expected LambdaEnvCost iets < both < nix, got %.1f / %.1f / %.1f",
			ietsCM.LambdaEnvCost, bothCM.LambdaEnvCost, nixCM.LambdaEnvCost)
	}
	if !(nixCM.AllocScale < bothCM.AllocScale && bothCM.AllocScale < ietsCM.AllocScale) {
		t.Errorf("expected AllocScale nix < both < iets, got %.2f / %.2f / %.2f",
			nixCM.AllocScale, bothCM.AllocScale, ietsCM.AllocScale)
	}

	// Opaque `map f (map g xs)`:
	// - On Nix (Boehm GC + heavy Env frames): must NOT fuse (avoid wrapper lambda Env regression).
	// - On iets (bump-arena with no GC, 1.8x alloc penalty, cheaper lambda Env): FUSES to eliminate intermediate list!
	// - On Both: conservative, does NOT regress Nix.
	cfg := DefaultSaturateConfig()
	expr := `builtins.map f (builtins.map g xs)`

	resNix, err := OptimizeExprForTarget(expr, cfg, TargetNix, 3)
	if err != nil {
		t.Fatal(err)
	}
	resIets, err := OptimizeExprForTarget(expr, cfg, TargetIets, 3)
	if err != nil {
		t.Fatal(err)
	}
	resBoth, err := OptimizeExprForTarget(expr, cfg, TargetBoth, 3)
	if err != nil {
		t.Fatal(err)
	}

	if resNix.Improved {
		t.Errorf("TargetNix should NOT fuse opaque map-of-map, got %q (%.1f -> %.1f)",
			resNix.Optimized, resNix.OriginalCost, resNix.BestCost)
	}
	if resBoth.Improved {
		t.Errorf("TargetBoth should NOT regress Nix on opaque map-of-map, got %q (%.1f -> %.1f)",
			resBoth.Optimized, resBoth.OriginalCost, resBoth.BestCost)
	}
	if !resIets.Improved || !strings.Contains(resIets.Optimized, "builtins.map (") {
		t.Errorf("TargetIets SHOULD fuse opaque map-of-map to avoid un-GC'd intermediate list, got Improved=%v out=%q (%.1f -> %.1f)",
			resIets.Improved, resIets.Optimized, resIets.OriginalCost, resIets.BestCost)
	}

	// Deforestation savings on intermediate-allocating pipelines must be higher on iets than Nix.
	pipeExpr := `builtins.map (x: x + 1) (builtins.map (y: y * 2) xs)`
	pNix, _ := OptimizeExprForTarget(pipeExpr, cfg, TargetNix, 3)
	pIets, _ := OptimizeExprForTarget(pipeExpr, cfg, TargetIets, 3)
	if (pIets.OriginalCost - pIets.BestCost) <= (pNix.OriginalCost - pNix.BestCost) {
		t.Errorf("expected larger deforestation cost drop on iets (%.1f) than nix (%.1f)",
			pIets.OriginalCost-pIets.BestCost, pNix.OriginalCost-pNix.BestCost)
	}
}

func TestEGraphNewRewritesLiveNixAndIetsEquivalence(t *testing.T) {
	_, nixErr := exec.LookPath("nix-instantiate")
	_, ietsErr := exec.LookPath("iets")
	if nixErr != nil && ietsErr != nil {
		t.Skip("neither nix-instantiate nor iets found on PATH")
	}

	prelude := `
let
  lib = {
    reverseList = xs: let n = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (n - 1 - i)) n;
  };
  xs = [ 1 2 3 4 5 6 ];
  ys = [ 10 20 30 ];
  objs = [ { foo = 11; } { foo = 22; } { foo = 33; } ];
  bools = [ true false true ];
  f = x: x + 1;
  g = x: x * 2;
  i = 2;
  a = 7;
  b = 8;
  c = 9;
in
`
	cases := []struct {
		expr   string
		target string
	}{
		{`builtins.head (builtins.map (x: x + 1) xs)`, TargetNix},
		{`builtins.head (builtins.map (x: x.foo) objs)`, TargetNix},
		{`builtins.head (builtins.map (x: !x) bools)`, TargetNix},
		{`builtins.head (builtins.map (x: x * x) xs)`, TargetNix},
		{`builtins.head (builtins.map (_: 42) (lib.reverseList [ a b ]))`, TargetNix},
		{`builtins.elemAt (builtins.map (x: x * 3) xs) i`, TargetNix},
		{`builtins.elemAt (builtins.map (x: [ x ]) [ a b c ]) 1`, TargetNix},
		{`(2 + 3) * 4 - 6 / 2`, TargetNix},
		{`"hello" + " " + "world"`, TargetNix},
		{`builtins.length [ a b ]`, TargetNix},
		{`builtins.concatStringsSep "," [ "a" "b" "c" ]`, TargetNix},
		{`(builtins.filter (x: x > 2) xs) ++ (builtins.filter (x: x > 2) xs)`, TargetNix},
		{`let p = builtins.filter (x: x > 2) xs; q = builtins.filter (x: x > 2) xs; in p ++ q`, TargetNix},
		{`builtins.map (x: x + builtins.length (builtins.filter (y: y > 15) ys)) xs`, TargetNix},
		{`builtins.map (x: let c = builtins.filter (y: y > 15) ys; in x + builtins.length c) xs`, TargetNix},
		{`builtins.map f (builtins.map g xs)`, TargetIets},
	}

	cfg := DefaultSaturateConfig()
	for _, tc := range cases {
		res, err := OptimizeExprForTarget(tc.expr, cfg, tc.target, 3)
		if err != nil {
			t.Fatalf("OptimizeExprForTarget(%q, %q): %v", tc.expr, tc.target, err)
		}
		if !res.Improved {
			t.Fatalf("expected Improved=true for %q (target=%s, orig=%.1f, best=%.1f)",
				tc.expr, tc.target, res.OriginalCost, res.BestCost)
		}
		checkExpr := prelude + "let orig = (" + tc.expr + "); opt = (" + res.Optimized + "); in orig == opt"

		if nixErr == nil {
			out, err := exec.Command("nix-instantiate", "--eval", "--strict", "-E", checkExpr).Output()
			if err != nil {
				t.Fatalf("nix-instantiate failed for %q -> %q: %v", tc.expr, res.Optimized, err)
			}
			if strings.TrimSpace(string(out)) != "true" {
				t.Fatalf("NIX SEMANTIC MISMATCH:\n  orig: %s\n  opt : %s\n  eq  : %s", tc.expr, res.Optimized, string(out))
			}
		}
		if ietsErr == nil {
			out, err := exec.Command("iets", "eval", "--strict", "-E", checkExpr).Output()
			if err != nil {
				t.Fatalf("iets eval failed for %q -> %q: %v", tc.expr, res.Optimized, err)
			}
			if strings.TrimSpace(string(out)) != "true" {
				t.Fatalf("IETS SEMANTIC MISMATCH:\n  orig: %s\n  opt : %s\n  eq  : %s", tc.expr, res.Optimized, string(out))
			}
		}
		t.Logf("VERIFIED [%s %.0f -> %.0f]: %s  ==>  %s", tc.target, res.OriginalCost, res.BestCost, tc.expr, res.Optimized)
	}
}

func lowerTestExpr(t *testing.T, g *EGraph, expr string) EClassID {
	t.Helper()
	src := []byte(expr)
	parsed := nixparse.ParseBytes("<test>", src)
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		t.Fatalf("failed to parse %q", expr)
	}
	id := g.LowerExpr(parsed.Root, src, nil)
	if id == InvalidClass {
		t.Fatalf("failed to lower %q", expr)
	}
	return id
}

func TestEGraphSoundnessHardening(t *testing.T) {
	cfg := DefaultSaturateConfig()

	t.Run("BUG-2: catAttrs must not fire on heterogeneous or unknown lists", func(t *testing.T) {
		hetero := `builtins.map (x: x.k) (builtins.filter (x: x ? k) [ { k = 1; } 42 ])`
		res, err := OptimizeExpr(hetero, cfg)
		if err != nil {
			t.Fatalf("OptimizeExpr error: %v", err)
		}
		if strings.Contains(res.Optimized, "catAttrs") {
			t.Fatalf("BUG-2 regression: heterogeneous list rewritten to catAttrs: %s", res.Optimized)
		}

		heteroCM := `builtins.concatMap (x: if x ? k then [ x.k ] else [ ]) [ { k = 1; } 42 ]`
		resCM, err := OptimizeExpr(heteroCM, cfg)
		if err != nil {
			t.Fatalf("OptimizeExpr error: %v", err)
		}
		if strings.Contains(resCM.Optimized, "catAttrs") {
			t.Fatalf("BUG-2 regression: heterogeneous concatMap rewritten to catAttrs: %s", resCM.Optimized)
		}
	})

	t.Run("BUG-3: bare filter is not a Nix global and with-scope taints lib", func(t *testing.T) {
		bareFilter := `builtins.length (filter (x: x > 0) [ 1 2 ]) > 0`
		res, err := OptimizeExpr(bareFilter, cfg)
		if err != nil {
			t.Fatalf("OptimizeExpr error: %v", err)
		}
		if res.Improved {
			t.Fatalf("BUG-3 regression: bare non-global `filter` should not be rewritten, got %q", res.Optimized)
		}

		src := `lib.reverseList (lib.reverseList [ 1 2 ])`
		parsed := nixparse.ParseBytes("<with>", []byte(src))
		if len(parsed.Errors) > 0 || parsed.Root == nil {
			t.Fatalf("parse failed")
		}
		resWith, err := OptimizeNixExpr(parsed.Root, []byte(src), map[string]bool{WithScopeShadowKey: true}, cfg, 1)
		if err != nil {
			t.Fatalf("OptimizeNixExpr error: %v", err)
		}
		if resWith.Improved {
			t.Fatalf("BUG-3 regression: lib.* rewritten under WithScopeShadowKey: %q", resWith.Optimized)
		}
	})

	t.Run("BUG-4: filterAttrs must not eagerly force impure rhs on empty/unknown attrsets", func(t *testing.T) {
		mustNotRewrite := []string{
			`lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) { }`,
			`lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) { }`,
			`lib.filterAttrs (k: _: builtins.hasAttr k (throw "boom")) emptyAttrs`,
			`lib.filterAttrs (k: _: !(builtins.hasAttr k (throw "boom"))) emptyAttrs`,
			`lib.filterAttrs (k: _: !(builtins.elem k (throw "boom"))) { }`,
			`lib.filterAttrs (k: _: !(builtins.elem k [ 1 2 ])) attrs`,
			`lib.filterAttrs (k: _: builtins.hasAttr k mask) attrs`,
		}
		for _, expr := range mustNotRewrite {
			res, err := OptimizeExpr(expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr(%q): %v", expr, err)
			}
			if res.Improved {
				t.Errorf("BUG-4 regression: %q should not rewrite, got %q", expr, res.Optimized)
			}
		}
	})

	t.Run("BUG-5: strictness, error-swallowing, and type-erasing identities guarded", func(t *testing.T) {
		mustNotRewrite := []string{
			`if (throw "boom") then 1 else 1`,
			`if 42 then 1 else 1`,
			`if 42 then true else false`,
			`builtins.elem 1 (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])`,
			`builtins.any (x: x == 1) (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ])`,
			`builtins.length (builtins.filter (x: if x == 2 then throw "boom" else true) [ 1 2 ]) > 0`,
			`builtins.map (x: x) 42`,
			`builtins.mapAttrs (_: v: v) 42`,
			`lib.reverseList (lib.reverseList 42)`,
			`42 ++ [ ]`,
			`[ ] ++ 42`,
			`42 // { }`,
			`{ } // 42`,
			`42 && true`,
			`true && 42`,
			`42 || false`,
			`false || 42`,
			`true -> 42`,
			`!!42`,
			`builtins.length (if (throw "boom") then [ 1 ] else [ 2 ])`,
		}
		for _, expr := range mustNotRewrite {
			res, err := OptimizeExpr(expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr(%q): %v", expr, err)
			}
			if res.Improved {
				t.Errorf("BUG-5 regression: %q must NOT rewrite, got %q (rules=%v)", expr, res.Optimized, res.Stats.RulesFired)
			}
		}

		// Positive checks: sound typed & pure cases MUST still optimize!
		mustRewrite := []struct {
			expr string
			want string
		}{
			{`if (1 < 2) then 42 else 42`, `42`},
			{`if (a == b) then true else false`, `a == b`},
			{`builtins.map (x: x) [ 1 2 3 ]`, `[ 1 2 3 ]`},
			{`[ 1 2 ] ++ [ ]`, `[ 1 2 ]`},
			{`{ a = 1; } // { }`, `{ a = 1; }`},
			{`(a == b) && true`, `a == b`},
			{`(a == b) || false`, `a == b`},
			{`!!(a == b)`, `a == b`},
		}
		for _, tc := range mustRewrite {
			res, err := OptimizeExpr(tc.expr, cfg)
			if err != nil {
				t.Fatalf("OptimizeExpr(%q): %v", tc.expr, err)
			}
			if !res.Improved || res.Optimized != tc.want {
				t.Errorf("expected %q -> %q, got Improved=%v out=%q", tc.expr, tc.want, res.Improved, res.Optimized)
			}
		}
	})
}
