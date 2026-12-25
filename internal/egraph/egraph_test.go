package egraph

import (
	"os/exec"
	"strings"
	"testing"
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
			name:         "map-filter-catAttrs discovery via exact hasAttr + select",
			expr:         `builtins.map (x: x.foo) (builtins.filter (x: x ? foo) xs)`,
			wantSubstr:   `builtins.catAttrs "foo" xs`,
			forbidSubstr: `filter`,
			wantImproved: true,
		},
		{
			name:         "concatMap + lib.optional -> catAttrs via 2-step e-graph saturation",
			expr:         `builtins.concatMap (x: lib.optional (x ? bar) x.bar) xs`,
			wantSubstr:   `builtins.catAttrs "bar" xs`,
			forbidSubstr: `optional`,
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
			name:         "filterAttrs hasAttr -> intersectAttrs",
			expr:         `lib.filterAttrs (k: _: builtins.hasAttr k mask) attrs`,
			wantSubstr:   `builtins.intersectAttrs mask attrs`,
			forbidSubstr: `filterAttrs`,
			wantImproved: true,
		},
		{
			name:         "filterAttrs not elem -> removeAttrs",
			expr:         `lib.filterAttrs (k: _: !(builtins.elem k dropKeys)) attrs`,
			wantSubstr:   `builtins.removeAttrs attrs dropKeys`,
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
		`lib.filterAttrs (k: _: builtins.hasAttr k mask) attrs`,
		`lib.filterAttrs (k: _: !(builtins.elem k dropKeys)) attrs`,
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
