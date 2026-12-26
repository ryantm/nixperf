package profile

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseIetsParStats(t *testing.T) {
	stderr := `warning: unknown setting 'eval-cores'
files=2 thunks=0 calls=2400800 drvs=0 store_adds=0 arena_bytes=38421901 arena_mapped=100663296 rss_kb=74908 compile=491.318µs ir_size=32
parallel: fibers=5 tasks=19 effect-bails=2 steals=7 parks=3 fiber-parks=1 main-parks=2 main-wait=12.5ms busy=89ms deadlocks=0 main-stack-resident=144K handoffs=4 spins=11
`
	ps := ParseIetsParStats([]byte(stderr))
	if ps == nil {
		t.Fatalf("expected IetsParStats to be parsed")
	}
	if ps.Fibers != 5 || ps.Tasks != 19 || ps.EffectBails != 2 || ps.Steals != 7 {
		t.Fatalf("unexpected core parallel stats: %+v", ps)
	}
	if ps.Parks != 3 || ps.FiberParks != 1 || ps.MainParks != 2 || ps.Deadlocks != 0 {
		t.Fatalf("unexpected park/deadlock stats: %+v", ps)
	}
	if ps.MainWaitMs != 12.5 || ps.BusyMs != 89.0 {
		t.Fatalf("expected main-wait=12.5ms busy=89ms, got wait=%v busy=%v", ps.MainWaitMs, ps.BusyMs)
	}
	if ps.MainStackResidentBytes != 144*1024 {
		t.Fatalf("expected main-stack-resident=147456, got %d", ps.MainStackResidentBytes)
	}
	if ps.Handoffs != 4 || ps.Spins != 11 {
		t.Fatalf("expected handoffs=4 spins=11, got handoffs=%d spins=%d", ps.Handoffs, ps.Spins)
	}

	// Seconds & MiB units
	stderr2 := `parallel: fibers=2 tasks=2 effect-bails=0 steals=0 parks=0 fiber-parks=0 main-parks=0 main-wait=1.5s busy=500us deadlocks=1 main-stack-resident=2M`
	ps2 := ParseIetsParStats([]byte(stderr2))
	if ps2 == nil || ps2.MainWaitMs != 1500.0 || ps2.BusyMs != 0.5 || ps2.Deadlocks != 1 || ps2.MainStackResidentBytes != 2*1024*1024 {
		t.Fatalf("unexpected unit-parsed par stats: %+v", ps2)
	}

	if ParseIetsParStats([]byte("no parallel line here")) != nil {
		t.Fatalf("expected nil when no parallel: line present")
	}
}

func TestAnalyzeScalingAndFormatters(t *testing.T) {
	// Good scaling case
	goodPts := []WorkerScalingPoint{
		{Workers: 1, MedianWallMs: 400, MinWallMs: 390, MaxWallMs: 410, PeakRSSBytes: 50 * 1024 * 1024, ArenaBytes: 20 * 1024 * 1024, CompileMs: 1.5},
		{Workers: 2, MedianWallMs: 220, MinWallMs: 210, MaxWallMs: 230, PeakRSSBytes: 70 * 1024 * 1024, ArenaBytes: 21 * 1024 * 1024, CompileMs: 1.5, ParStats: &IetsParStats{Fibers: 8, Tasks: 16, Steals: 6, Parks: 1, BusyMs: 390, MainStackResidentBytes: 64 * 1024}},
		{Workers: 4, MedianWallMs: 120, MinWallMs: 115, MaxWallMs: 125, PeakRSSBytes: 95 * 1024 * 1024, ArenaBytes: 22 * 1024 * 1024, CompileMs: 1.6, ParStats: &IetsParStats{Fibers: 16, Tasks: 32, Steals: 18, Parks: 2, BusyMs: 405, MainStackResidentBytes: 128 * 1024}},
	}
	baseW, bestW, maxSpd, verdict, diag := AnalyzeScaling(goodPts)
	if baseW != 1 || bestW != 4 || maxSpd < 3.3 || verdict != "GOOD_SCALING" {
		t.Fatalf("expected GOOD_SCALING best=4 speedup~3.33, got base=%d best=%d spd=%.2f verdict=%s diag=%s",
			baseW, bestW, maxSpd, verdict, diag)
	}
	if goodPts[2].ParallelEfficiency < 0.80 || goodPts[2].RSSOverheadRatio < 1.85 {
		t.Fatalf("unexpected derived ratios on 4w point: %+v", goodPts[2])
	}

	res := &ScalingResult{
		SchemaVersion:   "1",
		IetsVersion:     "iets 0.4.1",
		Target:          "bench.nix",
		RunsPerWorker:   3,
		BaselineWorkers: baseW,
		BestWorkers:     bestW,
		MaxSpeedup:      maxSpd,
		ScalingVerdict:  verdict,
		Diagnosis:       diag,
		Points:          goodPts,
	}
	md := FormatScalingLLM(res)
	if !strings.Contains(md, "GOOD_SCALING") || !strings.Contains(md, "Throughput & Memory Scaling") || !strings.Contains(md, "IETS_PAR_STATS=1") {
		t.Errorf("unexpected FormatScalingLLM output:\n%s", md)
	}
	js, err := FormatScalingJSON(res)
	if err != nil {
		t.Fatalf("FormatScalingJSON error: %v", err)
	}
	var roundTrip ScalingResult
	if err := json.Unmarshal([]byte(js), &roundTrip); err != nil || roundTrip.BestWorkers != 4 {
		t.Fatalf("FormatScalingJSON round-trip failed: err=%v rt=%+v", err, roundTrip)
	}

	// Contended case
	badPts := []WorkerScalingPoint{
		{Workers: 1, MedianWallMs: 100, PeakRSSBytes: 40 * 1024 * 1024, ArenaBytes: 10 * 1024 * 1024},
		{Workers: 4, MedianWallMs: 130, PeakRSSBytes: 85 * 1024 * 1024, ArenaBytes: 11 * 1024 * 1024, ParStats: &IetsParStats{Fibers: 12, Tasks: 4, EffectBails: 3, MainWaitMs: 60}},
	}
	_, _, _, badVerdict, _ := AnalyzeScaling(badPts)
	if badVerdict != "CONTENDED" {
		t.Fatalf("expected CONTENDED verdict, got %q", badVerdict)
	}
}

