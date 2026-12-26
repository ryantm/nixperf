package buildprof

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
)

func TestParseSyntheticNixLogClassicAndDeterminate(t *testing.T) {
	logLines := []string{
		`noise line before events`,
		`@nix {"action":"start","id":1,"parent":0,"type":10113,"name":"BuildInstallables","ts":1000.0}`,
		`@nix {"action":"start","id":2,"parent":0,"type":10113,"name":"QueryMissing","ts":1000.05}`,
		`@nix {"action":"stop","id":2,"ts":1000.2}`,
		`@nix {"action":"msg","level":3,"msg":"this derivation will be built:","ts":1000.2}`,
		`@nix {"action":"msg","level":3,"msg":"  /nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv","ts":1000.2}`,
		`@nix {"action":"start","id":10,"parent":0,"type":102,"ts":1000.2}`,
		`@nix {"action":"start","id":11,"parent":10,"type":104,"ts":1000.2}`,
		`@nix {"action":"start","id":12,"parent":10,"type":103,"ts":1000.2}`,
		// Waiting for build slot (50ms)
		`@nix {"action":"start","id":13,"parent":11,"type":111,"text":"waiting for '/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv'","ts":1000.2}`,
		`@nix {"action":"stop","id":13,"ts":1000.25}`,
		// Local build with stdenv phases (1000.25 -> 1001.25 = 1000ms)
		`@nix {"action":"start","id":20,"parent":11,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv","localhost",1,1],"text":"building '/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv'","ts":1000.25}`,
		`@nix {"action":"result","id":20,"type":104,"fields":["unpackPhase"],"ts":1000.25}`,
		`@nix {"action":"result","id":20,"type":104,"fields":["configurePhase"],"ts":1000.35}`,
		`@nix {"action":"result","id":20,"type":104,"fields":["buildPhase"],"ts":1000.55}`,
		`@nix {"action":"result","id":20,"type":101,"fields":["cc -O2 main.c"],"ts":1000.80}`,
		`@nix {"action":"result","id":20,"type":104,"fields":["fixupPhase"],"ts":1001.15}`,
		`@nix {"action":"result","id":20,"type":10114,"payload":{"nix.build.result":{"status":"Built","success":true,"startTime":1000,"stopTime":1001,"builtOutputs":{"out":{"outPath":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-app-1.0"}}}},"ts":1001.25}`,
		`@nix {"action":"stop","id":20,"ts":1001.25}`,
		// Concurrent substitution with file transfer bytes (1000.30 -> 1000.80 = 500ms)
		`@nix {"action":"start","id":30,"parent":12,"type":108,"fields":["/nix/store/cccccccccccccccccccccccccccccccc-libfoo-2.0","https://cache.nixos.org"],"ts":1000.30}`,
		`@nix {"action":"start","id":31,"parent":30,"type":101,"fields":["https://cache.nixos.org/nar/foo.nar.xz"],"ts":1000.31}`,
		`@nix {"action":"result","id":31,"type":105,"fields":[524288,1048576,1,0],"ts":1000.50}`,
		`@nix {"action":"result","id":31,"type":105,"fields":[1048576,1048576,0,0],"ts":1000.78}`,
		`@nix {"action":"stop","id":31,"ts":1000.79}`,
		`@nix {"action":"stop","id":30,"ts":1000.80}`,
		// Malformed line should be skipped gracefully
		`@nix {not valid json`,
		`@nix {"action":"stop","id":12,"ts":1001.25}`,
		`@nix {"action":"stop","id":11,"ts":1001.25}`,
		`@nix {"action":"stop","id":10,"ts":1001.25}`,
		`@nix {"action":"stop","id":1,"ts":1001.25}`,
	}

	prof, err := AnalyzeLog([]byte(strings.Join(logLines, "\n")), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog failed: %v", err)
	}

	if prof.LocalBuildCount != 1 {
		t.Errorf("LocalBuildCount = %d, want 1", prof.LocalBuildCount)
	}
	if prof.CacheHitCount != 1 {
		t.Errorf("CacheHitCount = %d, want 1", prof.CacheHitCount)
	}
	if prof.TotalDrvs != 2 {
		t.Errorf("TotalDrvs = %d, want 2", prof.TotalDrvs)
	}
	if math.Abs(prof.CacheHitRatePct-50.0) > 0.1 {
		t.Errorf("CacheHitRatePct = %.2f, want 50.0", prof.CacheHitRatePct)
	}
	if math.Abs(prof.EvalTimeMs-50.0) > 1.0 {
		t.Errorf("EvalTimeMs = %.2f, want ~50ms (up to QueryMissing)", prof.EvalTimeMs)
	}
	if math.Abs(prof.WallTimeMs-1250.0) > 1.0 {
		t.Errorf("WallTimeMs = %.2f, want ~1250ms", prof.WallTimeMs)
	}
	if math.Abs(prof.TotalWaitMs-50.0) > 1.0 {
		t.Errorf("TotalWaitMs = %.2f, want ~50ms", prof.TotalWaitMs)
	}
	if prof.DownloadBytes != 1048576 {
		t.Errorf("DownloadBytes = %d, want 1048576", prof.DownloadBytes)
	}
	if len(prof.PhaseBreakdown) != 4 {
		t.Fatalf("PhaseBreakdown len = %d, want 4 (%+v)", len(prof.PhaseBreakdown), prof.PhaseBreakdown)
	}
	if prof.PhaseBreakdown[0].Phase != "buildPhase" || math.Abs(prof.PhaseBreakdown[0].TotalMs-600.0) > 1.0 {
		t.Errorf("top phase = %+v, want buildPhase ~600ms", prof.PhaseBreakdown[0])
	}
	if prof.Derivations[0].LogLineCount != 1 {
		t.Errorf("LogLineCount = %d, want 1", prof.Derivations[0].LogLineCount)
	}
}

