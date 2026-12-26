package buildprof

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
)

func TestAdversarialParseLogMalformedAndWeirdInputs(t *testing.T) {
	t.Run("malformed_truncated_noise_interleaved", func(t *testing.T) {
		lines := []string{
			"plain stderr noise before anything",
			"@nix ",
			"@nix {",
			"@nix {not valid json",
			"@nix {\"action\":\"start\",\"id\":1,\"type\":105,\"fields\":[\"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-good-1.0.drv\",\"\",1,1]}",
			"random compiler warning: foo.c:42: unused variable",
			"@nix []",
			"@nix null",
			"@nix \"just a string\"",
			"@nix 12345",
			// Unknown activity and result codes
			"@nix {\"action\":\"start\",\"id\":2,\"type\":999999,\"fields\":[\"weird\",123,null,{\"a\":1}]}",
			"@nix {\"action\":\"result\",\"id\":2,\"type\":888888,\"fields\":[\"unknown-res\"]}",
			"@nix {\"action\":\"stop\",\"id\":2}",
			// Out-of-order stop before start
			"@nix {\"action\":\"stop\",\"id\":777}",
			// Orphan resSetPhase (never started ID)
			"@nix {\"action\":\"result\",\"id\":888,\"type\":104,\"fields\":[\"orphanPhase\"]}",
			// Orphan build log line & progress
			"@nix {\"action\":\"result\",\"id\":889,\"type\":101,\"fields\":[\"Running phase: buildPhase\"]}",
			"@nix {\"action\":\"result\",\"id\":890,\"type\":105,\"fields\":[5,10,1,0]}",
			// Unknown action
			"@nix {\"action\":\"futureAction\",\"id\":1,\"foo\":\"bar\"}",
			// Valid setPhase and stop for id 1
			"@nix {\"action\":\"result\",\"id\":1,\"type\":104,\"fields\":[\"buildPhase\"]}",
			"@nix {\"action\":\"stop\",\"id\":1}",
			// Duplicate stop for id 1
			"@nix {\"action\":\"stop\",\"id\":1}",
		}
		logBytes := []byte(strings.Join(lines, "\n") + "\n")
		prof, err := AnalyzeLog(logBytes, nil)
		if err != nil {
			t.Fatalf("AnalyzeLog failed on noisy/malformed log: %v", err)
		}
		if prof.LocalBuildCount != 1 {
			t.Fatalf("expected 1 valid local build, got %d", prof.LocalBuildCount)
		}
		if prof.Derivations[0].Name != "good-1.0" {
			t.Errorf("expected drv name good-1.0, got %q", prof.Derivations[0].Name)
		}
		if math.IsNaN(prof.WallTimeMs) || math.IsInf(prof.WallTimeMs, 0) {
			t.Errorf("non-finite WallTimeMs: %v", prof.WallTimeMs)
		}
	})

	t.Run("huge_valid_and_oversized_lines", func(t *testing.T) {
		// 512 KiB log line inside valid @nix result must parse cleanly without panic.
		bigPayload := strings.Repeat("A", 512*1024)
		logLine := fmt.Sprintf(
			"@nix {\"action\":\"start\",\"id\":1,\"type\":105,\"fields\":[\"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-biglog-1.0.drv\",\"\",1,1]}\n"+
				"@nix {\"action\":\"result\",\"id\":1,\"type\":101,\"fields\":[%q]}\n"+
				"@nix {\"action\":\"stop\",\"id\":1}\n",
			bigPayload,
		)
		trace, err := ParseLog([]byte(logLine))
		if err != nil {
			t.Fatalf("ParseLog failed on 512 KiB line: %v", err)
		}
		if len(trace.Derivations) != 1 || trace.Derivations[0].LogLineCount != 1 {
			t.Fatalf("unexpected trace for 512 KiB line: %+v", trace.Derivations)
		}

		// >4 MiB single line must return a clean scanner error (not panic or OOM).
		overLimit := []byte("@nix " + strings.Repeat("x", 5*1024*1024) + "\n")
		if _, err := ParseLog(overLimit); err == nil {
			t.Logf("note: ParseLog accepted 5 MiB line without error")
		}
	})

	t.Run("negative_zero_and_skewed_timestamps", func(t *testing.T) {
		lines := []string{
			`@nix {"action":"start","id":1,"type":105,"ts":0,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-zero-1.0.drv","",1,1]}`,
			`@nix {"action":"start","id":2,"type":105,"ts":-100,"fields":["/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-neg-1.0.drv","",1,1]}`,
			`@nix {"action":"stop","id":1,"ts":0}`,
			`@nix {"action":"stop","id":2,"ts":-50}`,
		}
		prof, err := AnalyzeLog([]byte(strings.Join(lines, "\n")+"\n"), nil)
		if err != nil {
			t.Fatalf("AnalyzeLog failed on zero/negative timestamps: %v", err)
		}
		for _, d := range prof.Derivations {
			if d.DurationMs < 0 || math.IsNaN(d.DurationMs) || math.IsInf(d.DurationMs, 0) {
				t.Errorf("invalid duration for %s: %v", d.Name, d.DurationMs)
			}
			if d.StartMs < 0 || d.EndMs < 0 {
				t.Errorf("negative start/end for %s: start=%v end=%v", d.Name, d.StartMs, d.EndMs)
			}
		}
		if prof.WallTimeMs < 0 || math.IsNaN(prof.WallTimeMs) || math.IsInf(prof.WallTimeMs, 0) {
			t.Errorf("invalid WallTimeMs: %v", prof.WallTimeMs)
		}
	})

	t.Run("nan_and_inf_string_timestamps", func(t *testing.T) {
		// Regression test: anyToTime() must reject "NaN"/"Inf"/"-Inf" string floats just like float64 timestamps.
		lines := []string{
			`@nix {"action":"start","id":1,"type":105,"ts":"NaN","fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nan-ts-1.0.drv","",1,1]}`,
			`@nix {"action":"stop","id":1,"ts":"1700000001"}`,
		}
		prof, err := AnalyzeLog([]byte(strings.Join(lines, "\n")+"\n"), nil)
		if err != nil {
			t.Fatalf("AnalyzeLog failed: %v", err)
		}
		// If "NaN" was parsed into time.Unix(MinInt64, ...), WallTimeMs overflows to ~9.22e12 ms (~292 years)!
		if prof.WallTimeMs > 1e9 || prof.WallTimeMs < 0 || math.IsNaN(prof.WallTimeMs) || math.IsInf(prof.WallTimeMs, 0) {
			t.Fatalf("string \"NaN\" timestamp corrupted WallTimeMs=%v (expected bounded non-overflowing duration)", prof.WallTimeMs)
		}
	})

	t.Run("duplicate_activity_ids", func(t *testing.T) {
		// Regression test: duplicate activity IDs must NOT emit duplicate DrvExecution entries
		// or double-count TotalBuildWorkMs.
		lines := []string{
			`1700000000.000 @nix {"action":"start","id":42,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-first-1.0.drv","",1,1]}`,
			`1700000001.000 @nix {"action":"stop","id":42}`,
			`1700000002.000 @nix {"action":"start","id":42,"type":105,"fields":["/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-second-1.0.drv","",1,1]}`,
			`1700000004.000 @nix {"action":"stop","id":42}`,
		}
		trace, err := ParseLog([]byte(strings.Join(lines, "\n") + "\n"))
		if err != nil {
			t.Fatalf("ParseLog failed: %v", err)
		}
		// Count how many times "second-1.0" appears: it must NOT appear twice!
		secondCount := 0
		for _, d := range trace.Derivations {
			if d.Name == "second-1.0" {
				secondCount++
			}
		}
		if secondCount > 1 {
			t.Fatalf("duplicate activity ID 42 caused second-1.0 to be emitted %d times (TotalBuildWorkMs=%.1f); derivations=%+v",
				secondCount, trace.TotalBuildWorkMs, trace.Derivations)
		}
	})

	t.Run("duplicate_activity_id_reused_across_types", func(t *testing.T) {
		// If an active ActBuild ID is overwritten by an ActFileTransfer with the same ID before stopping,
		// activeBuilds must not leak forever.
		p := NewEventStreamParser()
		t0 := time.Unix(1700000000, 0).UTC()
		_, _ = p.FeedLine(`@nix {"action":"start","id":99,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-a-1.0.drv","",1,1]}`, t0)
		_, _ = p.FeedLine(`@nix {"action":"start","id":99,"type":101,"fields":["https://cache.nixos.org/foo.nar"]}`, t0.Add(time.Second))
		_, _ = p.FeedLine(`@nix {"action":"stop","id":99}`, t0.Add(2*time.Second))
		snap := p.Snapshot(t0.Add(3 * time.Second))
		if snap.ActiveBuilds != 0 {
			t.Fatalf("reused activity ID leaked ActiveBuilds=%d after stop", snap.ActiveBuilds)
		}
	})
}