func TestLiveIetsScaling(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not found on PATH")
	}
	res, err := RunIetsScaling(context.Background(), ScalingOptions{
		Expr:    `let fib = n: if n <= 1 then n else fib (n - 1) + fib (n - 2); in builtins.genList (i: fib 20) 8`,
		Workers: []int{1, 2, 4},
		Runs:    2,
	})
	if err != nil {
		t.Fatalf("RunIetsScaling failed: %v", err)
	}
	if len(res.Points) != 3 {
		t.Fatalf("expected 3 worker points, got %d", len(res.Points))
	}
	for _, p := range res.Points {
		if p.ExitCode != 0 {
			t.Fatalf("worker=%d exited %d: %s", p.Workers, p.ExitCode, p.StderrPreview)
		}
		if p.ArenaBytes == 0 || p.MedianWallMs <= 0 {
			t.Errorf("worker=%d missing telemetry: %+v", p.Workers, p)
		}
		if p.Workers > 1 && p.ParStats == nil {
			t.Errorf("worker=%d expected IetsParStats from IETS_PAR_STATS=1", p.Workers)
		}
	}
	md := FormatScalingLLM(res)
	if !strings.Contains(md, "Multi-Worker Scaling & Contention Profile") {
		t.Errorf("unexpected live scaling markdown:\n%s", md)
	}
}

func TestDetectAnomaliesRT029ToRT031AndDocs(t *testing.T) {
	res := &ProfileResult{
		Evaluator: "iets",
		WallMs:    200.0,
		IetsStats: &IetsStats{
			Files:              120,
			ArenaBytes:         700 * 1024 * 1024, // 700 MiB -> RT031
			ArenaMappedBytes:   1024 * 1024 * 1024,
			CompileMs:          80.0, // 40% of 200ms -> RT030
			IRSize:             128000,
			TotalStoreAddBytes: 60 * 1024 * 1024, // 60 MiB -> RT029
			StoreAdds: []IetsStoreAdd{
				{Event: "store-add", Kind: "tree", Size: 55 * 1024 * 1024, From: "/repo", At: "flake.nix:12:5"},
			},
			Buckets: map[string]IetsObjectBucket{
				"list_concat": {Kind: "list_concat", Count: 5000, Bytes: 220 * 1024 * 1024},
				"attrs_upd":   {Kind: "attrs_upd", Count: 4000, Bytes: 140 * 1024 * 1024},
			},
		},
	}

	anomalies := DetectAnomalies(res)
	got := make(map[string]Anomaly)
	for _, a := range anomalies {
		got[a.Code] = a
		if a.DocsURL != AnomalyDocURL(a.Code) {
			t.Errorf("anomaly %s expected DocsURL %q, got %q", a.Code, AnomalyDocURL(a.Code), a.DocsURL)
		}
	}
	for _, code := range []string{"RT029", "RT030", "RT031"} {
		if _, ok := got[code]; !ok {
			t.Errorf("expected %s to trigger, got %+v", code, anomalies)
		}
	}

	// Verify RT029 also triggers on single >= 20 MiB tree add even when total < 50 MiB
	singleTreeRes := &ProfileResult{
		Evaluator: "iets",
		WallMs:    20.0, // < 50ms so RT030 must NOT fire even with high compile share
		IetsStats: &IetsStats{
			CompileMs:          15.0,
			ArenaBytes:         100 * 1024 * 1024, // < 512 MiB so RT031 must NOT fire
			TotalStoreAddBytes: 25 * 1024 * 1024,
			StoreAdds: []IetsStoreAdd{
				{Event: "store-add", Kind: "tree", Size: 25 * 1024 * 1024, From: "/repo/big", At: "default.nix:3:1"},
			},
		},
	}
	an2 := DetectAnomalies(singleTreeRes)
	got2 := make(map[string]bool)
	for _, a := range an2 {
		got2[a.Code] = true
	}
	if !got2["RT029"] || got2["RT030"] || got2["RT031"] {
		t.Errorf("expected only RT029 on singleTreeRes, got %+v", got2)
	}

	// Verify docs/anomalies/rt029.md..rt031.md exist with valid mmdoc anchors
	docsDir := filepath.Join("..", "..", "docs", "anomalies")
	if _, err := os.Stat(docsDir); err == nil {
		for _, slug := range []string{"rt029", "rt030", "rt031"} {
			p := filepath.Join(docsDir, slug+".md")
			body, err := os.ReadFile(p)
			if err != nil {
				t.Errorf("missing doc page %s: %v", p, err)
				continue
			}
			if !strings.Contains(string(body), "{#"+slug+"}") {
				t.Errorf("doc page %s missing anchor {#%s}", p, slug)
			}
		}
	}
}

