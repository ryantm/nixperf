package profile

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdversarialFormatPprofEdgeCasesAndLiveValidation(t *testing.T) {
	// 1. Nil result returns error.
	if _, err := FormatPprof(nil); err == nil {
		t.Fatalf("expected error for nil ProfileResult")
	}

	// 2. Empty stacks (and zero/negative sample entries) must produce valid gzipped protobuf without panic.
	emptyCases := []*ProfileResult{
		{},
		{Evaluator: "nix", Flamegraph: &FlamegraphSummary{}},
		{
			Evaluator: "iets",
			IetsStats: &IetsStats{ArenaBytes: 0},
			Flamegraph: &FlamegraphSummary{
				TotalSamples: 0,
				FoldedStacks: []FoldedStackEntry{
					{Frames: nil, Samples: 10},
					{Frames: []string{}, Samples: 5},
					{Frames: []string{"a.nix:1:1:f"}, Samples: 0},
					{Frames: []string{"a.nix:1:1:f"}, Samples: -3},
				},
			},
		},
	}
	for i, res := range emptyCases {
		gzBytes, err := FormatPprof(res)
		if err != nil {
			t.Fatalf("empty case %d failed: %v", i, err)
		}
		gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
		if err != nil {
			t.Fatalf("empty case %d invalid gzip: %v", i, err)
		}
		raw, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || len(raw) == 0 {
			t.Fatalf("empty case %d empty/unreadable protobuf: err=%v len=%d", i, err, len(raw))
		}
	}

	// 3. Weird frame strings: colons, spaces, unicode, primop:, empty frame string.
	weirdRes := &ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		Timestamp:  "2026-12-25T18:00:00Z",
		WallMs:     123.4,
		IetsStats:  &IetsStats{ArenaBytes: 4 * 1024 * 1024},
		CallTrace: &CallTraceSummary{
			TopBySelf: []CallSiteTiming{{Display: "primop:foldl'", Calls: 10, TotalSelfMs: 12.3}},
		},
		Flamegraph: &FlamegraphSummary{
			Frequency:    99,
			TotalSamples: 100,
			FoldedStacks: []FoldedStackEntry{
				{
					Frames: []string{
						"dir with spaces/日本語/файл.nix:42:5:λ_calc",
						"a:b:c:d:e:f",
						":::",
						"primop:",
						"primop:foldl'",
					},
					Samples: 60,
				},
				{
					Frames: []string{
						"",
						"weird:10:2:fn with spaces",
						"primop:builtins.map",
					},
					Samples: 40,
				},
			},
		},
	}

	gzBytes, err := FormatPprof(weirdRes)
	if err != nil {
		t.Fatalf("FormatPprof(weird frames) failed: %v", err)
	}

	// Validate live with `go tool pprof -top` if `go` is available.
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not in PATH; skipping live go tool pprof check")
	}
	pprofPath := filepath.Join(t.TempDir(), "weird.pb.gz")
	if err := os.WriteFile(pprofPath, gzBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sampleIdx := range []string{"samples", "arena", "time"} {
		cmd := exec.Command(goBin, "tool", "pprof", "-top", "-sample_index="+sampleIdx, pprofPath)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go tool pprof -top -sample_index=%s failed on weird frames: %v\noutput:\n%s",
				sampleIdx, err, string(out))
		}
		if !strings.Contains(string(out), "primop:foldl'") {
			t.Fatalf("expected primop:foldl' in pprof output for %s:\n%s", sampleIdx, string(out))
		}
	}
}

