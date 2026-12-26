package optimize

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/superopt"
)

func TestOptimizeCorrelatesHotspotsWithStaticFindings(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}
	samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "pathological.nix"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), Options{
		Profile: profile.Options{
			File:         samplePath,
			Freq:         99,
			AutoResample: true,
			TraceIFD:     true,
		},
	})
	if err != nil {
		t.Fatalf("optimize.Run failed: %v", err)
	}
	if len(rep.ConfirmedHot) == 0 {
		t.Fatalf("expected correlated hot findings, got none")
	}
	hasLineMatch := false
	for _, cf := range rep.ConfirmedHot {
		if cf.Correlation == "line_match" {
			hasLineMatch = true
			break
		}
	}
	if !hasLineMatch {
		t.Errorf("expected at least one direct line_match correlation, got %+v", rep.ConfirmedHot)
	}
	md := FormatLLM(rep)
	if !strings.Contains(md, "Priority 1: Confirmed-Hot Pathological Patterns") {
		t.Errorf("missing expected section in LLM dossier:\n%s", md)
	}
}

func TestProfileGuidedHotspotAnalysis(t *testing.T) {
	expr := `let
  xs = [ "a" "b" "c" ];
  a = lib.unique xs;
  b = lib.recursiveUpdate x y;
  c = builtins.deepSeq z 1;
in a`
	prof := &profile.ProfileResult{
		Flamegraph: &profile.FlamegraphSummary{
			UserHotspots: []profile.HotspotEntry{
				{File: "<expr>", Line: 3, Scope: "expr", InclPct: 45.0, Display: "<expr>:3"},
				{File: "<expr>", Line: 4, Scope: "expr", InclPct: 12.0, Display: "<expr>:4"},
				{File: "<expr>", Line: 5, Scope: "expr", InclPct: 5.0, Display: "<expr>:5"},
			},
		},
	}
	pg := analyzeProfileGuidedHotspots(prof, expr, nil)
	if len(pg) != 3 {
		t.Fatalf("expected 3 profile-guided findings, got %d: %+v", len(pg), pg)
	}
	wantCodes := map[string]bool{"PG001": true, "PG004": true, "PG005": true}
	for _, f := range pg {
		delete(wantCodes, f.Code)
	}
	if len(wantCodes) != 0 {
		t.Errorf("missing expected profile-guided codes: %+v (got %+v)", wantCodes, pg)
	}
	rep := &Report{Profile: prof, ProfileGuided: pg}
	md := FormatLLM(rep)
	if !strings.Contains(md, "Priority 1b: Profile-Guided Dynamic Hotspots") || !strings.Contains(md, "PG001") {
		t.Errorf("expected profile-guided section in LLM output:\n%s", md)
	}

	// Test PG006-PG010 detectors
	expr2 := `let
  a = lib.splitString ":" s;
  b = lib.sourceByRegex ./. [ ".*" ];
  c = builtins.fromTOML txt;
  d = lib.naturalSort xs;
  e = big // small;
in e`
	prof2 := &profile.ProfileResult{
		Flamegraph: &profile.FlamegraphSummary{
			UserHotspots: []profile.HotspotEntry{
				{File: "<expr>", Line: 2, Scope: "expr", InclPct: 25.0, Display: "<expr>:2"},
				{File: "<expr>", Line: 3, Scope: "expr", InclPct: 15.0, Display: "<expr>:3"},
				{File: "<expr>", Line: 4, Scope: "expr", InclPct: 10.0, Display: "<expr>:4"},
				{File: "<expr>", Line: 5, Scope: "expr", InclPct: 8.0, Display: "<expr>:5"},
				{File: "<expr>", Line: 6, Scope: "expr", InclPct: 6.0, Display: "<expr>:6"},
			},
		},
	}
	pg2 := analyzeProfileGuidedHotspots(prof2, expr2, nil)
	got2 := make(map[string]bool)
	for _, f := range pg2 {
		got2[f.Code] = true
	}
	for _, want := range []string{"PG006", "PG007", "PG008", "PG009", "PG010"} {
		if !got2[want] {
			t.Errorf("expected %s in profile-guided findings, got %+v", want, pg2)
		}
	}

	// Test PG011-PG012 detectors
	expr3 := `let
  a = lib.fileset.toSource { root = ./.; fileset = ./src; };
  b = lib.generators.toINI { } cfg;
in [ a b ]`
	prof3 := &profile.ProfileResult{
		Flamegraph: &profile.FlamegraphSummary{
			UserHotspots: []profile.HotspotEntry{
				{File: "<expr>", Line: 2, Scope: "expr", InclPct: 18.0, Display: "<expr>:2"},
				{File: "<expr>", Line: 3, Scope: "expr", InclPct: 14.0, Display: "<expr>:3"},
			},
		},
	}
	pg3 := analyzeProfileGuidedHotspots(prof3, expr3, nil)
	got3 := make(map[string]bool)
	for _, f := range pg3 {
		got3[f.Code] = true
	}
	for _, want := range []string{"PG011", "PG012"} {
		if !got3[want] {
			t.Errorf("expected %s in profile-guided findings, got %+v", want, pg3)
		}
	}

	// Test PG013-PG014 detectors
	expr4 := `let
  a = lib.mkIf cfg.enable { x = 1; };
  b = builtins.removeAttrs s [ "unused" ];
in [ a b ]`
	prof4 := &profile.ProfileResult{
		Flamegraph: &profile.FlamegraphSummary{
			UserHotspots: []profile.HotspotEntry{
				{File: "<expr>", Line: 2, Scope: "expr", InclPct: 16.0, Display: "<expr>:2"},
				{File: "<expr>", Line: 3, Scope: "expr", InclPct: 12.0, Display: "<expr>:3"},
			},
		},
	}
	pg4 := analyzeProfileGuidedHotspots(prof4, expr4, nil)
	got4 := make(map[string]bool)
	for _, f := range pg4 {
		got4[f.Code] = true
	}
	for _, want := range []string{"PG013", "PG014"} {
		if !got4[want] {
			t.Errorf("expected %s in profile-guided findings, got %+v", want, pg4)
		}
	}
}