func TestFormatHTMLStandaloneInteractive(t *testing.T) {
	// Nil safety
	nilHTML := FormatHTML(nil)
	if !strings.Contains(nilHTML, "<!DOCTYPE html>") {
		t.Fatalf("expected valid HTML for nil ProfileResult")
	}

	r := &ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		Timestamp:  "2026-12-26T00:00:00Z",
		Command:    []string{"iets", "eval", "--expr", "1 + 1"},
		WallMs:     123.4,
		Process:    ProcessMetrics{UserCPUMs: 100.0, SysCPUMs: 15.0, PeakRSSBytes: 96 * 1024 * 1024},
		NixStats: &NixStats{
			NrFunctionCalls: 42000,
			NrThunks:        1200,
			NrPrimOpCalls:   300,
		},
		IetsStats: &IetsStats{
			Files:              5,
			ArenaBytes:         48 * 1024 * 1024,
			ArenaMappedBytes:   128 * 1024 * 1024,
			CompileMs:          4.2,
			IRSize:             4096,
			ProfileMode:        "alloc",
			TotalStoreAddBytes: 1024 * 1024,
			TopBuckets: []IetsObjectBucket{
				{Kind: "env", Count: 42000, Bytes: 32 * 1024 * 1024},
				{Kind: "list_concat", Count: 500, Bytes: 12 * 1024 * 1024},
			},
			StoreAdds: []IetsStoreAdd{
				{Event: "store-add", Kind: "tree", Size: 1024 * 1024, From: "/repo/src", At: "flake.nix:10:1"},
			},
		},
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 100,
			UniqueStacks: 4,
			Frequency:    999,
			TopCallPaths: []CallPathEntry{
				{Path: "flake.nix:10:1:build -> <nixpkgs>/lib/lists.nix:42:3:foldl' [x10]", Samples: 75, Pct: 75.0},
				{Path: "flake.nix:10:1:build -> flake.nix:25:1:helper", Samples: 25, Pct: 25.0},
			},
			UserHotspots: []HotspotEntry{
				{Display: "flake.nix:10:1:build", Scope: "user", BoundaryPct: 100.0, InclPct: 100.0, SelfPct: 0.0},
			},
			TopInclusive: []HotspotEntry{
				{Display: "flake.nix:10:1:build", Scope: "user", InclPct: 100.0, SelfPct: 0.0},
			},
			TopSelf: []HotspotEntry{
				{Display: "<nixpkgs>/lib/lists.nix:42:3:foldl'", Scope: "store", SelfPct: 75.0, InclPct: 75.0},
			},
			Dominators: []DominatorChokePoint{
				{Display: "flake.nix:10:1:build", Scope: "user", RetainedPct: 100.0, InclPct: 100.0, DominatedSubs: 2, Snippet: "let build = x: </script><script>alert(1)</script>;"},
			},
		},
		Anomalies: []Anomaly{
			{
				Code:       "RT029",
				Severity:   "high",
				Title:      "Excessive store-add NAR volume",
				Evidence:   "60.0 MiB copied",
				Suggestion: "Use lib.fileset.toSource",
				DocsURL:    AnomalyDocURL("RT029"),
			},
		},
		MemoCandidates: []MemoCandidate{
			{Display: "flake.nix:25:1 (helper)", Scope: "user", Calls: 5000, InclPct: 25.0, ROIScore: 117.5, Suggestion: "Hoist invariant arguments"},
		},
	}

	out := FormatHTML(r)
	for _, want := range []string{
		"<!DOCTYPE html>",
		"Interactive Flamegraph &amp; Hotspots",
		"Call-Graph Dominator Choke-Points",
		"Bump-Arena Breakdown",
		"Store Additions",
		"Runtime Anomalies",
		"RT029",
		"FLAME_DATA",
		"flake.nix:10:1:build",
		"list_concat",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("FormatHTML missing expected section/token %q", want)
		}
	}
	// Must have ZERO external CDN/script/stylesheet references
	if strings.Contains(out, "<script src=") || strings.Contains(out, "<link rel=\"stylesheet\"") || strings.Contains(out, "cdn.") {
		t.Errorf("FormatHTML must be strictly zero-dependency with no external script/stylesheet links")
	}
	// Must safely escape injected script tag
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Errorf("FormatHTML failed to escape HTML in snippet")
	}
}