func TestAdversarialComputeCriticalPathCyclesAndMissingNodes(t *testing.T) {
	drvA := "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-a-1.0.drv"
	drvB := "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-b-1.0.drv"
	drvC := "/nix/store/cccccccccccccccccccccccccccccccc-c-1.0.drv"
	drvMissing := "/nix/store/dddddddddddddddddddddddddddddddd-missing-1.0.drv"

	// Cyclic DrvGraph: A -> B -> C -> A, plus self-loop A -> A, plus edge to missing node, plus nil node entry.
	g := &closure.DrvGraph{
		Nodes: map[string]*closure.Derivation{
			drvA: {
				Path:      drvA,
				Name:      "a-1.0",
				InputDrvs: map[string][]string{drvB: {"out"}, drvA: {"out"}, drvMissing: {"out"}},
			},
			drvB: {
				Path:      drvB,
				Name:      "b-1.0",
				InputDrvs: map[string][]string{drvC: {"out"}},
			},
			drvC: {
				Path:      drvC,
				Name:      "c-1.0",
				InputDrvs: map[string][]string{drvA: {"out"}},
			},
			"/nix/store/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee-nil-1.0.drv": nil,
		},
		Edges: []closure.DrvEdge{
			{From: drvA, To: drvB},
			{From: drvB, To: drvC},
			{From: drvC, To: drvA},
			{From: drvA, To: drvA},
			{From: drvA, To: drvMissing},
			{From: drvMissing, To: drvB},
		},
	}

	drvs := []DrvExecution{
		{DrvPath: drvA, Name: "a-1.0", Kind: "build", StartMs: 0, EndMs: 100, DurationMs: 100},
		{DrvPath: drvB, Name: "b-1.0", Kind: "build", StartMs: 100, EndMs: 300, DurationMs: 200},
		{DrvPath: drvC, Name: "c-1.0", Kind: "build", StartMs: 300, EndMs: 600, DurationMs: 300},
		{DrvPath: drvMissing, Name: "missing-1.0", Kind: "build", StartMs: 600, EndMs: 650, DurationMs: 50},
	}

	done := make(chan struct{})
	var nodes []CriticalNode
	var totalMs float64
	var src string
	go func() {
		defer close(done)
		nodes, totalMs, src = ComputeCriticalPath(drvs, g, 650)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ComputeCriticalPath hung on cyclic DrvGraph")
	}

	if src != "dag" {
		t.Errorf("expected dag critical path source, got %q", src)
	}
	if len(nodes) == 0 {
		t.Fatalf("expected non-empty critical path")
	}
	if math.IsNaN(totalMs) || math.IsInf(totalMs, 0) || totalMs <= 0 {
		t.Fatalf("invalid critical path totalMs: %v", totalMs)
	}
	for _, n := range nodes {
		for name, v := range map[string]float64{
			"DurationMs":          n.DurationMs,
			"CumulativeMs":        n.CumulativeMs,
			"ShareOfCriticalPct":  n.ShareOfCriticalPct,
			"ShareOfWallPct":      n.ShareOfWallPct,
			"WhatIfHalfSavedMs":   n.WhatIfHalfSavedMs,
			"WhatIfCachedSavedMs": n.WhatIfCachedSavedMs,
		} {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Errorf("node %s has non-finite %s=%v", n.Name, name, v)
			}
		}
	}

	// Timeline fallback with empty/nil/weird durations (0, negative) must also be NaN/Inf-free.
	weirdDrvs := []DrvExecution{
		{Name: "zero", Kind: "build", StartMs: 0, EndMs: 0, DurationMs: 0},
		{Name: "neg", Kind: "build", StartMs: 10, EndMs: 5, DurationMs: -5},
	}
	wNodes, wTotal, wSrc := ComputeCriticalPath(weirdDrvs, nil, 0)
	if wSrc != "timeline" {
		t.Errorf("expected timeline fallback, got %q", wSrc)
	}
	if math.IsNaN(wTotal) || math.IsInf(wTotal, 0) {
		t.Errorf("non-finite wTotal: %v", wTotal)
	}
	for _, n := range wNodes {
		if math.IsNaN(n.DurationMs) || math.IsInf(n.DurationMs, 0) ||
			math.IsNaN(n.ShareOfCriticalPct) || math.IsInf(n.ShareOfCriticalPct, 0) {
			t.Errorf("non-finite field in weird critical node: %+v", n)
		}
	}
}