func TestParseLogTimestampVariantsAndErrors(t *testing.T) {
	logLines := []string{
		`2026-01-02T03:04:05.000Z @nix {"action":"start","id":1,"parent":0,"type":102}`,
		`2026-01-02T03:04:05.100Z @nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-broken.drv","",1,1]}`,
		`2026-01-02T03:04:05.200Z @nix {"action":"result","id":2,"type":101,"fields":["Running phase: buildPhase"]}`,
		`2026-01-02T03:04:05.350Z @nix {"action":"result","id":2,"type":101,"fields":["fatal: missing header"]}`,
		`2026-01-02T03:04:05.400Z @nix {"action":"stop","id":2}`,
		`2026-01-02T03:04:05.410Z @nix {"action":"msg","level":0,"msg":"\u001b[31;1merror:\u001b[0m builder for '/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-broken.drv' failed with exit code 1"}`,
		`2026-01-02T03:04:05.420Z @nix {"action":"stop","id":1}`,
	}
	prof, err := AnalyzeLog([]byte(strings.Join(logLines, "\n")), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog failed: %v", err)
	}
	if prof.FailedBuildCount != 1 {
		t.Errorf("FailedBuildCount = %d, want 1", prof.FailedBuildCount)
	}
	if len(prof.Errors) != 1 || prof.Errors[0].DrvName != "broken" {
		t.Fatalf("Errors = %+v, want 1 error for broken", prof.Errors)
	}
	if len(prof.PhaseBreakdown) != 1 || prof.PhaseBreakdown[0].Phase != "buildPhase" {
		t.Errorf("Running phase heuristic failed: %+v", prof.PhaseBreakdown)
	}
}

func TestWeightedDiamondCriticalPath(t *testing.T) {
	base := "/nix/store/00000000000000000000000000000001-base.drv"
	left := "/nix/store/00000000000000000000000000000002-left.drv"
	right := "/nix/store/00000000000000000000000000000003-right.drv"
	root := "/nix/store/00000000000000000000000000000004-root.drv"

	g := &closure.DrvGraph{
		Roots: []string{root},
		Nodes: map[string]*closure.Derivation{
			base:  {Path: base, Name: "base"},
			left:  {Path: left, Name: "left", InputDrvs: map[string][]string{base: {"out"}}},
			right: {Path: right, Name: "right", InputDrvs: map[string][]string{base: {"out"}}},
			root:  {Path: root, Name: "root", InputDrvs: map[string][]string{left: {"out"}, right: {"out"}}},
		},
		Edges: []closure.DrvEdge{
			{From: root, To: left},
			{From: root, To: right},
			{From: left, To: base},
			{From: right, To: base},
		},
	}

	// Diamond weights: base=200ms, left=1000ms, right=700ms, root=300ms.
	// Longest path: base(200) -> left(1000) -> root(300) = 1500ms.
	// Parallel branch: base(200) -> right(700) -> root(300) = 1200ms.
	// Cutting left in half (1000->500) makes right branch critical (1200ms) -> saves EXACTLY 300ms!
	// Caching left (1000->0) still hits right branch (1200ms) -> saves EXACTLY 300ms!
	// Cutting base in half (200->100) saves 100ms on BOTH branches -> saves 100ms!
	// Caching base (200->0) saves 200ms on BOTH branches -> saves 200ms!
	drvs := []DrvExecution{
		{DrvPath: base, Name: "base", Kind: "build", StartMs: 0, EndMs: 200, DurationMs: 200},
		{DrvPath: left, Name: "left", Kind: "build", StartMs: 200, EndMs: 1200, DurationMs: 1000},
		{DrvPath: right, Name: "right", Kind: "build", StartMs: 200, EndMs: 900, DurationMs: 700},
		{DrvPath: root, Name: "root", Kind: "build", StartMs: 1200, EndMs: 1500, DurationMs: 300},
	}

	cp, cpMs, src := ComputeCriticalPath(drvs, g, 1500)
	if src != "dag" {
		t.Fatalf("CriticalPathSource = %q, want dag", src)
	}
	if math.Abs(cpMs-1500.0) > 0.01 {
		t.Fatalf("CriticalPathMs = %.2f, want 1500.0", cpMs)
	}
	if len(cp) != 3 {
		t.Fatalf("CriticalPath len = %d, want 3 (%+v)", len(cp), cp)
	}
	wantNames := []string{"base", "left", "root"}
	for i, w := range wantNames {
		if cp[i].Name != w {
			t.Errorf("cp[%d].Name = %q, want %q", i, cp[i].Name, w)
		}
	}
	// Check exact sibling-aware WhatIf savings!
	if math.Abs(cp[0].WhatIfHalfSavedMs-100.0) > 0.01 || math.Abs(cp[0].WhatIfCachedSavedMs-200.0) > 0.01 {
		t.Errorf("base what-if = half:%.2f cached:%.2f, want 100 / 200", cp[0].WhatIfHalfSavedMs, cp[0].WhatIfCachedSavedMs)
	}
	if math.Abs(cp[1].WhatIfHalfSavedMs-300.0) > 0.01 || math.Abs(cp[1].WhatIfCachedSavedMs-300.0) > 0.01 {
		t.Errorf("left what-if = half:%.2f cached:%.2f, want 300 / 300 (bounded by parallel right=700ms)", cp[1].WhatIfHalfSavedMs, cp[1].WhatIfCachedSavedMs)
	}
	if math.Abs(cp[2].WhatIfHalfSavedMs-150.0) > 0.01 || math.Abs(cp[2].WhatIfCachedSavedMs-300.0) > 0.01 {
		t.Errorf("root what-if = half:%.2f cached:%.2f, want 150 / 300", cp[2].WhatIfHalfSavedMs, cp[2].WhatIfCachedSavedMs)
	}

	// Verify cyclic graph does not infinite-loop.
	g.Edges = append(g.Edges, closure.DrvEdge{From: base, To: root})
	g.Nodes[base].InputDrvs = map[string][]string{root: {"out"}}
	cpCyclic, _, _ := ComputeCriticalPath(drvs, g, 1500)
	if len(cpCyclic) == 0 {
		t.Errorf("expected non-empty critical path even with cyclic graph guard")
	}
}

