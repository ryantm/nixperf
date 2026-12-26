package compare

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
)

func makeMultiRunProfile(walls, cpus []float64, rsses, allocs []int64, nixStats *profile.NixStats) *profile.ProfileResult {
	n := len(walls)
	runs := make([]profile.RunSummary, n)
	for i := 0; i < n; i++ {
		runs[i] = profile.RunSummary{
			WallMs:       walls[i],
			EvalCPUMs:    cpus[i],
			PeakRSSBytes: rsses[i],
			GCTotalBytes: allocs[i],
		}
	}
	medIdx := n / 2
	return &profile.ProfileResult{
		Evaluator:  "nix",
		NixVersion: "nix 2.35.6",
		WallMs:     walls[medIdx],
		Process:    profile.ProcessMetrics{PeakRSSBytes: rsses[medIdx]},
		Derived: profile.DerivedStats{
			EvalCPUMs:    cpus[medIdx],
			GCTotalBytes: allocs[medIdx],
		},
		NixStats: nixStats,
		MultiRun: &profile.MultiRunStats{
			Runs:           n,
			MedianWallMs:   walls[medIdx],
			MedianPeakRSS:  rsses[medIdx],
			MedianEvalCPU:  cpus[medIdx],
			IndividualRuns: runs,
		},
	}
}