type slowErrorWriter struct {
	delay  time.Duration
	err    error
	writes atomic.Int64
}

func (w *slowErrorWriter) Write(p []byte) (int, error) {
	w.writes.Add(1)
	if w.delay > 0 {
		time.Sleep(w.delay)
	}
	if w.err != nil {
		return 0, w.err
	}
	return len(p), nil
}

func TestAdversarialLiveBuildMonitorSlowAndErroringWriterRace(t *testing.T) {
	t.Run("erroring_writer_concurrent_publish_and_stop", func(t *testing.T) {
		w := &slowErrorWriter{err: errors.New("EPIPE: broken pipe")}
		mon := startLiveBuildMonitor(w, 5*time.Millisecond)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 200; i++ {
					mon.Publish(LiveSnapshot{
						Elapsed:        time.Duration(i) * time.Millisecond,
						ActiveBuilds:   id,
						BuildsDone:     i,
						BuildsExpected: 200,
						CurrentDrv:     fmt.Sprintf("drv-%d-%d", id, i),
						CurrentPhase:   "buildPhase",
					})
				}
			}(g)
		}
		wg.Wait()
		mon.Stop()
		// Double Stop and post-Stop Publish must be completely safe and non-blocking.
		mon.Stop()
		mon.Publish(LiveSnapshot{CurrentDrv: "after-stop"})
		if w.writes.Load() == 0 {
			t.Errorf("expected at least one write attempt")
		}
	})

	t.Run("slow_blocking_writer_never_stalls_publish", func(t *testing.T) {
		w := &slowErrorWriter{delay: 40 * time.Millisecond}
		mon := startLiveBuildMonitor(w, 5*time.Millisecond)

		start := time.Now()
		for i := 0; i < 500; i++ {
			mon.Publish(LiveSnapshot{
				Elapsed:      time.Duration(i) * time.Millisecond,
				ActiveBuilds: 4,
				CurrentDrv:   "slow-terminal-test",
			})
		}
		publishElapsed := time.Since(start)
		if publishElapsed > 25*time.Millisecond {
			t.Errorf("500 Publish() calls stalled for %v on slow writer (must be non-blocking)", publishElapsed)
		}

		stopDone := make(chan struct{})
		go func() {
			mon.Stop()
			close(stopDone)
		}()
		select {
		case <-stopDone:
		case <-time.After(2 * time.Second):
			t.Fatal("liveBuildMonitor.Stop() deadlocked on slow writer")
		}
	})
}