func TestParallelismMath(t *testing.T) {
	// 4 derivations running 1000ms each in 2 waves of 2 => total work = 4000ms over 2000ms span.
	// AvgParallelism = 2.0, MaxParallelism = 2. With MaxJobs = 4 => CoreEfficiencyPct = 50%, IdleSlotFraction = 0.5.
	lines := []string{
		`@nix {"action":"start","id":1,"parent":0,"type":102,"ts":100.0}`,
		`@nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000001-a.drv","",1,1],"ts":100.0}`,
		`@nix {"action":"start","id":3,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000002-b.drv","",1,1],"ts":100.0}`,
		`@nix {"action":"stop","id":2,"ts":101.0}`,
		`@nix {"action":"stop","id":3,"ts":101.0}`,
		`@nix {"action":"start","id":4,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000003-c.drv","",1,1],"ts":101.0}`,
		`@nix {"action":"start","id":5,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000004-d.drv","",1,1],"ts":101.0}`,
		`@nix {"action":"stop","id":4,"ts":102.0}`,
		`@nix {"action":"stop","id":5,"ts":102.0}`,
		`@nix {"action":"stop","id":1,"ts":102.0}`,
	}
	prof, err := AnalyzeLogWithOptions([]byte(strings.Join(lines, "\n")), nil, Options{MaxJobs: 4})
	if err != nil {
		t.Fatalf("AnalyzeLogWithOptions failed: %v", err)
	}
	if math.Abs(prof.AvgParallelism-2.0) > 0.05 {
		t.Errorf("AvgParallelism = %.2f, want 2.0", prof.AvgParallelism)
	}
	if prof.MaxParallelism != 2 {
		t.Errorf("MaxParallelism = %d, want 2", prof.MaxParallelism)
	}
	if math.Abs(prof.CoreEfficiencyPct-50.0) > 0.5 {
		t.Errorf("CoreEfficiencyPct = %.2f, want 50.0", prof.CoreEfficiencyPct)
	}
	if math.Abs(prof.IdleSlotFraction-0.5) > 0.01 {
		t.Errorf("IdleSlotFraction = %.4f, want 0.5", prof.IdleSlotFraction)
	}
}

