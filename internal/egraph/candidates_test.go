package egraph

import (
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func parseExprForTest(t *testing.T, src string) nixparse.Expr {
	t.Helper()
	f := nixparse.ParseBytes("<test>", []byte(src))
	if len(f.Errors) > 0 || f.Root == nil {
		t.Fatalf("failed to parse %q: %v", src, f.Errors)
	}
	return f.Root
}

func TestIsOptimizeCandidateLintMultiStep(t *testing.T) {
	opts := DefaultLintCandidateOptions()
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"pipe", `lib.pipe xs [ (map f) (filter p) ]`, true},
		{"map-of-filter", `builtins.map (x: x.k) (builtins.filter (x: x ? k) xs)`, true},
		{"map-of-map", `map (x: x + 1) (map (y: y * 2) xs)`, true},
		{"map-single-non-trigger", `builtins.map (x: x + 1) xs`, false},
		{"concatMap-optional", `builtins.concatMap (x: lib.optional (x ? k) x.k) xs`, true},
		{"concatMap-if", `builtins.concatMap (x: if x ? k then [ x.k ] else []) xs`, true},
		{"concatMap-plain", `builtins.concatMap (x: [ x x ]) xs`, false},
		{"mapAttrs-of-mapAttrs", `builtins.mapAttrs (k: v: f v) (builtins.mapAttrs (k: v: g v) s)`, true},
		{"mapAttrs-single", `builtins.mapAttrs (k: v: f v) s`, false},
		{"attrNames-of-mapAttrs", `builtins.attrNames (builtins.mapAttrs (k: v: f v) s)`, true},
		{"hasAttr-of-mapAttrs", `builtins.hasAttr "foo" (builtins.mapAttrs (k: v: f v) s)`, true},
		{"elem-2-stage", `builtins.elem x (lib.reverseList (builtins.filter p xs))`, true},
		{"elem-1-stage", `builtins.elem x (builtins.filter p xs)`, false},
		{"length-filter-transform-gt-0", `builtins.length (builtins.filter p (lib.reverseList xs)) > 0`, true},
		{"pipe-cmp", `lib.pipe xs [ (filter p) builtins.length ] > 0`, true},
		{"length-filter-plain", `builtins.length (builtins.filter p xs) > 0`, false},
		{"paren-wrapped-pipe", `(lib.pipe xs [ (map f) ])`, true},
		{"concat-chain-not-lint", `a ++ b ++ c`, false},
		{"let-block-not-lint", `let y = 1; in builtins.map (x: x + y) xs`, false},
		{"plain-int", `42`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr := parseExprForTest(t, tc.src)
			got := IsOptimizeCandidate(expr, opts)
			if got != tc.want {
				t.Errorf("IsOptimizeCandidate(%q, lint) = %v, want %v", tc.src, got, tc.want)
			}
		})
	}

	if IsOptimizeCandidate(nil, opts) {
		t.Error("IsOptimizeCandidate(nil, lint) = true, want false")
	}
}

func TestIsOptimizeCandidateSuperopt(t *testing.T) {
	opts := DefaultSuperoptCandidateOptions()
	cases := []struct {
		name string
		src  string
		want bool
	}{
		{"single-map", `builtins.map (x: x + 1) xs`, true},
		{"builtins-filter", `builtins.filter (x: x > 0) xs`, true},
		{"lib-filter", `lib.filter (x: x > 0) xs`, true},
		{"bare-filter-not-global", `filter (x: x > 0) xs`, false},
		{"foldl", `builtins.foldl' (a: b: a + b) 0 xs`, true},
		{"concat-3way", `a ++ b ++ c`, true},
		{"concat-2way", `a ++ b`, false},
		{"cmp-with-length", `builtins.length xs == 0`, true},
		{"small-let", `let a = 1; b = 2; in builtins.map (x: x + a + b) xs`, true},
		{"too-large-let", `let a = 1; b = 2; c = 3; d = 4; e = 5; f = 6; g = 7; in builtins.map (x: x) xs`, false},
		{"let-non-candidate-body", `let a = 1; in a + 2`, false},
		{"plain-attrset", `{ a = 1; b = 2; }`, false},
		{"unknown-fn", `myCustomFn a b`, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expr := parseExprForTest(t, tc.src)
			got := IsOptimizeCandidate(expr, opts)
			if got != tc.want {
				t.Errorf("IsOptimizeCandidate(%q, superopt) = %v, want %v", tc.src, got, tc.want)
			}
		})
	}

	// Verify flag toggles disable optional superopt shapes.
	noChains := opts
	noChains.IncludeConcatChains = false
	if IsOptimizeCandidate(parseExprForTest(t, `a ++ b ++ c`), noChains) {
		t.Error("expected IncludeConcatChains=false to reject 3-way concat")
	}
	noLet := opts
	noLet.IncludeLetBlocks = false
	if IsOptimizeCandidate(parseExprForTest(t, `let a = 1; in builtins.map f xs`), noLet) {
		t.Error("expected IncludeLetBlocks=false to reject let block")
	}
	smallLet := opts
	smallLet.MaxLetBindings = 1
	if IsOptimizeCandidate(parseExprForTest(t, `let a = 1; b = 2; in builtins.map f xs`), smallLet) {
		t.Error("expected MaxLetBindings=1 to reject 2-binding let block")
	}
}

func TestMeetsCostDrop(t *testing.T) {
	lintOpts := DefaultLintCandidateOptions()
	superOpts := DefaultSuperoptCandidateOptions()

	if lintOpts.EffectiveMinCostDrop() != 120.0 {
		t.Fatalf("lint EffectiveMinCostDrop = %v, want 120", lintOpts.EffectiveMinCostDrop())
	}
	if superOpts.EffectiveMinCostDrop() != 50.0 {
		t.Fatalf("superopt EffectiveMinCostDrop = %v, want 50", superOpts.EffectiveMinCostDrop())
	}
	if (CandidateOptions{Mode: CandidateModeLintMultiStep}).EffectiveMinCostDrop() != 120.0 {
		t.Fatalf("zero-value lint EffectiveMinCostDrop != 120")
	}
	if (CandidateOptions{Mode: CandidateModeSuperopt}).EffectiveMinCostDrop() != 50.0 {
		t.Fatalf("zero-value superopt EffectiveMinCostDrop != 50")
	}

	res80 := &OptimizeResult{Improved: true, OriginalCost: 200, BestCost: 120}
	if MeetsCostDrop(res80, lintOpts) {
		t.Error("cost drop 80 should not pass lint 120 threshold")
	}
	if !MeetsCostDrop(res80, superOpts) {
		t.Error("cost drop 80 should pass superopt 50 threshold")
	}
	res150 := &OptimizeResult{Improved: true, OriginalCost: 300, BestCost: 150}
	if !MeetsCostDrop(res150, lintOpts) {
		t.Error("cost drop 150 should pass lint 120 threshold")
	}
	if MeetsCostDrop(&OptimizeResult{Improved: false, OriginalCost: 300, BestCost: 100}, superOpts) {
		t.Error("unimproved result must not pass MeetsCostDrop")
	}
	if MeetsCostDrop(nil, superOpts) {
		t.Error("nil result must not pass MeetsCostDrop")
	}
}