func TestAdversarialFormatHTMLXSSPrevention(t *testing.T) {
	xssScript := `<script>alert(1)</script>`
	xssBreakout := `</script><img src=x onerror=alert(2)>`
	xssAttr := `" onmouseover="alert(3)`
	xssSpecial := `&<>'"`
	xssJSURL := `javascript:alert(4)`

	p := &BuildProfile{
		SchemaVersion:      SchemaVersion,
		Timestamp:          xssScript,
		NixVersion:         xssBreakout,
		Command:            []string{"nix", "build", xssAttr, xssScript},
		Target:             xssScript + xssAttr,
		Source:             xssBreakout,
		ExitCode:           1,
		WallTimeMs:         1000,
		EvalTimeMs:         200,
		BuildPhaseWallMs:   800,
		CriticalPathMs:     800,
		CriticalPathSource: xssAttr,
		TotalDrvs:          1,
		LocalBuildCount:    1,
		FailedBuildCount:   1,
		CriticalPath: []CriticalNode{
			{
				DrvPath:       "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-" + xssScript + ".drv",
				Name:          xssScript + xssBreakout + xssAttr,
				Kind:          "build",
				DurationMs:    800,
				CumulativeMs:  800,
				DominantPhase: xssScript + xssSpecial,
			},
		},
		Derivations: []DrvExecution{
			{
				DrvPath:    "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-" + xssBreakout + ".drv",
				Name:       xssScript + xssBreakout + xssAttr + xssSpecial,
				Kind:       "build",
				Status:     "failed",
				StartMs:    200,
				EndMs:      1000,
				DurationMs: 800,
				Phases: []PhaseSpan{
					{Name: xssScript + xssBreakout, StartMs: 200, EndMs: 1000, DurationMs: 800},
				},
				Error: xssScript + xssAttr,
			},
		},
		PhaseBreakdown: []PhaseSummary{
			{
				Phase:      xssScript + xssBreakout,
				TotalMs:    800,
				SharePct:   100,
				Count:      1,
				MaxMs:      800,
				SlowestDrv: xssAttr + xssScript,
			},
		},
		Anomalies: []BuildAnomaly{
			{
				Code:       "BRT001" + xssAttr,
				Severity:   "high",
				Title:      xssScript + xssBreakout,
				Evidence:   xssAttr + xssSpecial,
				Suggestion: xssScript,
				DocsURL:    xssJSURL,
			},
		},
		Errors: []BuildError{
			{
				TimeMs:  900,
				DrvPath: xssScript,
				DrvName: xssBreakout,
				Message: xssScript + xssAttr + xssBreakout,
			},
		},
	}

	htmlOut := FormatHTML(p)

	// Zero unescaped XSS payloads allowed anywhere in HTML or embedded <script> JSON.
	for _, forbidden := range []string{
		`<script>alert(1)</script>`,
		`</script><img`,
		`<img src=x onerror=`,
		`" onmouseover="alert(3)`,
		`href="javascript:`,
	} {
		if strings.Contains(htmlOut, forbidden) {
			t.Errorf("FormatHTML leaked unescaped XSS payload %q", forbidden)
		}
	}

	// Verify there is only the single legitimate <script>...</script> block (no breakout).
	if cnt := strings.Count(strings.ToLower(htmlOut), "</script>"); cnt != 1 {
		t.Errorf("expected exactly 1 </script> closing tag (no script breakout), got %d", cnt)
	}
	if cnt := strings.Count(strings.ToLower(htmlOut), "<script>"); cnt != 1 {
		t.Errorf("expected exactly 1 <script> opening tag, got %d", cnt)
	}

	// Nil profile also renders safely with NoScript.
	nilHTML := FormatHTML(nil)
	if strings.Contains(strings.ToLower(nilHTML), "<script") {
		t.Errorf("expected NoScript on FormatHTML(nil)")
	}
}