func TestAllEightAnomaliesAndCatalog(t *testing.T) {
	cat := CatalogAnomalies()
	if len(cat) != 8 {
		t.Fatalf("CatalogAnomalies len = %d, want 8", len(cat))
	}
	for i, m := range cat {
		wantCode := fmt.Sprintf("BRT%03d", i+1)
		if m.Code != wantCode {
			t.Errorf("cat[%d].Code = %q, want %q", i, m.Code, wantCode)
		}
		wantURL := fmt.Sprintf("%s/anomalies/brt%03d/", DocsBaseURL, i+1)
		if m.DocsURL != wantURL {
			t.Errorf("cat[%d].DocsURL = %q, want %q", i, m.DocsURL, wantURL)
		}
	}

	hasCode := func(list []BuildAnomaly, code string) bool {
		for _, a := range list {
			if a.Code == code {
				if a.DocsURL != AnomalyDocURL(code) {
					t.Errorf("%s missing expected DocsURL: got %q", code, a.DocsURL)
				}
				return true
			}
		}
		return false
	}

	// BRT001: Serial critical-path bottleneck (>40% wall time while >50% slots idle)
	p1 := &BuildProfile{
		WallTimeMs:       10000,
		BuildPhaseWallMs: 10000,
		MaxJobs:          8,
		AvgParallelism:   1.2,
		IdleSlotFraction: 0.85,
		CriticalPath: []CriticalNode{
			{DrvPath: "/nix/store/aaa-big.drv", Name: "big", DurationMs: 7000, ShareOfWallPct: 70.0, WhatIfCachedSavedMs: 7000},
		},
	}
	if !hasCode(DetectAnomalies(p1), "BRT001") {
		t.Errorf("expected BRT001 to fire")
	}

	// BRT002: Cache-miss storm
	var drvs2 []DrvExecution
	for _, pkg := range []string{"glibc-2.40", "gcc-14.2", "openssl-3.3", "python3-3.12", "cmake-3.30", "zlib-1.3"} {
		drvs2 = append(drvs2, DrvExecution{Name: pkg, Kind: "build", DurationMs: 500})
	}
	p2 := &BuildProfile{
		LocalBuildCount: len(drvs2),
		CacheHitCount:   0,
		TotalDrvs:       len(drvs2),
		CacheHitRatePct: 0,
		Derivations:     drvs2,
	}
	if !hasCode(DetectAnomalies(p2), "BRT002") {
		t.Errorf("expected BRT002 to fire")
	}

	// BRT003: Single-phase dominance (configurePhase >40%, checkPhase >50%, fixupPhase >25%)
	for _, tc := range []struct {
		phase string
		ms    float64
	}{
		{"configurePhase", 500},
		{"checkPhase", 600},
		{"fixupPhase", 350},
	} {
		p3 := &BuildProfile{
			LocalBuildCount: 1,
			Derivations: []DrvExecution{
				{
					Name:       "heavy-pkg",
					Kind:       "build",
					DurationMs: 1000,
					Phases: []PhaseSpan{
						{Name: tc.phase, DurationMs: tc.ms},
						{Name: "buildPhase", DurationMs: 1000 - tc.ms},
					},
				},
			},
		}
		if !hasCode(DetectAnomalies(p3), "BRT003") {
			t.Errorf("expected BRT003 to fire for %s=%.0fms/1000ms", tc.phase, tc.ms)
		}
	}

	// BRT004: Substituter / download bottleneck (>50% wall time)
	p4 := &BuildProfile{
		WallTimeMs:       10000,
		SubstituteWallMs: 6500,
		CacheHitCount:    12,
		DownloadBytes:    256 * 1024 * 1024,
	}
	if !hasCode(DetectAnomalies(p4), "BRT004") {
		t.Errorf("expected BRT004 to fire")
	}

	// BRT005: Eval-vs-build ratio inversion
	p5 := &BuildProfile{
		WallTimeMs:       5000,
		EvalTimeMs:       4000,
		BuildPhaseWallMs: 1000,
		TotalDrvs:        2,
	}
	if !hasCode(DetectAnomalies(p5), "BRT005") {
		t.Errorf("expected BRT005 to fire")
	}

	// BRT006: IFD eval-build serialization stall (via real log with two disjoint actRealise waves!)
	ifdLog := strings.Join([]string{
		`@nix {"action":"start","id":1,"parent":0,"type":102,"ts":100.0}`,
		`@nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000001-ifd-gen.drv","",1,1],"ts":100.1}`,
		`@nix {"action":"stop","id":2,"ts":100.5}`,
		`@nix {"action":"stop","id":1,"ts":100.5}`,
		`@nix {"action":"start","id":3,"parent":0,"type":102,"ts":101.0}`,
		`@nix {"action":"start","id":4,"parent":3,"type":105,"fields":["/nix/store/00000000000000000000000000000002-main.drv","",1,1],"ts":101.1}`,
		`@nix {"action":"stop","id":4,"ts":101.5}`,
		`@nix {"action":"stop","id":3,"ts":101.5}`,
	}, "\n")
	p6, err := AnalyzeLog([]byte(ifdLog), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog IFD failed: %v", err)
	}
	if !p6.IFDDetected || !hasCode(p6.Anomalies, "BRT006") {
		t.Errorf("expected BRT006 on 2-wave IFD log (IFDDetected=%v, waves=%d)", p6.IFDDetected, p6.RealiseWaves)
	}

	// BRT007: Uncached trivial glue derivations
	p7 := &BuildProfile{
		LocalBuildCount: 4,
		TotalDrvs:       4,
		Derivations: []DrvExecution{
			{Name: "config.json", Kind: "build", DurationMs: 12},
			{Name: "writeText-env.sh", Kind: "build", DurationMs: 15},
			{Name: "symlinkJoin-bins", Kind: "build", DurationMs: 22},
			{Name: "my-wrapper", Kind: "build", DurationMs: 18},
		},
	}
	if !hasCode(DetectAnomalies(p7), "BRT007") {
		t.Errorf("expected BRT007 to fire")
	}

	// BRT008: Low parallelism utilization
	p8 := &BuildProfile{
		TotalDrvs:         6,
		LocalBuildCount:   6,
		MaxJobs:           8,
		AvgParallelism:    1.1,
		MaxParallelism:    2,
		BuildPhaseWallMs:  5000,
		CoreEfficiencyPct: 13.75,
	}
	if !hasCode(DetectAnomalies(p8), "BRT008") {
		t.Errorf("expected BRT008 to fire")
	}

	// Clean healthy parallel build should fire 0 anomalies.
	clean := &BuildProfile{
		WallTimeMs:        2000,
		EvalTimeMs:        200,
		BuildPhaseWallMs:  1800,
		SubstituteWallMs:  300,
		MaxJobs:           4,
		TotalDrvs:         10,
		LocalBuildCount:   2,
		CacheHitCount:     8,
		CacheHitRatePct:   80.0,
		AvgParallelism:    3.2,
		MaxParallelism:    4,
		CoreEfficiencyPct: 80.0,
		IdleSlotFraction:  0.20,
		RealiseWaves:      1,
		CriticalPath: []CriticalNode{
			{Name: "app", DurationMs: 600, ShareOfWallPct: 30.0},
		},
	}
	if got := DetectAnomalies(clean); len(got) != 0 {
		t.Errorf("expected 0 anomalies on clean build, got %+v", got)
	}
}