func TestCorrelateSuperoptCandidatesRanking(t *testing.T) {
	hotFile := canonicalFile("/tmp/hot.nix")
	coldFile := canonicalFile("/tmp/cold.nix")

	fileHeat := map[string]float64{
		hotFile: 40.0,
	}
	lineHeats := map[string][]lineHeatEntry{
		hotFile: {
			{line: 10, pct: 30.0, disp: "hot.nix:10"},
			{line: 25, pct: 5.0, disp: "hot.nix:25"},
		},
	}

	opts := []superopt.Optimization{
		// Lower impact: 5% * 1000 = 5,000
		{
			File:         hotFile,
			Line:         25,
			Col:          3,
			Original:     "builtins.concatLists (builtins.map f xs)",
			Optimized:    "builtins.concatMap f xs",
			OriginalCost: 1200,
			BestCost:     200,
			CostSavedPct: 83.3,
			RulesFired:   []egraph.AppliedRule{{Rule: "concatLists-map-to-concatMap"}},
		},
		// Highest impact: 30% * 800 = 24,000
		{
			File:         hotFile,
			Line:         10,
			Col:          5,
			Original:     "builtins.length (builtins.filter p xs) > 0",
			Optimized:    "builtins.any p xs",
			OriginalCost: 900,
			BestCost:     100,
			CostSavedPct: 88.9,
			RulesFired:   []egraph.AppliedRule{{Rule: "length-filter-gt0-to-any"}},
		},
		// File-hot fallback on line 50 (no direct line match): 40% * 300 = 12,000
		{
			File:         hotFile,
			Line:         50,
			Col:          1,
			Original:     "builtins.length (builtins.attrNames s) == 0",
			Optimized:    "s == {}",
			OriginalCost: 350,
			BestCost:     50,
			CostSavedPct: 85.7,
		},
		// Cold file: must be excluded
		{
			File:         coldFile,
			Line:         3,
			Col:          1,
			Original:     "builtins.concatLists (builtins.map f xs)",
			Optimized:    "builtins.concatMap f xs",
			OriginalCost: 5000,
			BestCost:     100,
			CostSavedPct: 98.0,
		},
	}

	ranked := correlateSuperoptCandidates(opts, fileHeat, lineHeats)
	if len(ranked) != 3 {
		t.Fatalf("expected 3 correlated hot superopt candidates (cold excluded), got %d: %+v", len(ranked), ranked)
	}
	// Verify ranking by RuntimePct * (OriginalCost - BestCost): 24000 > 12000 > 5000
	if ranked[0].Optimization.Line != 10 || ranked[0].ImpactScore != 24000 || ranked[0].Correlation != "line_match" {
		t.Errorf("unexpected #1 candidate: %+v", ranked[0])
	}
	if ranked[1].Optimization.Line != 50 || ranked[1].ImpactScore != 12000 || ranked[1].Correlation != "file_hot" {
		t.Errorf("unexpected #2 candidate: %+v", ranked[1])
	}
	if ranked[2].Optimization.Line != 25 || ranked[2].ImpactScore != 5000 || ranked[2].Correlation != "line_match" {
		t.Errorf("unexpected #3 candidate: %+v", ranked[2])
	}

	rep := &Report{
		Profile:            &profile.ProfileResult{},
		SuperoptCandidates: ranked,
	}
	md := FormatLLM(rep)
	for _, want := range []string{
		"Priority 1c: Profile-Guided E-Graph Superoptimizations",
		"impact score `24000`",
		"length-filter-gt0-to-any",
		"builtins.any p xs",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatLLM missing %q:\n%s", want, md)
		}
	}
}

