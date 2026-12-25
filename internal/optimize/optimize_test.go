package optimize

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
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