func TestAdversarialChromeTraceAndCompareBuilds(t *testing.T) {
	t.Run("chrome_trace_empty_nil_weird_huge", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			prof *BuildProfile
		}{
			{"nil", nil},
			{"empty", &BuildProfile{}},
			{"weird_chars_and_zero_durations", &BuildProfile{
				Target:     "weird\x00\n\t\"\\target",
				WallTimeMs: 0,
				EvalTimeMs: 12.5,
				Derivations: []DrvExecution{
					{
						Name:       "drv\n\"quote\"\t\\slash\u2028\u2029",
						DrvPath:    "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-weird.drv",
						Kind:       "",
						Status:     "failed",
						StartMs:    -5,
						EndMs:      -1,
						DurationMs: 0,
						Phases: []PhaseSpan{
							{Name: "phase\"1", StartMs: -10, EndMs: 100, DurationMs: 110},
						},
					},
				},
				ConcurrencyTimeline: []ConcurrencySample{
					{TimeMs: 0, ActiveBuilds: 1, TotalActive: 1},
				},
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, err := FormatChromeTrace(tc.prof)
				if err != nil {
					t.Fatalf("FormatChromeTrace(%s) failed: %v", tc.name, err)
				}
				if !json.Valid([]byte(out)) {
					t.Fatalf("FormatChromeTrace(%s) emitted invalid JSON", tc.name)
				}
			})
		}

		// Huge trace with 2500 derivations must still be fast and valid JSON.
		big := &BuildProfile{WallTimeMs: 100000}
		big.Derivations = make([]DrvExecution, 2500)
		for i := range big.Derivations {
			big.Derivations[i] = DrvExecution{
				Name:       fmt.Sprintf("drv-%04d", i),
				Kind:       "build",
				Status:     "succeeded",
				StartMs:    float64(i * 10),
				EndMs:      float64(i*10 + 20),
				DurationMs: 20,
				Lane:       i % 8,
			}
		}
		out, err := FormatChromeTrace(big)
		if err != nil {
			t.Fatalf("FormatChromeTrace(huge) failed: %v", err)
		}
		if !json.Valid([]byte(out)) {
			t.Fatalf("FormatChromeTrace(huge) emitted invalid JSON")
		}
	})

	t.Run("compare_builds_nil_empty_disjoint_identical", func(t *testing.T) {
		// nil / nil
		dNil := CompareBuilds(nil, nil)
		if dNil == nil || dNil.Verdict != "unchanged" {
			t.Fatalf("CompareBuilds(nil, nil) = %+v, want unchanged", dNil)
		}
		// empty / empty
		dEmpty := CompareBuilds(&BuildProfile{}, &BuildProfile{})
		if dEmpty.Verdict != "unchanged" {
			t.Fatalf("CompareBuilds(empty, empty) = %s, want unchanged", dEmpty.Verdict)
		}

		pA := &BuildProfile{
			Target:          "a",
			WallTimeMs:      5000,
			EvalTimeMs:      500,
			CriticalPathMs:  3000,
			CacheHitRatePct: 25,
			LocalBuildCount: 3,
			CacheHitCount:   1,
			Derivations: []DrvExecution{
				{Name: "alpha", Kind: "build", DurationMs: 3000},
				{Name: "beta", Kind: "substitute", DurationMs: 200},
			},
			PhaseBreakdown: []PhaseSummary{{Phase: "buildPhase", TotalMs: 3000}},
			Anomalies:      []BuildAnomaly{{Code: "BRT001", Title: "Serial"}},
		}
		pB := &BuildProfile{
			Target:          "b",
			WallTimeMs:      2000,
			EvalTimeMs:      300,
			CriticalPathMs:  1000,
			CacheHitRatePct: 75,
			LocalBuildCount: 1,
			CacheHitCount:   3,
			Derivations: []DrvExecution{
				{Name: "gamma", Kind: "build", DurationMs: 1000},
			},
			PhaseBreakdown: []PhaseSummary{{Phase: "configurePhase", TotalMs: 400}},
			Anomalies:      []BuildAnomaly{{Code: "BRT005", Title: "Eval"}},
		}

		// Identical
		dSame := CompareBuilds(pA, pA)
		if dSame.Verdict != "unchanged" || dSame.WallTimeDeltaMs != 0 || dSame.CriticalPathDeltaMs != 0 {
			t.Errorf("CompareBuilds(pA, pA) should be unchanged with 0 deltas: %+v", dSame)
		}

		// Disjoint
		dDisjoint := CompareBuilds(pA, pB)
		if dDisjoint.Verdict != "improved" {
			t.Errorf("expected improved verdict for pA->pB, got %q", dDisjoint.Verdict)
		}
		if len(dDisjoint.NewlyRebuilt) != 1 || dDisjoint.NewlyRebuilt[0].Name != "gamma" {
			t.Errorf("expected gamma in NewlyRebuilt, got %+v", dDisjoint.NewlyRebuilt)
		}
		if len(dDisjoint.NewAnomalies) != 1 || dDisjoint.NewAnomalies[0].Code != "BRT005" {
			t.Errorf("expected BRT005 in NewAnomalies, got %+v", dDisjoint.NewAnomalies)
		}
		if len(dDisjoint.ResolvedAnomalies) != 1 || dDisjoint.ResolvedAnomalies[0].Code != "BRT001" {
			t.Errorf("expected BRT001 in ResolvedAnomalies, got %+v", dDisjoint.ResolvedAnomalies)
		}

		// Asymmetric nil
		dNilA := CompareBuilds(nil, pA)
		dANil := CompareBuilds(pA, nil)
		if dNilA == nil || dANil == nil {
			t.Fatalf("asymmetric nil CompareBuilds returned nil")
		}
		if FormatDiffLLM(nil) == "" || FormatDiffLLM(dDisjoint) == "" {
			t.Errorf("FormatDiffLLM returned empty string")
		}
		if js, err := FormatDiffJSON(dDisjoint); err != nil || !json.Valid([]byte(js)) {
			t.Errorf("FormatDiffJSON invalid: err=%v", err)
		}
	})
}
