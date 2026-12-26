package optimize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/superopt"
)

func TestFormatHTMLFullStudioAndXSSSafety(t *testing.T) {
	tmp := t.TempDir()
	fixFile := filepath.Join(tmp, "hot.nix")
	origSrc := "let xs = [ 1 2 3 ]; in builtins.foldl' (acc: x: acc ++ [ x ]) [] xs\n"
	if err := os.WriteFile(fixFile, []byte(origSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	xss := `</script><script>alert("xss")</script><img src=x onerror=alert(2)>`
	folded := strings.Join([]string{
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;" + fixFile + ":1:24:hotLoop 70",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:1100:5:pushDownProperties;" + fixFile + ":1:24:" + xss + " 30",
	}, "\n")
	fg := profile.ParseFlamegraph([]byte(folded), tmp, 99, 10)

	prof := &profile.ProfileResult{
		Evaluator:  "nix",
		NixVersion: "nix 2.35.6",
		Timestamp:  "2026-12-26T15:00:00Z",
		WorkDir:    tmp,
		Command:    []string{"nix", "eval", ".#nixosConfigurations.prod.config.system.build.toplevel", xss},
		WallMs:     245.5,
		Process:    profile.ProcessMetrics{UserCPUMs: 210.0, SysCPUMs: 25.0, PeakRSSBytes: 256 * 1024 * 1024},
		MemoryTimeline: []profile.MemSample{
			{ElapsedMs: 10, RSSBytes: 64 * 1024 * 1024},
			{ElapsedMs: 240, RSSBytes: 256 * 1024 * 1024},
		},
		NixStats: &profile.NixStats{
			NrFunctionCalls: 50000,
			NrThunks:        12000,
			NrPrimOpCalls:   8000,
			Values:          profile.NixAllocBucket{Number: 10000, Bytes: 32 * 1024 * 1024},
		},
		Derived: profile.DerivedStats{
			EvalCPUMs:            210.0,
			GCTotalBytes:         400 * 1024 * 1024,
			GCCycles:             8,
			StructuredBytesTotal: 32 * 1024 * 1024,
		},
		Flamegraph: fg,
		Anomalies: []profile.Anomaly{
			{
				Code:       "RT001",
				Severity:   "high",
				Title:      "Quadratic attrset merge " + xss,
				Evidence:   "copied 500000 values",
				Suggestion: "use builtins.listToAttrs",
			},
		},
		MemoCandidates: []profile.MemoCandidate{
			{Display: "hot.nix:1:24:hotLoop", Scope: "user", Calls: 4000, InclPct: 70.0, ROIScore: 85.0, Suggestion: "hoist invariant work"},
		},
	}
	prof.NixOSModules = profile.DetectNixOSModules(prof, 10)

	startIdx := strings.Index(origSrc, "builtins.foldl'")
	endIdx := len(strings.TrimRight(origSrc, "\n"))

	rep := &Report{
		Profile:         prof,
		FilesAnalyzed:   []string{fixFile},
		BaselineSavedTo: "before.json",
		ConfirmedHot: []CorrelatedFinding{
			{
				HotFrame:    "hot.nix:1:24:hotLoop",
				RuntimePct:  70.0,
				Correlation: "line_match",
				Diagnostic: lint.Diagnostic{
					File:       fixFile,
					RuleID:     "PERF001",
					RuleName:   "quadratic-list-concat",
					Severity:   lint.SeverityError,
					Line:       1,
					Col:        startIdx + 1,
					Message:    "Quadratic ++ inside foldl' " + xss,
					Snippet:    strings.TrimSpace(origSrc),
					Suggestion: "Replace with builtins.map",
					Fix: &lint.Fix{
						Title: "Replace quadratic foldl' ++ with builtins.map",
						Safe:  true,
						Edits: []lint.TextEdit{{
							Start:       startIdx,
							End:         endIdx,
							Replacement: "builtins.map (x: x) xs",
						}},
					},
				},
			},
		},
		ProfileGuided: []ProfileGuidedFinding{
			{
				Code:       "PG001",
				Title:      "Hot O(n^2) pure-Nix list set operation",
				File:       "hot.nix",
				Line:       12,
				RuntimePct: 18.5,
				HotFrame:   "hot.nix:12:5",
				Snippet:    "lib.unique items " + xss,
				Message:    "Confirmed hot lib.unique",
				Suggestion: "Index with builtins.listToAttrs",
			},
		},
		SuperoptCandidates: []HotSuperopt{
			{
				HotFrame:    "hot.nix:1:24:hotLoop",
				RuntimePct:  70.0,
				Correlation: "line_match",
				CostDrop:    800.0,
				ImpactScore: 56000.0,
				Optimization: superopt.Optimization{
					File:         fixFile,
					Line:         1,
					Col:          24,
					Original:     "builtins.concatLists (builtins.map f xs)",
					Optimized:    "builtins.concatMap f xs",
					OriginalCost: 1000,
					BestCost:     200,
					CostSavedPct: 80.0,
					RulesFired:   []egraph.AppliedRule{{Rule: "concatLists-map-to-concatMap"}},
				},
			},
		},
		StaticFindings: []lint.Diagnostic{
			{
				File:       "<expr>",
				RuleID:     "PERF006",
				RuleName:   "length-gt-zero",
				Severity:   lint.SeverityWarning,
				Line:       3,
				Col:        1,
				Message:    "Use xs != [] instead of builtins.length xs > 0",
				Snippet:    "builtins.length xs > 0",
				Suggestion: "Replace with xs != []",
				Fix: &lint.Fix{
					Title: "Replace length > 0 with != []",
					Safe:  true,
					Edits: []lint.TextEdit{{Start: 0, End: 22, Replacement: "xs != []"}},
				},
			},
		},
	}

	out := FormatHTML(rep)

	for _, want := range []string{
		"<!DOCTYPE html>",
		"nixperf Performance Studio",
		`class="np-nav"`,
		`href="#overview"`,
		`href="#flamegraph"`,
		`href="#hotspots"`,
		`href="#lint-fixes"`,
		`href="#superopt"`,
		"Wall Time",
		"Peak RSS / Arena",
		"Lint Issues",
		"Auto-Fixable",
		"Superopt Savings",
		`id="icicleSvg"`,
		`const FLAME_DATA =`,
		`const SANDWICH_DATA =`,
		`class="rss-sparkline"`,
		"NixOS / <code>evalModules</code> Attribution",
		"Call-Graph Dominator Choke-Points",
		"High-ROI Memoization &amp; Hoisting Candidates",
		"PERF001",
		"PG001",
		"Safe Auto-Fix Unified Diffs",
		`class="diff-line diff-add"`,
		`class="diff-line diff-del"`,
		"builtins.map (x: x) xs",
		"concatLists-map-to-concatMap",
		"builtins.concatMap f xs",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("optimize.FormatHTML missing expected token %q", want)
		}
	}

	// Strictly zero-dependency and XSS-safe
	for _, forbidden := range []string{
		`<script>alert("xss")</script>`,
		`<img src=x onerror=alert(2)>`,
		`<script src=`,
		`<link rel="stylesheet"`,
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("optimize.FormatHTML leaked forbidden/XSS sequence %q", forbidden)
		}
	}

	// Nil safety
	nilOut := FormatHTML(nil)
	if !strings.Contains(nilOut, "<!DOCTYPE html>") || !strings.Contains(nilOut, "No optimization data") {
		t.Fatalf("unexpected FormatHTML(nil) output: %q", nilOut)
	}

	// Empty report (no Profile) safety
	emptyOut := FormatHTML(&Report{})
	if !strings.Contains(emptyOut, "<!DOCTYPE html>") || !strings.Contains(emptyOut, "No interactive flamegraph samples available") {
		t.Fatalf("unexpected FormatHTML(&Report{}) output")
	}
}