func TestOptimizeWithSuperoptLive(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}
	samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "pathological.nix"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), Options{
		Profile: profile.Options{
			File:         samplePath,
			Freq:         99,
			AutoResample: true,
			TraceIFD:     true,
		},
		Superopt:       true,
		SuperoptTarget: "nix",
	})
	if err != nil {
		t.Fatalf("optimize.Run with Superopt failed: %v", err)
	}
	if len(rep.SuperoptCandidates) == 0 {
		t.Fatalf("expected SuperoptCandidates on pathological.nix, got none")
	}
	for i := 1; i < len(rep.SuperoptCandidates); i++ {
		if rep.SuperoptCandidates[i].ImpactScore > rep.SuperoptCandidates[i-1].ImpactScore {
			t.Errorf("SuperoptCandidates not sorted descending by ImpactScore: [%d]=%.1f > [%d]=%.1f",
				i, rep.SuperoptCandidates[i].ImpactScore, i-1, rep.SuperoptCandidates[i-1].ImpactScore)
		}
	}
	md := FormatLLM(rep)
	if !strings.Contains(md, "Priority 1c: Profile-Guided E-Graph Superoptimizations") {
		t.Errorf("expected superopt section in FormatLLM:\n%s", md)
	}
	t.Logf("Found %d hot superopt candidates; top: line %d (%s -> %s, score=%.0f)",
		len(rep.SuperoptCandidates),
		rep.SuperoptCandidates[0].Optimization.Line,
		rep.SuperoptCandidates[0].Optimization.Original,
		rep.SuperoptCandidates[0].Optimization.Optimized,
		rep.SuperoptCandidates[0].ImpactScore)
}

func TestOptimizeWithSuperoptIetsLive(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not in PATH")
	}
	samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "pathological.nix"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), Options{
		Profile: profile.Options{
			File:         samplePath,
			Evaluator:    "iets",
			ExtraNixArgs: []string{"--strict"},
			Freq:         999,
			AutoResample: true,
		},
		Superopt:       true,
		SuperoptTarget: "iets",
	})
	if err != nil {
		t.Fatalf("optimize.Run (iets + superopt) failed: %v", err)
	}
	if len(rep.SuperoptCandidates) == 0 {
		t.Fatalf("expected SuperoptCandidates with iets backend, got none (flamegraph=%+v)", rep.Profile.Flamegraph)
	}
	t.Logf("iets optimize+superopt found %d hot candidates; top impact=%.0f",
		len(rep.SuperoptCandidates), rep.SuperoptCandidates[0].ImpactScore)
}