func TestCompareDeterministicVsNoisyVerdicts(t *testing.T) {
	mib := int64(1024 * 1024)

	// 1. Noisy wall/CPU change (+12% median, wide overlapping variance, p > 0.05) with identical deterministic counters -> NEUTRAL
	baseNoisy := makeMultiRunProfile(
		[]float64{80, 95, 100, 140, 160},
		[]float64{70, 85, 90, 130, 150},
		[]int64{100 * mib, 100 * mib, 100 * mib, 100 * mib, 100 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{NrThunks: 10000, NrFunctionCalls: 20000, NrPrimOpCalls: 5000},
	)
	candNoisy := makeMultiRunProfile(
		[]float64{75, 90, 112, 135, 155},
		[]float64{65, 80, 102, 125, 145},
		[]int64{100 * mib, 100 * mib, 100 * mib, 100 * mib, 100 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{NrThunks: 10000, NrFunctionCalls: 20000, NrPrimOpCalls: 5000},
	)

	resNoisy := Compare(baseNoisy, candNoisy, Thresholds{})
	if !resNoisy.HasMultiRunStats {
		t.Fatalf("expected HasMultiRunStats=true")
	}
	if resNoisy.Verdict != "NEUTRAL" {
		t.Fatalf("expected NEUTRAL for noisy non-significant +12%% shift, got %q", resNoisy.Verdict)
	}

	// Verify deterministic vs noisy classification and Stats attachment
	var sawWall, sawCPU, sawRSS, sawAlloc, sawThunks bool
	for _, m := range resNoisy.Metrics {
		switch m.Name {
		case "Wall Time":
			sawWall = true
			if m.Deterministic || m.Stats == nil || m.Stats.Significant {
				t.Fatalf("unexpected Wall Time metric: %+v", m)
			}
		case "Eval CPU Time":
			sawCPU = true
			if m.Deterministic || m.Stats == nil {
				t.Fatalf("unexpected Eval CPU metric: %+v", m)
			}
		case "Peak RSS":
			sawRSS = true
			if m.Deterministic || m.Stats == nil {
				t.Fatalf("unexpected Peak RSS metric: %+v", m)
			}
		case "GC Total Allocated":
			sawAlloc = true
			if !m.Deterministic || m.Stats == nil {
				t.Fatalf("unexpected GC Total Allocated metric: %+v", m)
			}
		case "Thunks Created", "Function Calls", "PrimOp Calls", "AttrSet // Copies", "List ++ Concats":
			if m.Name == "Thunks Created" {
				sawThunks = true
			}
			if !m.Deterministic {
				t.Fatalf("expected %s to be deterministic", m.Name)
			}
		}
	}
	if !sawWall || !sawCPU || !sawRSS || !sawAlloc || !sawThunks {
		t.Fatalf("missing expected metrics in Compare result")
	}

	// 2. Statistically significant noisy wall-time improvement -> IMPROVED, FormatLLM shows p-value & 95% CI
	baseSig := makeMultiRunProfile(
		[]float64{198, 200, 201, 199, 202, 200},
		[]float64{180, 181, 179, 182, 180, 181},
		[]int64{120 * mib, 121 * mib, 120 * mib, 119 * mib, 120 * mib, 121 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{NrThunks: 10000, NrFunctionCalls: 20000},
	)
	candSig := makeMultiRunProfile(
		[]float64{158, 160, 161, 159, 162, 160},
		[]float64{142, 141, 140, 143, 142, 141},
		[]int64{119 * mib, 120 * mib, 120 * mib, 121 * mib, 120 * mib, 119 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{NrThunks: 10000, NrFunctionCalls: 20000},
	)
	resSig := Compare(baseSig, candSig, Thresholds{})
	if resSig.Verdict != "IMPROVED" {
		t.Fatalf("expected IMPROVED for statistically significant -20%% wall time, got %q", resSig.Verdict)
	}
	md := FormatLLM(resSig)
	for _, want := range []string{"95% CI", "p<0.001", "deterministic", "noisy", "IMPROVED"} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatLLM missing %q:\n%s", want, md)
		}
	}

	// 3. Noisy wall time (not significant) + deterministic counter drop >= 5% -> IMPROVED
	candDetImprove := makeMultiRunProfile(
		[]float64{75, 90, 112, 135, 155},
		[]float64{65, 80, 102, 125, 145},
		[]int64{100 * mib, 100 * mib, 100 * mib, 100 * mib, 100 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{NrThunks: 7000, NrFunctionCalls: 20000, NrPrimOpCalls: 5000},
	)
	resDet := Compare(baseNoisy, candDetImprove, Thresholds{})
	if resDet.Verdict != "IMPROVED" {
		t.Fatalf("expected IMPROVED when deterministic Thunks dropped -30%% despite noisy wall time, got %q", resDet.Verdict)
	}
}

func TestDuelMultiRunStats(t *testing.T) {
	mib := int64(1024 * 1024)
	nixRes := makeMultiRunProfile(
		[]float64{240, 242, 238, 241, 239},
		[]float64{210, 212, 208, 211, 209},
		[]int64{120 * mib, 121 * mib, 119 * mib, 120 * mib, 122 * mib},
		[]int64{180 * mib, 180 * mib, 180 * mib, 180 * mib, 180 * mib},
		&profile.NixStats{NrThunks: 50000, NrFunctionCalls: 80000},
	)
	nixRes.StdoutHash = "samehash123456"

	ietsRes := makeMultiRunProfile(
		[]float64{60, 61, 59, 60, 62},
		[]float64{55, 56, 54, 55, 56},
		[]int64{80 * mib, 81 * mib, 79 * mib, 80 * mib, 80 * mib},
		[]int64{40 * mib, 40 * mib, 40 * mib, 40 * mib, 40 * mib},
		&profile.NixStats{NrThunks: 1000, NrFunctionCalls: 80000},
	)
	ietsRes.Evaluator = "iets"
	ietsRes.NixVersion = "iets 0.4.1"
	ietsRes.StdoutHash = "samehash123456"
	ietsRes.IetsStats = &profile.IetsStats{Thunks: 1000, Calls: 80000, ArenaBytes: 40 * mib}

	duel := BuildDuelResult("bench.nix", 5, nixRes, ietsRes)
	if duel.WallStats == nil || duel.RSSStats == nil {
		t.Fatalf("expected WallStats and RSSStats populated for Runs=5, got wall=%v rss=%v", duel.WallStats, duel.RSSStats)
	}
	if !duel.WallStats.Significant || !duel.RSSStats.Significant {
		t.Fatalf("expected significant WallStats & RSSStats, got wall=%+v rss=%+v", duel.WallStats, duel.RSSStats)
	}

	md := FormatDuelLLM(duel)
	for _, want := range []string{"Statistical Confidence", "95% CI", "p<0.001", "n=5", "statistically significant"} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatDuelLLM missing %q:\n%s", want, md)
		}
	}

	// Single-run duel should leave WallStats & RSSStats nil
	singleDuel := BuildDuelResult("bench.nix", 1, nixRes, ietsRes)
	if singleDuel.WallStats != nil || singleDuel.RSSStats != nil {
		t.Fatalf("expected nil stats for Runs=1")
	}
}

func TestFormatDiffHTMLRedBlueFlamegraph(t *testing.T) {
	mib := int64(1024 * 1024)
	base := makeMultiRunProfile(
		[]float64{200, 202, 198, 201, 199},
		[]float64{180, 181, 179, 180, 181},
		[]int64{100 * mib, 100 * mib, 101 * mib, 99 * mib, 100 * mib},
		[]int64{200 * mib, 200 * mib, 200 * mib, 200 * mib, 200 * mib},
		&profile.NixStats{
			NrThunks:        50000,
			NrFunctionCalls: 40000,
			PrimOps:         map[string]int64{"foldl'": 1000, "listToAttrs": 10},
		},
	)
	base.Command = []string{"nix", "eval", ".#base"}
	base.Derived.TopFunctions = []profile.HotFunctionCall{{Display: "lib.nix:10:1 (slowMerge)", Count: 5000}}
	base.Anomalies = []profile.Anomaly{{Code: "RT001", Title: "Quadratic attrset"}}
	base.Flamegraph = &profile.FlamegraphSummary{
		TotalSamples: 1000,
		TopCallPaths: []profile.CallPathEntry{
			{Path: "eval -> lib.nix:10:1 (slowMerge) -> builtins.foldl'", Samples: 600, Pct: 60.0},
			{Path: "eval -> parser.nix:5:1 (<script>bad)", Samples: 100, Pct: 10.0},
		},
		TopInclusive: []profile.HotspotEntry{
			{Display: "lib.nix:10:1 (slowMerge)", Scope: "user", InclSamples: 600, InclPct: 60.0},
			{Display: "parser.nix:5:1 (<script>bad)", Scope: "user", InclSamples: 100, InclPct: 10.0},
		},
		Dominators: []profile.DominatorChokePoint{
			{Display: "lib.nix:10:1 (slowMerge)", Scope: "user", RetainedPct: 60.0},
		},
	}

	cand := makeMultiRunProfile(
		[]float64{140, 142, 139, 141, 140},
		[]float64{125, 126, 124, 125, 126},
		[]int64{90 * mib, 91 * mib, 89 * mib, 90 * mib, 90 * mib},
		[]int64{120 * mib, 120 * mib, 120 * mib, 120 * mib, 120 * mib},
		&profile.NixStats{
			NrThunks:        20000,
			NrFunctionCalls: 15000,
			PrimOps:         map[string]int64{"foldl'": 200, "listToAttrs": 500},
		},
	)
	cand.Command = []string{"nix", "eval", ".#cand"}
	cand.Derived.TopFunctions = []profile.HotFunctionCall{{Display: "lib.nix:10:1 (slowMerge)", Count: 200}}
	cand.Flamegraph = &profile.FlamegraphSummary{
		TotalSamples: 800,
		TopCallPaths: []profile.CallPathEntry{
			{Path: "eval -> lib.nix:10:1 (slowMerge) -> builtins.foldl'", Samples: 80, Pct: 10.0},
			{Path: "eval -> parser.nix:5:1 (<script>bad)", Samples: 320, Pct: 40.0},
		},
		TopInclusive: []profile.HotspotEntry{
			{Display: "lib.nix:10:1 (slowMerge)", Scope: "user", InclSamples: 80, InclPct: 10.0},
			{Display: "parser.nix:5:1 (<script>bad)", Scope: "user", InclSamples: 320, InclPct: 40.0},
		},
		Dominators: []profile.DominatorChokePoint{
			{Display: "lib.nix:10:1 (slowMerge)", Scope: "user", RetainedPct: 10.0},
		},
	}

	res := Compare(base, cand, Thresholds{})
	doc := FormatDiffHTML(base, cand, res)

	for _, want := range []string{
		"<!DOCTYPE html>",
		"</html>",
		"<svg id=\"diffFlameSvg\"",
		"Red-Blue Differential Flamegraph",
		"const DIFF_FLAME =",
		"diffColor(",
		"95% CI",
		"pill-det",
		"pill-noisy",
		"Call-Graph Dominator Shifts",
		"Exact Function Call-Count Deltas",
		"Exact PrimOp Call-Count Deltas",
		"RESOLVED",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("FormatDiffHTML missing %q", want)
		}
	}

	// Ensure unescaped <script> from frame name was not injected verbatim into HTML/JS
	if strings.Contains(doc, "parser.nix:5:1 (<script>bad)") {
		t.Fatalf("unescaped <script> found in FormatDiffHTML output")
	}

	// Parse embedded DIFF_FLAME JSON and validate red/blue deltas + parent width invariant
	marker := "const DIFF_FLAME = "
	idx := strings.Index(doc, marker)
	if idx < 0 {
		t.Fatalf("missing DIFF_FLAME payload")
	}
	rest := doc[idx+len(marker):]
	endIdx := strings.Index(rest, ";\n")
	if endIdx < 0 {
		t.Fatalf("unterminated DIFF_FLAME JSON")
	}
	var payload diffFlamePayload
	if err := json.Unmarshal([]byte(rest[:endIdx]), &payload); err != nil {
		t.Fatalf("failed to unmarshal DIFF_FLAME JSON: %v", err)
	}
	if payload.BaseSamples != 1000 || payload.CandSamples != 800 {
		t.Fatalf("unexpected sample totals: %+v", payload)
	}

	var sawBlue, sawRed bool
	var checkTree func(n *diffFlameNode)
	checkTree = func(n *diffFlameNode) {
		if strings.Contains(n.Name, "slowMerge") && n.DeltaPctPts < -40 {
			sawBlue = true
		}
		if strings.Contains(n.Name, "parser.nix") && n.DeltaPctPts > 20 {
			sawRed = true
		}
		childSum := 0.0
		for _, ch := range n.Children {
			childSum += ch.WidthPct
			checkTree(ch)
		}
		if childSum > n.WidthPct+1e-6 {
			t.Errorf("parent %q WidthPct=%.3f < sum(children)=%.3f", n.Name, n.WidthPct, childSum)
		}
	}
	checkTree(payload.Root)
	if !sawBlue || !sawRed {
		t.Fatalf("expected both improved (blue) and regressed (red) nodes in diff flamegraph; sawBlue=%v sawRed=%v", sawBlue, sawRed)
	}

	// Fallback when TopCallPaths is empty (TopInclusive fallback)
	baseInclOnly := &profile.ProfileResult{
		WallMs: 100,
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 100,
			TopInclusive: []profile.HotspotEntry{{Display: "a.nix:1:1", Scope: "user", InclSamples: 50, InclPct: 50}},
		},
	}
	candInclOnly := &profile.ProfileResult{
		WallMs: 120,
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 100,
			TopInclusive: []profile.HotspotEntry{{Display: "a.nix:1:1", Scope: "user", InclSamples: 80, InclPct: 80}},
		},
	}
	inclPayload := buildDiffFlamePayload(baseInclOnly.Flamegraph, candInclOnly.Flamegraph)
	if len(inclPayload.Root.Children) != 1 || inclPayload.Root.Children[0].DeltaPctPts != 30.0 {
		t.Fatalf("unexpected TopInclusive fallback payload: %+v", inclPayload.Root.Children)
	}

	// Nil safety
	nilHTML := FormatDiffHTML(nil, nil, nil)
	if !strings.Contains(nilHTML, "<!DOCTYPE html>") || !strings.Contains(nilHTML, "No comparison data") {
		t.Fatalf("unexpected nil FormatDiffHTML output: %q", nilHTML)
	}
}
