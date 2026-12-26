package lint

import (
	"testing"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func assertZeroSameSpanOverlaps(t *testing.T, diags []Diagnostic) {
	t.Helper()
	type key struct {
		file  string
		start int
		end   int
	}
	seen := make(map[key]string, len(diags))
	for _, d := range diags {
		k := key{file: d.File, start: d.Span.Start, end: d.Span.End}
		if prev, ok := seen[k]; ok && prev != d.RuleID {
			t.Errorf("same-span overlap on %s [%d,%d): %s and %s", d.File, d.Span.Start, d.Span.End, prev, d.RuleID)
		}
		seen[k] = d.RuleID
	}
}

func TestSameSpanDeduplicationPrecedence(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantRule  string
		forbid    string
		alsoAllow string
	}{
		{
			name:     "PERF002 beats PERF026 on quadratic lib.fold //",
			src:      `lib.fold (x: acc: acc // x) {} sets`,
			wantRule: "PERF002",
			forbid:   "PERF026",
		},
		{
			name:     "PERF001 beats PERF026 on quadratic lib.fold ++",
			src:      `lib.foldl (acc: x: acc ++ [ x ]) [] xs`,
			wantRule: "PERF001",
			forbid:   "PERF026",
		},
		{
			name:     "PERF004 beats PERF026 on quadratic lib.foldl recursiveUpdate",
			src:      `lib.foldl lib.recursiveUpdate {} sets`,
			wantRule: "PERF004",
			forbid:   "PERF026",
		},
		{
			name:     "PERF237 beats PERF026 on interprocedural quadratic foldl",
			src:      `let merge = acc: x: acc ++ [ x ]; in lib.foldl merge [] xs`,
			wantRule: "PERF237",
			forbid:   "PERF026",
		},
		{
			name:     "PERF175 beats PERF105 on complementary optionalString chain",
			src:      `lib.optionalString c "a" + lib.optionalString (!c) "b"`,
			wantRule: "PERF175",
			forbid:   "PERF105",
		},
		{
			name:     "PERF161 beats PERF105 on same-cond optionalString chain",
			src:      `lib.optionalString c "a" + lib.optionalString c "b"`,
			wantRule: "PERF161",
			forbid:   "PERF105",
		},
		{
			name:     "PERF135 beats PERF005 on elem-of-map inside loop",
			src:      `map (p: builtins.elem p (builtins.map (x: x.name) pkgs)) names`,
			wantRule: "PERF135",
			forbid:   "PERF005",
		},
		{
			name:     "PERF102 beats PERF005 on elem over list concat inside loop",
			src:      `map (p: builtins.elem p (a ++ b)) names`,
			wantRule: "PERF102",
			forbid:   "PERF005",
		},
		{
			name:     "PERF065 beats PERF229 on repeated static importTOML",
			src:      `{ a = lib.importTOML ./foo.toml; b = lib.importTOML ./foo.toml; }`,
			wantRule: "PERF065",
			forbid:   "PERF229",
		},
		{
			name:     "PERF017 beats PERF236 on direct runCommand.outPath IFD",
			src:      `import (runCommandLocal "x" {} "echo 1 > $out").outPath`,
			wantRule: "PERF017",
			forbid:   "PERF236",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := nixparse.ParseBytes("test.nix", []byte(tc.src))
			if len(f.Errors) > 0 {
				t.Fatalf("parse errors: %v", f.Errors)
			}
			diags := AnalyzeFile(f, Options{})
			assertZeroSameSpanOverlaps(t, diags)
			if !hasRule(diags, tc.wantRule) {
				t.Errorf("expected %s, got %+v", tc.wantRule, diags)
			}
			if tc.forbid != "" && hasRule(diags, tc.forbid) {
				t.Errorf("expected %s to be deduplicated in favor of %s, got %+v", tc.forbid, tc.wantRule, diags)
			}
		})
	}
}

func TestPERF022AndPERF090DistinctSpans(t *testing.T) {
	src := `stdenv.mkDerivation rec {
  pname = "demo";
  version = "1.0";
  name = "${pname}-${version}";
  dontUnpack = true;
  installPhase = "mkdir -p $out";
}`
	f := nixparse.ParseBytes("test.nix", []byte(src))
	if len(f.Errors) > 0 {
		t.Fatalf("parse errors: %v", f.Errors)
	}
	diags := AnalyzeFile(f, Options{})
	assertZeroSameSpanOverlaps(t, diags)
	if !hasRule(diags, "PERF022") || !hasRule(diags, "PERF090") {
		t.Fatalf("expected both PERF022 (on rec attrset) and PERF090 (on mkDerivation call), got %+v", diags)
	}
}