func TestAdversarialCorrelateIetsDualNoNaNInfOrDivByZero(t *testing.T) {
	checkFinite := func(t *testing.T, name string, r *DualProfileResult) {
		t.Helper()
		if r == nil {
			t.Fatalf("%s: expected non-nil DualProfileResult", name)
		}
		for _, f := range r.Frames {
			for label, v := range map[string]float64{
				"TimePct":             f.TimePct,
				"TimeSelfPct":         f.TimeSelfPct,
				"AllocPct":            f.AllocPct,
				"AllocSelfPct":        f.AllocSelfPct,
				"AllocIntensityRatio": f.AllocIntensityRatio,
			} {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					t.Fatalf("%s: frame %q has non-finite %s=%v", name, f.Display, label, v)
				}
			}
		}
		// JSON marshaling fails on NaN/Inf, so FormatDualJSON also proves finiteness!
		if _, err := FormatDualJSON(r); err != nil {
			t.Fatalf("%s: FormatDualJSON failed: %v", name, err)
		}
		_ = FormatDualLLM(r)
	}

	// 1. Nil / nil, nil / empty, empty / nil.
	checkFinite(t, "nil_nil", CorrelateIetsDual(nil, nil, 0))
	checkFinite(t, "nil_empty", CorrelateIetsDual(nil, &ProfileResult{}, -5))
	checkFinite(t, "empty_nil", CorrelateIetsDual(&ProfileResult{}, nil, 10))
	if _, err := FormatDualJSON(nil); err == nil {
		t.Fatalf("expected FormatDualJSON(nil) to return error")
	}
	if out := FormatDualLLM(nil); !strings.Contains(out, "No data") {
		t.Fatalf("unexpected FormatDualLLM(nil): %q", out)
	}

	// 2. Zero-sample flamegraphs (div-by-zero test).
	zeroEval := &ProfileResult{
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 0,
			TopInclusive: []HotspotEntry{{Display: "zero.nix:1:1:f", InclSamples: 0, SelfSamples: 0}},
		},
	}
	zeroAlloc := &ProfileResult{
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 0,
			TopInclusive: []HotspotEntry{{Display: "zero.nix:1:1:f", InclSamples: 0, SelfSamples: 0}},
		},
	}
	rZero := CorrelateIetsDual(zeroEval, zeroAlloc, 10)
	checkFinite(t, "zero_samples", rZero)

	// 3. Completely disjoint frames (one side has 0% -> tests max(0.1, TimePct) denominator guard).
	disjEval := &ProfileResult{
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 100,
			FoldedStacks: []FoldedStackEntry{
				{Frames: []string{"cpu.nix:10:1:tightLoop"}, Samples: 100},
			},
		},
	}
	disjAlloc := &ProfileResult{
		IetsStats: &IetsStats{ArenaBytes: 8 * 1024 * 1024},
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 500,
			FoldedStacks: []FoldedStackEntry{
				{Frames: []string{"alloc.nix:20:1:bigMerge"}, Samples: 500},
			},
		},
	}
	rDisj := CorrelateIetsDual(disjEval, disjAlloc, 10)
	checkFinite(t, "disjoint_frames", rDisj)
	if len(rDisj.AllocHeavyBloat) != 1 || rDisj.AllocHeavyBloat[0].Display != "alloc.nix:20:1:bigMerge" {
		t.Fatalf("expected alloc.nix in AllocHeavyBloat, got %+v", rDisj.AllocHeavyBloat)
	}
	if len(rDisj.CPUTightLoops) != 1 || rDisj.CPUTightLoops[0].Display != "cpu.nix:10:1:tightLoop" {
		t.Fatalf("expected cpu.nix in CPUTightLoops, got %+v", rDisj.CPUTightLoops)
	}

	// 4. Negative sample metadata (corrupt/synthetic input) must never produce NaN/Inf.
	negEval := &ProfileResult{
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 10,
			TopInclusive: []HotspotEntry{{Display: "neg.nix:1:1:f", InclSamples: -5, SelfSamples: -2}},
		},
	}
	checkFinite(t, "negative_samples", CorrelateIetsDual(negEval, zeroAlloc, 5))
}

type failingWriter struct {
	calls atomic.Int64
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.calls.Add(1)
	return 0, errors.New("broken pipe")
}

type slowWriter struct {
	delay time.Duration
	calls atomic.Int64
	mu    sync.Mutex
	buf   bytes.Buffer
}

func (s *slowWriter) Write(p []byte) (int, error) {
	s.calls.Add(1)
	time.Sleep(s.delay)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func TestAdversarialLiveWriterFailingAndSlowUnderRace(t *testing.T) {
	// 1. Nil monitor safety.
	var nilMon *liveMonitor
	nilMon.Publish(time.Second, 1024, 2048, 1.5)
	nilMon.Stop()
	if m := startLiveMonitor(nil, 10*time.Millisecond); m != nil {
		t.Fatalf("expected nil monitor for nil writer")
	}

	// 2. Failing io.Writer (always returns error): must never panic or deadlock, and must stop cleanly.
	fw := &failingWriter{}
	fm := startLiveMonitor(fw, 5*time.Millisecond)
	for i := 0; i < 50; i++ {
		fm.Publish(time.Duration(i)*time.Millisecond, int64(i)*1024*1024, int64(i)*1024*1024, 10.0)
	}
	time.Sleep(25 * time.Millisecond)
	fm.Stop()
	// Repeated Stop and Publish after Stop must be race-free no-ops.
	fm.Stop()
	fm.Publish(time.Second, 1, 1, 0)
	if fw.calls.Load() == 0 {
		t.Fatalf("expected failingWriter to receive at least one write attempt")
	}

	// 3. Slow io.Writer under -race with concurrent publishers: prove non-blocking Publish + coalescing + clean Stop.
	sw := &slowWriter{delay: 40 * time.Millisecond}
	sm := startLiveMonitor(sw, 5*time.Millisecond)

	start := time.Now()
	var wg sync.WaitGroup
	const publishers = 4
	const perPub = 250
	wg.Add(publishers)
	for p := 0; p < publishers; p++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perPub; i++ {
				sm.Publish(
					time.Duration(i)*time.Millisecond,
					int64((id+1)*(i+1))*1024*1024,
					int64((id+1)*perPub)*1024*1024,
					float64(i),
				)
			}
		}(p)
	}
	wg.Wait()
	publishElapsed := time.Since(start)
	// 1000 Publish calls MUST NOT block on the 40ms/write slowWriter!
	if publishElapsed > 200*time.Millisecond {
		sm.Stop()
		t.Fatalf("Publish blocked on slow writer: 1000 calls took %v", publishElapsed)
	}

	// Concurrent Stop() calls must all return cleanly without panic or race.
	var stopWG sync.WaitGroup
	stopWG.Add(3)
	for i := 0; i < 3; i++ {
		go func() {
			defer stopWG.Done()
			sm.Stop()
		}()
	}
	stopWG.Wait()

	if sw.calls.Load() >= publishers*perPub {
		t.Fatalf("expected slow writer updates to coalesce, got %d writes for %d publishes", sw.calls.Load(), publishers*perPub)
	}
}