func TestFormattersChromeTraceAndHTMLXSSSafety(t *testing.T) {
	xssName := `evil</script><script>alert("xss")</script><img src=x onerror=alert(1)>`
	prof := &BuildProfile{
		SchemaVersion:      SchemaVersion,
		Timestamp:          "2026-01-02T03:04:05Z",
		Source:             "log",
		Target:             xssName,
		WallTimeMs:         1500,
		EvalTimeMs:         200,
		BuildPhaseWallMs:   1300,
		CriticalPathMs:     1000,
		CriticalPathSource: "dag",
		TotalDrvs:          2,
		LocalBuildCount:    1,
		CacheHitCount:      1,
		CacheHitRatePct:    50.0,
		AvgParallelism:     1.5,
		MaxParallelism:     2,
		CoreEfficiencyPct:  75.0,
		CriticalPath: []CriticalNode{
			{
				DrvPath:             "/nix/store/00000000000000000000000000000001-app.drv",
				Name:                xssName,
				Kind:                "build",
				DurationMs:          1000,
				CumulativeMs:        1000,
				ShareOfCriticalPct:  100,
				ShareOfWallPct:      66.7,
				WhatIfHalfSavedMs:   500,
				WhatIfCachedSavedMs: 1000,
				DominantPhase:       "buildPhase",
			},
		},
		Derivations: []DrvExecution{
			{
				DrvPath:    "/nix/store/00000000000000000000000000000001-app.drv",
				Name:       xssName,
				Kind:       "build",
				Status:     "succeeded",
				StartMs:    200,
				EndMs:      1200,
				DurationMs: 1000,
				Lane:       0,
				Phases: []PhaseSpan{
					{Name: "configurePhase", StartMs: 200, EndMs: 400, DurationMs: 200},
					{Name: "buildPhase", StartMs: 400, EndMs: 1200, DurationMs: 800},
				},
			},
			{
				StorePath:     "/nix/store/00000000000000000000000000000002-lib",
				Name:          "lib",
				Kind:          "substitute",
				Status:        "succeeded",
				StartMs:       250,
				EndMs:         650,
				DurationMs:    400,
				DownloadBytes: 2048,
				Lane:          0,
			},
		},
		PhaseBreakdown: []PhaseSummary{
			{Phase: "buildPhase", TotalMs: 800, SharePct: 80, Count: 1, MaxMs: 800, SlowestDrv: xssName},
			{Phase: "configurePhase", TotalMs: 200, SharePct: 20, Count: 1, MaxMs: 200, SlowestDrv: xssName},
		},
		ConcurrencyTimeline: []ConcurrencySample{
			{TimeMs: 200, ActiveBuilds: 1, TotalActive: 1},
			{TimeMs: 250, ActiveBuilds: 1, ActiveSubstitutes: 1, TotalActive: 2},
			{TimeMs: 1200, ActiveBuilds: 0, ActiveSubstitutes: 0, TotalActive: 0},
		},
		Anomalies: []BuildAnomaly{
			{
				Code:       "BRT001",
				Severity:   "high",
				Title:      "Serial Critical-Path Bottleneck",
				Evidence:   xssName,
				Suggestion: "Optimize",
				DocsURL:    "javascript:alert(1)", // must be stripped by SafeHref!
			},
		},
	}

	// FormatLLM
	llm := FormatLLM(prof)
	if !strings.Contains(llm, "# Nix Build Execution Profile") || !strings.Contains(llm, "BRT001") {
		t.Errorf("FormatLLM missing expected sections:\n%s", llm)
	}

	// FormatJSON
	jsonStr, err := FormatJSON(prof)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var roundTrip BuildProfile
	if err := json.Unmarshal([]byte(jsonStr), &roundTrip); err != nil {
		t.Fatalf("FormatJSON not valid JSON: %v", err)
	}
	if roundTrip.WallTimeMs != 1500 {
		t.Errorf("round-trip WallTimeMs = %.2f, want 1500", roundTrip.WallTimeMs)
	}

	// FormatChromeTrace (Perfetto / Speedscope validation)
	traceJSON, err := FormatChromeTrace(prof)
	if err != nil {
		t.Fatalf("FormatChromeTrace failed: %v", err)
	}
	var parsedTrace struct {
		TraceEvents     []chromeTraceEvent `json:"traceEvents"`
		DisplayTimeUnit string             `json:"displayTimeUnit"`
	}
	if err := json.Unmarshal([]byte(traceJSON), &parsedTrace); err != nil {
		t.Fatalf("FormatChromeTrace invalid JSON: %v", err)
	}
	if parsedTrace.DisplayTimeUnit != "ms" {
		t.Errorf("displayTimeUnit = %q, want ms", parsedTrace.DisplayTimeUnit)
	}
	var hasMeta, hasPhaseSlice, hasCounter, hasCritBuild bool
	for _, ev := range parsedTrace.TraceEvents {
		if ev.Ph == "M" {
			hasMeta = true
		}
		if ev.Ph == "X" && ev.Cat == "stdenv.phase" && ev.Name == "buildPhase" {
			hasPhaseSlice = true
			if ev.Ts != 400000 || ev.Dur != 800000 {
				t.Errorf("buildPhase slice ts=%d dur=%d, want 400000 / 800000 us", ev.Ts, ev.Dur)
			}
		}
		if ev.Ph == "C" && ev.Name == "Active Concurrency" {
			hasCounter = true
		}
		if ev.Ph == "X" && strings.Contains(ev.Cat, "critical") {
			hasCritBuild = true
		}
	}
	if !hasMeta || !hasPhaseSlice || !hasCounter || !hasCritBuild {
		t.Errorf("Chrome trace missing expected event categories: meta=%v phase=%v counter=%v crit=%v",
			hasMeta, hasPhaseSlice, hasCounter, hasCritBuild)
	}

	// FormatHTML XSS injection safety check
	htmlOut := FormatHTML(prof)
	if !strings.Contains(htmlOut, "<!DOCTYPE html>") {
		t.Errorf("FormatHTML missing DOCTYPE")
	}
	if strings.Contains(htmlOut, `<script>alert("xss")</script>`) {
		t.Fatalf("XSS VULNERABILITY: unescaped <script> tag found in FormatHTML output")
	}
	if strings.Contains(htmlOut, `<img src=x onerror=alert(1)>`) {
		t.Fatalf("XSS VULNERABILITY: unescaped <img> tag found in FormatHTML output")
	}
	if strings.Contains(htmlOut, `href="javascript:alert(1)"`) {
		t.Fatalf("XSS VULNERABILITY: unsafe javascript: href found in FormatHTML output")
	}
	// Ensure closing </script> did not prematurely break the embedded JSON script tag.
	if strings.Contains(htmlOut, `evil</script>`) {
		t.Fatalf("XSS VULNERABILITY: unescaped </script> inside inline script JSON")
	}
}