func TestDeduplicateSameSpanDirectCrossFile(t *testing.T) {
	sp := nixparse.Span{Start: 10, End: 42}
	in := []Diagnostic{
		{File: "a.nix", RuleID: "PERF079", Severity: SeverityWarning, Span: sp, Message: "cross-file"},
		{File: "a.nix", RuleID: "PERF021", Severity: SeverityWarning, Span: sp, Message: "local loop-inv"},
	}
	out := deduplicateSameSpan(in)
	if len(out) != 1 || out[0].RuleID != "PERF021" {
		t.Fatalf("expected PERF021 to win over PERF079 on identical span, got %+v", out)
	}
}

func TestEvaluatorImpactCatalogTags(t *testing.T) {
	valid := map[string]bool{
		EvaluatorImpactBoth:          true,
		EvaluatorImpactIetsAmplified: true,
		EvaluatorImpactNixBoehmGC:    true,
		EvaluatorImpactLegacyNixOnly: true,
	}
	counts := make(map[string]int)
	for _, r := range Catalog() {
		if !valid[r.EvaluatorImpact] {
			t.Errorf("rule %s has invalid EvaluatorImpact %q", r.ID, r.EvaluatorImpact)
		}
		counts[r.EvaluatorImpact]++
		if r.ID == "PERF078" && r.AutoFixable {
			t.Errorf("PERF078 must remain strictly advisory (AutoFixable=false)")
		}
	}

	wantSpecific := map[string]string{
		"PERF001": EvaluatorImpactIetsAmplified,
		"PERF002": EvaluatorImpactIetsAmplified,
		"PERF003": EvaluatorImpactIetsAmplified,
		"PERF006": EvaluatorImpactIetsAmplified,
		"PERF007": EvaluatorImpactIetsAmplified,
		"PERF038": EvaluatorImpactIetsAmplified,
		"PERF234": EvaluatorImpactIetsAmplified,
		"PERF238": EvaluatorImpactIetsAmplified,
		"PERF239": EvaluatorImpactIetsAmplified,
		"PERF235": EvaluatorImpactNixBoehmGC,
		"PERF111": EvaluatorImpactLegacyNixOnly,
		"PERF078": EvaluatorImpactBoth,
	}
	for id, want := range wantSpecific {
		meta, ok := LookupRule(id)
		if !ok {
			t.Fatalf("LookupRule(%q) failed", id)
		}
		if meta.EvaluatorImpact != want {
			t.Errorf("rule %s: expected EvaluatorImpact=%q, got %q", id, want, meta.EvaluatorImpact)
		}
	}
	if counts[EvaluatorImpactIetsAmplified] < 20 {
		t.Errorf("expected >= 20 iets-amplified rules, got %d", counts[EvaluatorImpactIetsAmplified])
	}
}

func TestPERF043NamedPredicatesNotSafeAutoFix(t *testing.T) {
	// Two named predicates add a wrapper closure per element (empirical regression on Nix & iets):
	// PERF043 must NOT mark this fix Safe.
	fNamed := nixparse.ParseBytes("test.nix", []byte(`builtins.filter isSmall (builtins.filter isPos xs)`))
	diagsNamed := AnalyzeFile(fNamed, Options{EnabledRules: map[string]bool{"PERF043": true}})
	if len(diagsNamed) != 1 || diagsNamed[0].RuleID != "PERF043" {
		t.Fatalf("expected 1 PERF043 diagnostic, got %+v", diagsNamed)
	}
	if diagsNamed[0].Fix != nil && diagsNamed[0].Fix.Safe {
		t.Errorf("PERF043 with two named predicates must not be marked Safe auto-fix")
	}

	// One inline lambda + one named predicate reuses the lambda without an extra wrapper call: Safe.
	fMixed := nixparse.ParseBytes("test.nix", []byte(`builtins.filter (x: x < 10) (builtins.filter isPos xs)`))
	diagsMixed := AnalyzeFile(fMixed, Options{EnabledRules: map[string]bool{"PERF043": true}})
	if len(diagsMixed) != 1 || diagsMixed[0].Fix == nil || !diagsMixed[0].Fix.Safe {
		t.Fatalf("expected Safe PERF043 fix when one predicate is an inline lambda, got %+v", diagsMixed)
	}
}