func TestAdversarialNixOSTopOptionsWeirdTruncatedUnreadablePaths(t *testing.T) {
	tmp := t.TempDir()

	// 1. Truncated / empty module file.
	emptyMod := filepath.Join(tmp, "empty.nix")
	if err := os.WriteFile(emptyMod, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Truncated malformed Nix file with unclosed braces/strings and long unicode line.
	truncMod := filepath.Join(tmp, "truncated.nix")
	truncSrc := "{ config, lib, ... }:\nlet\n  cfg = config.services.my-日本語-svc;\nin {\n  config = {\n    services.my-svc.enable = \"unclosed string " + strings.Repeat("🔥", 60)
	if err := os.WriteFile(truncMod, []byte(truncSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Directory path masquerading as a module file.
	dirMod := filepath.Join(tmp, "dir-as-module.nix")
	if err := os.MkdirAll(dirMod, 0o755); err != nil {
		t.Fatal(err)
	}

	// 4. Unreadable module file (chmod 0000 on non-root unix).
	unreadableMod := filepath.Join(tmp, "unreadable.nix")
	if err := os.WriteFile(unreadableMod, []byte("{ services.secret.enable = true; }\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		defer os.Chmod(unreadableMod, 0o644)
	}

	res := &ProfileResult{
		Command: []string{"nix", "eval", ".#nixosConfigurations.host.config.system.build.toplevel"},
		WorkDir: tmp,
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 500,
			TopInclusive: []HotspotEntry{
				{
					Display:     "missing-file.nix:999:1:eval",
					File:        filepath.Join(tmp, "does-not-exist.nix"),
					NormFile:    "missing-file.nix",
					Line:        999,
					Snippet:     "services.nginx.virtualHosts.\"example.com\".enable = true;",
					InclSamples: 120,
				},
			},
			FoldedStacks: []FoldedStackEntry{
				// Unreadable file + mergeDefinitions frame
				{
					Frames: []string{
						"<nixpkgs>/lib/modules.nix:350:5:mergeDefinitions",
						unreadableMod + ":1:1:config",
					},
					Samples: 100,
				},
				// Empty file with out-of-bounds line number
				{
					Frames: []string{
						"<nixpkgs>/lib/modules.nix:350:5:mergeDefinitions",
						emptyMod + ":99999:1:config",
					},
					Samples: 80,
				},
				// Directory path masquerading as module
				{
					Frames: []string{
						"<nixpkgs>/lib/modules.nix:350:5:mergeDefinitions",
						dirMod + ":1:1:config",
					},
					Samples: 70,
				},
				// Truncated malformed Nix file with unicode & unclosed string
				{
					Frames: []string{
						"<nixpkgs>/lib/modules.nix:350:5:mergeDefinitions",
						truncMod + ":6:5:config",
					},
					Samples: 90,
				},
				// Weird synthetic paths: «string», null byte, colons, missing file with snippet fallback
				{
					Frames: []string{
						"<nixpkgs>/lib/modules.nix:350:5:mergeDefinitions",
						"«string»:1:1:config",
						"bad\x00path.nix:10:1:services.badnull.enable",
						"missing-file.nix:999:1:eval",
					},
					Samples: 160,
				},
			},
		},
	}

	summary := DetectNixOSModules(res, 15)
	if summary == nil || !summary.Detected {
		t.Fatalf("expected NixOS modules to be detected, got %+v", summary)
	}
	if len(summary.TopOptions) == 0 {
		t.Fatalf("expected fallback option extraction to succeed on truncated/snippet paths")
	}
	for _, opt := range summary.TopOptions {
		if math.IsNaN(opt.Pct) || math.IsInf(opt.Pct, 0) || opt.Pct < 0 || opt.Pct > 100.0 {
			t.Fatalf("invalid OptionCost Pct=%v for %+v", opt.Pct, opt)
		}
		if opt.OptionPath == "" {
			t.Fatalf("empty OptionPath emitted: %+v", opt)
		}
	}
}