func TestCompareBuilds(t *testing.T) {
	before := &BuildProfile{
		Target:          "before",
		WallTimeMs:      5000,
		EvalTimeMs:      500,
		CriticalPathMs:  4000,
		CacheHitRatePct: 50.0,
		CacheHitCount:   1,
		LocalBuildCount: 1,
		AvgParallelism:  1.2,
		Derivations: []DrvExecution{
			{Name: "app", Kind: "build", DurationMs: 4000},
			{Name: "lib", Kind: "substitute", DurationMs: 200},
		},
		PhaseBreakdown: []PhaseSummary{
			{Phase: "buildPhase", TotalMs: 3000},
			{Phase: "checkPhase", TotalMs: 1000},
		},
		Anomalies: []BuildAnomaly{
			{Code: "BRT001", Severity: "high", Title: "Serial Critical-Path Bottleneck"},
		},
	}

	after := &BuildProfile{
		Target:          "after",
		WallTimeMs:      2500,
		EvalTimeMs:      450,
		CriticalPathMs:  1800,
		CacheHitRatePct: 50.0,
		CacheHitCount:   1,
		LocalBuildCount: 1,
		AvgParallelism:  2.4,
		Derivations: []DrvExecution{
			{Name: "app", Kind: "substitute", DurationMs: 150}, // newly cached!
			{Name: "lib", Kind: "build", DurationMs: 1800},     // newly rebuilt!
		},
		PhaseBreakdown: []PhaseSummary{
			{Phase: "buildPhase", TotalMs: 1500},
			{Phase: "checkPhase", TotalMs: 300},
		},
		Anomalies: []BuildAnomaly{
			{Code: "BRT003", Severity: "medium", Title: "Single-Phase Dominance"},
		},
	}

	diff := CompareBuilds(before, after)
	if diff.Verdict != "improved" {
		t.Errorf("Verdict = %q, want improved", diff.Verdict)
	}
	if math.Abs(diff.WallTimeDeltaMs-(-2500.0)) > 0.01 || math.Abs(diff.WallTimeDeltaPct-(-50.0)) > 0.01 {
		t.Errorf("WallTimeDelta = %.2f (%.2f%%), want -2500 (-50%%)", diff.WallTimeDeltaMs, diff.WallTimeDeltaPct)
	}
	if math.Abs(diff.CriticalPathDeltaMs-(-2200.0)) > 0.01 {
		t.Errorf("CriticalPathDeltaMs = %.2f, want -2200", diff.CriticalPathDeltaMs)
	}
	if len(diff.NewlyRebuilt) != 1 || diff.NewlyRebuilt[0].Name != "lib" {
		t.Errorf("NewlyRebuilt = %+v, want [lib]", diff.NewlyRebuilt)
	}
	if len(diff.NewlyCached) != 1 || diff.NewlyCached[0].Name != "app" {
		t.Errorf("NewlyCached = %+v, want [app]", diff.NewlyCached)
	}
	if len(diff.SlowestRegressions) != 1 || diff.SlowestRegressions[0].Name != "lib" {
		t.Errorf("SlowestRegressions = %+v, want [lib]", diff.SlowestRegressions)
	}
	if len(diff.FastestImprovements) != 1 || diff.FastestImprovements[0].Name != "app" {
		t.Errorf("FastestImprovements = %+v, want [app]", diff.FastestImprovements)
	}
	if len(diff.NewAnomalies) != 1 || diff.NewAnomalies[0].Code != "BRT003" {
		t.Errorf("NewAnomalies = %+v, want [BRT003]", diff.NewAnomalies)
	}
	if len(diff.ResolvedAnomalies) != 1 || diff.ResolvedAnomalies[0].Code != "BRT001" {
		t.Errorf("ResolvedAnomalies = %+v, want [BRT001]", diff.ResolvedAnomalies)
	}

	llm := FormatDiffLLM(diff)
	if !strings.Contains(llm, "IMPROVED") || !strings.Contains(llm, "Newly Rebuilt") || !strings.Contains(llm, "BRT003") {
		t.Errorf("FormatDiffLLM missing expected content:\n%s", llm)
	}
	jsonOut, err := FormatDiffJSON(diff)
	if err != nil || !strings.Contains(jsonOut, `"verdict": "improved"`) {
		t.Errorf("FormatDiffJSON failed: err=%v\n%s", err, jsonOut)
	}
}

