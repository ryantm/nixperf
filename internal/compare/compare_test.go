package compare

import (
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
)

func TestCompareImprovementAndRegressionGates(t *testing.T) {
	base := &profile.ProfileResult{
		WallMs:  1000,
		Process: profile.ProcessMetrics{PeakRSSBytes: 500 * 1024 * 1024},
		Derived: profile.DerivedStats{
			EvalCPUMs:    800,
			GCTimeMs:     200,
			GCTotalBytes: 1000 * 1024 * 1024,
		},
		NixStats: &profile.NixStats{
			NrThunks:               100000,
			NrFunctionCalls:        50000,
			NrOpUpdateValuesCopied: 200000,
			List:                   profile.NixListStats{Concats: 5000},
		},
		Anomalies: []profile.Anomaly{{Code: "RT001", Title: "Quadratic attrset"}},
	}

	better := &profile.ProfileResult{
		WallMs:  400,
		Process: profile.ProcessMetrics{PeakRSSBytes: 250 * 1024 * 1024},
		Derived: profile.DerivedStats{
			EvalCPUMs:    300,
			GCTimeMs:     50,
			GCTotalBytes: 200 * 1024 * 1024,
		},
		NixStats: &profile.NixStats{
			NrThunks:               40000,
			NrFunctionCalls:        20000,
			NrOpUpdateValuesCopied: 0,
			List:                   profile.NixListStats{Concats: 0},
		},
	}

	res := Compare(base, better, Thresholds{MaxTimeRegressionPct: 10, MaxRSSRegressionPct: 10})
	if res.Verdict != "IMPROVED" || res.GateFailed {
		t.Fatalf("expected IMPROVED without gate failure, got %+v", res)
	}
	if len(res.ResolvedAnomalies) != 1 {
		t.Fatalf("expected 1 resolved anomaly, got %+v", res.ResolvedAnomalies)
	}
	md := FormatLLM(res)
	if !strings.Contains(md, "IMPROVED") || !strings.Contains(md, "-60.0%") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}

	worse := &profile.ProfileResult{
		WallMs:  1300,
		Process: profile.ProcessMetrics{PeakRSSBytes: 600 * 1024 * 1024},
		Derived: profile.DerivedStats{EvalCPUMs: 1100, GCTotalBytes: 1500 * 1024 * 1024},
	}
	reg := Compare(base, worse, Thresholds{MaxTimeRegressionPct: 15, MaxRSSRegressionPct: 10})
	if reg.Verdict != "REGRESSED" || !reg.GateFailed || len(reg.GateFailures) != 2 {
		t.Fatalf("expected REGRESSED with 2 gate failures, got %+v", reg)
	}
}

func TestCompareFunctionPrimOpAndDominatorDeltas(t *testing.T) {
	base := &profile.ProfileResult{
		WallMs: 500,
		Derived: profile.DerivedStats{
			TopFunctions: []profile.HotFunctionCall{
				{Display: "util.nix:10:1 (slowMerge)", Count: 5000},
			},
		},
		NixStats: &profile.NixStats{
			PrimOps: map[string]int64{"foldl'": 100, "concatLists": 20},
		},
		Flamegraph: &profile.FlamegraphSummary{
			Dominators: []profile.DominatorChokePoint{
				{Display: "util.nix:10:1:slowMerge", RetainedPct: 65.0},
			},
		},
	}
	cand := &profile.ProfileResult{
		WallMs: 120,
		Derived: profile.DerivedStats{
			TopFunctions: []profile.HotFunctionCall{
				{Display: "util.nix:10:1 (slowMerge)", Count: 50},
			},
		},
		NixStats: &profile.NixStats{
			PrimOps: map[string]int64{"foldl'": 0, "listToAttrs": 100},
		},
		Flamegraph: &profile.FlamegraphSummary{
			Dominators: []profile.DominatorChokePoint{
				{Display: "util.nix:10:1:slowMerge", RetainedPct: 5.0},
			},
		},
	}
	res := Compare(base, cand, Thresholds{})
	if len(res.FunctionDeltas) == 0 || res.FunctionDeltas[0].Delta != -4950 {
		t.Fatalf("expected function delta -4950, got %+v", res.FunctionDeltas)
	}
	if len(res.PrimOpDeltas) < 2 {
		t.Fatalf("expected primop deltas, got %+v", res.PrimOpDeltas)
	}
	if len(res.DominatorChanges) != 1 || res.DominatorChanges[0].DeltaPctPts != -60.0 {
		t.Fatalf("expected dominator shift -60.0pp, got %+v", res.DominatorChanges)
	}
	md := FormatLLM(res)
	if !strings.Contains(md, "Call-Graph Dominator Shifts") || !strings.Contains(md, "Exact Function Call-Count Deltas") || !strings.Contains(md, "Exact PrimOp Call-Count Deltas") {
		t.Fatalf("expected new comparison sections in markdown:\n%s", md)
	}
}