func TestRunFromLogFile(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "build.log")
	content := strings.Join([]string{
		`@nix {"action":"start","id":1,"parent":0,"type":102,"ts":10.0}`,
		`@nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/00000000000000000000000000000009-demo.drv","",1,1],"ts":10.1}`,
		`@nix {"action":"stop","id":2,"ts":10.6}`,
		`@nix {"action":"stop","id":1,"ts":10.6}`,
	}, "\n")
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp log: %v", err)
	}

	prof, err := Run(context.Background(), Options{FromLog: logPath})
	if err != nil {
		t.Fatalf("Run(FromLog) failed: %v", err)
	}
	if prof.Source != "log" || prof.LocalBuildCount != 1 || math.Abs(prof.TotalBuildWorkMs-500.0) > 1.0 {
		t.Errorf("unexpected FromLog profile: source=%q builds=%d work=%.2f", prof.Source, prof.LocalBuildCount, prof.TotalBuildWorkMs)
	}
}

type slowSyncWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	delay time.Duration
}

func (w *slowSyncWriter) Write(p []byte) (int, error) {
	if w.delay > 0 {
		time.Sleep(w.delay)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *slowSyncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestLiveBuildMonitorNonBlockingRace(t *testing.T) {
	sw := &slowSyncWriter{delay: 5 * time.Millisecond}
	mon := startLiveBuildMonitor(sw, 15*time.Millisecond)
	start := time.Now()
	for i := 0; i < 100; i++ {
		mon.Publish(LiveSnapshot{
			Elapsed:        time.Duration(i) * time.Millisecond,
			ActiveBuilds:   2,
			BuildsDone:     i,
			BuildsExpected: 100,
			DownloadBytes:  int64(i * 1024),
			CurrentDrv:     "demo-drv",
			CurrentPhase:   "buildPhase",
		})
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Errorf("Publish blocked on slow writer: took %v", elapsed)
	}
	time.Sleep(25 * time.Millisecond)
	mon.Stop()
	mon.Stop() // idempotent

	out := sw.String()
	if !strings.Contains(out, "[nixperf build]") {
		t.Errorf("expected live ANSI status output, got %q", out)
	}
	if !strings.HasSuffix(out, "\r\033[2K") {
		t.Errorf("expected Stop to clear ANSI line cleanly, got suffix %q", out)
	}
}

func TestLiveNixBuildInternalJSON(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix binary not found in PATH")
	}

	uniqueName := fmt.Sprintf("nixperf-buildprof-test-%d", time.Now().UnixNano())
	expr := fmt.Sprintf(`derivation {
		name = %q;
		system = builtins.currentSystem;
		builder = "/bin/sh";
		args = [ "-c" "echo '@nix { \"action\": \"setPhase\", \"phase\": \"buildPhase\" }' >&2; echo nixperf-live-ok; echo built > $out" ];
	}`, uniqueName)

	var liveBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	prof, err := Run(ctx, Options{
		Expr:       expr,
		Impure:     true,
		LiveWriter: &liveBuf,
		Timeout:    25 * time.Second,
	})
	if err != nil {
		t.Fatalf("live Run failed: %v", err)
	}
	if prof.ExitCode != 0 {
		t.Fatalf("live nix build exited %d; errors=%+v", prof.ExitCode, prof.Errors)
	}
	if prof.Source != "live" {
		t.Errorf("Source = %q, want live", prof.Source)
	}
	if prof.LocalBuildCount < 1 {
		t.Errorf("LocalBuildCount = %d, want >= 1", prof.LocalBuildCount)
	}
	if prof.EventCount == 0 {
		t.Errorf("EventCount = 0, want > 0")
	}
	if !prof.DAGLoaded {
		t.Errorf("expected DAGLoaded=true for live local derivation in /nix/store")
	}
	if prof.CriticalPathSource != "dag" || len(prof.CriticalPath) == 0 {
		t.Errorf("expected DAG critical path, got source=%q len=%d", prof.CriticalPathSource, len(prof.CriticalPath))
	}

	foundPhase := false
	for _, ph := range prof.PhaseBreakdown {
		if ph.Phase == "buildPhase" {
			foundPhase = true
		}
	}
	if !foundPhase {
		t.Errorf("expected buildPhase in live PhaseBreakdown, got %+v", prof.PhaseBreakdown)
	}

	// Verify Chrome trace & HTML render cleanly from live profile.
	traceStr, err := FormatChromeTrace(prof)
	if err != nil || !strings.Contains(traceStr, `"traceEvents"`) {
		t.Errorf("FormatChromeTrace on live profile failed: err=%v", err)
	}
	htmlStr := FormatHTML(prof)
	if !strings.Contains(htmlStr, uniqueName) {
		t.Errorf("FormatHTML missing live derivation name %q", uniqueName)
	}
}

func TestOfflineDeterminateRawLogWithoutTimestampsAndNilSafety(t *testing.T) {
	// Real Determinate Nix 2.35 shape without explicit timestamps on lines,
	// exercising nix.build.result startTime/stopTime + FileTransferAttempt status propagation.
	rawDet := strings.Join([]string{
		`@nix {"action":"start","id":1,"level":4,"name":"BuildInstallables","parent":0,"payload":{},"text":"","type":10113}`,
		`@nix {"action":"start","id":2,"level":6,"name":"QueryMissing","parent":0,"payload":{},"text":"querying info about missing paths","type":10113}`,
		`@nix {"action":"start","fields":["https://cache.nixos.org/abc.narinfo"],"id":3,"level":4,"parent":2,"text":"downloading","type":101}`,
		`@nix {"action":"start","id":4,"level":6,"name":"FileTransferAttempt","parent":3,"payload":{"url.full":"https://cache.nixos.org/abc.narinfo"},"text":"","type":10113}`,
		`@nix {"action":"result","id":4,"payload":{"http.response.body.size":128,"http.response.status_code":404},"type":10114}`,
		`@nix {"action":"stop","id":4}`,
		`@nix {"action":"stop","id":3}`,
		`@nix {"action":"stop","id":2}`,
		`@nix {"action":"start","id":5,"level":0,"parent":0,"text":"","type":102}`,
		`@nix {"action":"start","id":6,"level":0,"parent":5,"text":"","type":104}`,
		`@nix {"action":"start","fields":["/nix/store/00000000000000000000000000000010-det-demo.drv","",1,1],"id":7,"level":3,"parent":6,"text":"building","type":105}`,
		`@nix {"action":"result","id":7,"payload":{"nix.build.result":{"builtOutputs":{"out":{"outPath":"00000000000000000000000000000011-det-demo"}},"path":{"drvPath":"00000000000000000000000000000010-det-demo.drv"},"startTime":1700000000,"status":"Built","stopTime":1700000003,"success":true,"timesBuilt":1}},"type":10114}`,
		`@nix {"action":"stop","id":7}`,
		`@nix {"action":"stop","id":6}`,
		`@nix {"action":"stop","id":5}`,
		`@nix {"action":"stop","id":1}`,
	}, "\n")

	prof, err := AnalyzeLog([]byte(rawDet), nil)
	if err != nil {
		t.Fatalf("AnalyzeLog raw Determinate log failed: %v", err)
	}
	if prof.LocalBuildCount != 1 {
		t.Fatalf("LocalBuildCount = %d, want 1", prof.LocalBuildCount)
	}
	if math.Abs(prof.Derivations[0].DurationMs-3000.0) > 1.0 {
		t.Errorf("expected Determinate startTime/stopTime fallback = 3000ms, got %.2fms", prof.Derivations[0].DurationMs)
	}
	if prof.DownloadBytes != 128 {
		t.Errorf("DownloadBytes = %d, want 128", prof.DownloadBytes)
	}

	// Nil safety across all formatters & compare.
	if out := FormatLLM(nil); !strings.Contains(out, "No build profile data") {
		t.Errorf("FormatLLM(nil) unexpected: %q", out)
	}
	if out := FormatHTML(nil); !strings.Contains(out, "<!DOCTYPE html>") {
		t.Errorf("FormatHTML(nil) unexpected")
	}
	if out, err := FormatChromeTrace(nil); err != nil || !strings.Contains(out, `"traceEvents"`) {
		t.Errorf("FormatChromeTrace(nil) failed: err=%v", err)
	}
	if d := CompareBuilds(nil, nil); d == nil || d.Verdict != "unchanged" {
		t.Errorf("CompareBuilds(nil, nil) unexpected: %+v", d)
	}
	if out := FormatDiffLLM(nil); !strings.Contains(out, "No diff data") {
		t.Errorf("FormatDiffLLM(nil) unexpected: %q", out)
	}
}
