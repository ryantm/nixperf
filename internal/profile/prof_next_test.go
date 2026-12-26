package profile

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFormatPprofLiveGoToolPprof(t *testing.T) {
	if _, err := FormatPprof(nil); err == nil {
		t.Fatalf("expected error for nil ProfileResult")
	}

	folded := strings.Join([]string{
		"/repo/flake.nix:12:5:buildAll;/repo/lib/eval.nix:42:9:mergeAttrs;primop:foldl' 120",
		"/repo/flake.nix:12:5:buildAll;/repo/lib/eval.nix:88:3:concatLists 60",
		"/repo/flake.nix:25:7:mkPkg;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:55:1:flatten 20",
	}, "\n")
	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 15)

	cases := []struct {
		name         string
		res          *ProfileResult
		sampleIndex  string
		wantInOutput []string
	}{
		{
			name: "plain_nix_samples",
			res: &ProfileResult{
				Evaluator:  "nix",
				NixVersion: "nix (Nix) 2.35",
				Timestamp:  "2026-12-26T00:00:00Z",
				WallMs:     250.5,
				Flamegraph: fg,
			},
			sampleIndex:  "samples",
			wantInOutput: []string{"primop:foldl'", "lib/eval.nix:concatLists", "flake.nix:buildAll"},
		},
		{
			name: "iets_with_arena_bytes",
			res: &ProfileResult{
				Evaluator:  "iets",
				NixVersion: "iets 0.4.1",
				Timestamp:  "2026-12-26T00:00:00Z",
				WallMs:     110.0,
				IetsStats: &IetsStats{
					ArenaBytes:  10 * 1024 * 1024,
					ProfileMode: "alloc",
				},
				Flamegraph: fg,
			},
			sampleIndex:  "arena",
			wantInOutput: []string{"primop:foldl'", "lib/eval.nix:concatLists", "arena"},
		},
		{
			name: "nix_with_calltrace_time",
			res: &ProfileResult{
				Evaluator:  "nix",
				NixVersion: "nix (Nix) 2.35",
				Timestamp:  "2026-12-26T00:00:00Z",
				WallMs:     500.0,
				CallTrace: &CallTraceSummary{
					TotalEvents: 400,
					TopBySelf: []CallSiteTiming{
						{Display: "lib/eval.nix:42:9:mergeAttrs", Calls: 100, TotalSelfMs: 300.0},
					},
				},
				Flamegraph: fg,
			},
			sampleIndex:  "time",
			wantInOutput: []string{"primop:foldl'", "lib/eval.nix:mergeAttrs", "time"},
		},
	}

	goBin, goErr := exec.LookPath("go")

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := FormatPprof(tc.res)
			if err != nil {
				t.Fatalf("FormatPprof failed: %v", err)
			}
			if len(raw) < 20 {
				t.Fatalf("pprof output unexpectedly short: %d bytes", len(raw))
			}

			// Verify valid gzip stream.
			gr, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("gzip.NewReader failed: %v", err)
			}
			pbBytes, err := io.ReadAll(gr)
			_ = gr.Close()
			if err != nil || len(pbBytes) == 0 {
				t.Fatalf("gunzip pprof payload failed: err=%v len=%d", err, len(pbBytes))
			}

			if goErr != nil {
				t.Skip("go binary not on PATH; skipping live `go tool pprof -top` verification")
			}

			pbPath := filepath.Join(t.TempDir(), tc.name+".pb.gz")
			if err := os.WriteFile(pbPath, raw, 0o644); err != nil {
				t.Fatalf("write pprof file: %v", err)
			}

			cmd := exec.Command(goBin, "tool", "pprof", "-top", "-sample_index="+tc.sampleIndex, pbPath)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("`go tool pprof -top` failed: %v\noutput:\n%s", err, string(out))
			}
			outStr := string(out)
			t.Logf("go tool pprof -top (-sample_index=%s):\n%s", tc.sampleIndex, outStr)
			for _, tok := range tc.wantInOutput {
				if !strings.Contains(outStr, tok) {
					t.Errorf("expected %q in `go tool pprof -top` output:\n%s", tok, outStr)
				}
			}
		})
	}
}

func TestCorrelateIetsDualClassification(t *testing.T) {
	evalFolded := strings.Join([]string{
		"/repo/work.nix:10:1:allocHeavy;/repo/work.nix:12:5:concatLoop 10",
		"/repo/work.nix:20:1:cpuHeavy;/repo/work.nix:22:5:spinLoop 70",
		"/repo/work.nix:30:1:balancedFn;/repo/work.nix:32:5:bothWork 20",
	}, "\n")
	allocFolded := strings.Join([]string{
		"/repo/work.nix:10:1:allocHeavy;/repo/work.nix:12:5:concatLoop 75000",
		"/repo/work.nix:20:1:cpuHeavy;/repo/work.nix:22:5:spinLoop 2000",
		"/repo/work.nix:30:1:balancedFn;/repo/work.nix:32:5:bothWork 20000",
		"/repo/work.nix:40:1:allocOnly 3000",
	}, "\n")

	evalRes := &ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		WallMs:     120.0,
		IetsStats:  &IetsStats{ArenaBytes: 5 * 1024 * 1024, ProfileMode: "eval"},
		Flamegraph: ParseFlamegraph([]byte(evalFolded), "/repo", 999, 15),
	}
	allocRes := &ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		WallMs:     130.0,
		IetsStats:  &IetsStats{ArenaBytes: 5 * 1024 * 1024, ProfileMode: "alloc"},
		Flamegraph: ParseFlamegraph([]byte(allocFolded), "/repo", 999, 15),
	}

	dual := CorrelateIetsDual(evalRes, allocRes, 15)
	if dual.TotalTimeSamples != 100 || dual.TotalAllocSamples != 100000 {
		t.Fatalf("unexpected totals: time=%d alloc=%d", dual.TotalTimeSamples, dual.TotalAllocSamples)
	}

	byDisp := make(map[string]DualFrameCorrelation)
	for _, f := range dual.Frames {
		byDisp[f.Display] = f
	}

	// allocHeavy: TimePct=10%, AllocPct=75%, Ratio=7.5 -> alloc-heavy-bloat
	ah, ok := byDisp["work.nix:10:1:allocHeavy"]
	if !ok {
		t.Fatalf("missing allocHeavy in joined frames: %+v", dual.Frames)
	}
	if ah.Classification != "alloc-heavy-bloat" {
		t.Errorf("allocHeavy classification = %q, want alloc-heavy-bloat (time=%.1f alloc=%.1f ratio=%.2f)",
			ah.Classification, ah.TimePct, ah.AllocPct, ah.AllocIntensityRatio)
	}
	if math.Abs(ah.AllocIntensityRatio-7.5) > 0.01 {
		t.Errorf("allocHeavy ratio = %.3f, want 7.5", ah.AllocIntensityRatio)
	}

	// cpuHeavy: TimePct=70%, AllocPct=2%, Ratio=2/70=0.0286 -> cpu-tight-loop
	ch, ok := byDisp["work.nix:20:1:cpuHeavy"]
	if !ok {
		t.Fatalf("missing cpuHeavy in joined frames")
	}
	if ch.Classification != "cpu-tight-loop" {
		t.Errorf("cpuHeavy classification = %q, want cpu-tight-loop (ratio=%.3f)", ch.Classification, ch.AllocIntensityRatio)
	}

	// balancedFn: TimePct=20%, AllocPct=20%, Ratio=1.0 -> balanced-hot
	bf, ok := byDisp["work.nix:30:1:balancedFn"]
	if !ok {
		t.Fatalf("missing balancedFn in joined frames")
	}
	if bf.Classification != "balanced-hot" {
		t.Errorf("balancedFn classification = %q, want balanced-hot (ratio=%.3f)", bf.Classification, bf.AllocIntensityRatio)
	}

	// allocOnly: TimePct=0%, AllocPct=3%, Ratio=3/0.1=30.0 -> alloc-heavy-bloat
	ao, ok := byDisp["work.nix:40:1:allocOnly"]
	if !ok {
		t.Fatalf("missing allocOnly in joined frames")
	}
	if math.Abs(ao.AllocIntensityRatio-30.0) > 0.01 || ao.Classification != "alloc-heavy-bloat" {
		t.Errorf("allocOnly unexpected: ratio=%.2f cls=%q", ao.AllocIntensityRatio, ao.Classification)
	}

	if len(dual.AllocHeavyBloat) == 0 || len(dual.CPUTightLoops) == 0 || len(dual.BalancedHot) == 0 {
		t.Errorf("expected non-empty category lists: bloat=%d cpu=%d balanced=%d",
			len(dual.AllocHeavyBloat), len(dual.CPUTightLoops), len(dual.BalancedHot))
	}

	md := FormatDualLLM(dual)
	for _, tok := range []string{"Time × Alloc", "alloc-heavy-bloat", "cpu-tight-loop", "balanced-hot", "work.nix:10:1:allocHeavy"} {
		if !strings.Contains(md, tok) {
			t.Errorf("FormatDualLLM missing %q:\n%s", tok, md)
		}
	}

	js, err := FormatDualJSON(dual)
	if err != nil {
		t.Fatalf("FormatDualJSON failed: %v", err)
	}
	var roundTrip DualProfileResult
	if err := json.Unmarshal([]byte(js), &roundTrip); err != nil {
		t.Fatalf("DualProfileResult JSON invalid: %v", err)
	}
	if len(roundTrip.Frames) != len(dual.Frames) {
		t.Errorf("JSON round-trip frame count mismatch: got %d want %d", len(roundTrip.Frames), len(dual.Frames))
	}
}

func TestRunIetsDualLive(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not on PATH")
	}

	tmpDir := t.TempDir()
	nixFile := filepath.Join(tmpDir, "dual_bench.nix")
	src := `let
  allocHeavy = n:
    let
      xs = builtins.genList (i: i) n;
    in builtins.length (builtins.foldl' (acc: x: acc ++ [ x ]) [] xs);
  cpuHeavy = n:
    let
      xs = builtins.genList (i: i) n;
    in builtins.foldl' (acc: x: acc + x * 3 - (x / 2)) 0 xs;
in allocHeavy 1500 + cpuHeavy 50000
`
	if err := os.WriteFile(nixFile, []byte(src), 0o644); err != nil {
		t.Fatalf("write dual_bench.nix: %v", err)
	}

	res, err := RunIetsDual(context.Background(), Options{
		File:    nixFile,
		WorkDir: tmpDir,
		Freq:    999,
		TopN:    15,
		Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunIetsDual failed: %v", err)
	}
	if res.EvalProfile == nil || res.AllocProfile == nil {
		t.Fatalf("expected both EvalProfile and AllocProfile to be populated")
	}
	if res.EvalProfile.ExitCode != 0 || res.AllocProfile.ExitCode != 0 {
		t.Fatalf("unexpected non-zero exit codes: eval=%d (%s) alloc=%d (%s)",
			res.EvalProfile.ExitCode, res.EvalProfile.StderrPreview,
			res.AllocProfile.ExitCode, res.AllocProfile.StderrPreview)
	}
	if res.TotalTimeSamples <= 0 || res.TotalAllocSamples <= 0 {
		t.Fatalf("expected positive time and alloc samples: time=%d alloc=%d", res.TotalTimeSamples, res.TotalAllocSamples)
	}
	if len(res.Frames) == 0 {
		t.Fatalf("expected joined dual frames to be non-empty")
	}

	foundJoined := false
	for _, f := range res.Frames {
		if f.TimePct > 0 && f.AllocPct > 0 {
			foundJoined = true
		}
		wantRatio := f.AllocPct / math.Max(0.1, f.TimePct)
		if math.Abs(f.AllocIntensityRatio-wantRatio) > 1e-6 {
			t.Errorf("frame %q ratio mismatch: got %.4f want %.4f", f.Display, f.AllocIntensityRatio, wantRatio)
		}
	}
	if !foundJoined {
		t.Errorf("expected at least one frame joined across both eval and alloc profiles: %+v", res.Frames)
	}

	md := FormatDualLLM(res)
	if !strings.Contains(md, "Unified Time × Alloc Matrix") {
		t.Errorf("unexpected FormatDualLLM output:\n%s", md)
	}
	if _, err := FormatDualJSON(res); err != nil {
		t.Fatalf("FormatDualJSON failed: %v", err)
	}
	t.Logf("Live RunIetsDual: %d joined frames (time=%d samples, alloc=%d samples, arena=%.2f MiB)",
		len(res.Frames), res.TotalTimeSamples, res.TotalAllocSamples, bytesToMiB(res.ArenaBytes))
}

func TestNixOSOptionPathAttribution(t *testing.T) {
	tmpDir := t.TempDir()
	modDir := filepath.Join(tmpDir, "modules")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatalf("mkdir modules: %v", err)
	}

	serviceMod := filepath.Join(modDir, "web.nix")
	serviceSrc := strings.Join([]string{
		"{ config, lib, pkgs, ... }:",                           // line 1
		"let cfg = config.services.foo; in {",                   // line 2
		"  options.services.foo.bar = lib.mkOption {",           // line 3
		"    type = lib.types.listOf lib.types.str;",            // line 4
		"    default = [];",                                     // line 5
		"  };",                                                  // line 6
		"  config = lib.mkIf cfg.enable {",                      // line 7
		"    environment.systemPackages = with pkgs; [",         // line 8
		"      hello",                                           // line 9
		"    ];",                                                // line 10
		"    systemd.services.my-daemon = {",                    // line 11
		"      description = \"My Daemon\";",                    // line 12
		"    };",                                                // line 13
		"    networking.firewall.allowedTCPPorts = [ 80 443 ];", // line 14
		"  };", // line 15
		"}",    // line 16
	}, "\n")
	if err := os.WriteFile(serviceMod, []byte(serviceSrc), 0o644); err != nil {
		t.Fatalf("write web.nix: %v", err)
	}

	folded := strings.Join([]string{
		fmt.Sprintf("/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;%s:9:7 45", serviceMod),
		fmt.Sprintf("/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;%s:4:5 30", serviceMod),
		fmt.Sprintf("/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;%s:12:7 15", serviceMod),
		fmt.Sprintf("/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;%s:7:12 10", serviceMod),
	}, "\n")

	fg := ParseFlamegraph([]byte(folded), tmpDir, 99, 15)
	res := &ProfileResult{
		Command:    []string{"nix", "eval", ".#nixosConfigurations.prod.config.system.build.toplevel"},
		WorkDir:    tmpDir,
		Flamegraph: fg,
		NixStats: &NixStats{
			Attributes: []NixAttrStat{
				{File: serviceMod, Line: 14, Column: 5, Count: 5000},
			},
		},
		Derived: DerivedStats{
			TopAttributes: []HotAttrLookup{
				{Display: "modules/web.nix:14:5", Scope: "user", Count: 5000},
			},
		},
	}

	nm := DetectNixOSModules(res, 15)
	if nm == nil || !nm.Detected {
		t.Fatalf("expected NixOSModules detection")
	}
	if len(nm.TopOptions) < 4 {
		t.Fatalf("expected at least 4 TopOptions, got %d: %+v", len(nm.TopOptions), nm.TopOptions)
	}

	optByPath := make(map[string]OptionCost)
	for _, opt := range nm.TopOptions {
		optByPath[opt.OptionPath] = opt
	}

	if o, ok := optByPath["environment.systemPackages"]; !ok || o.Samples != 45 {
		t.Errorf("expected environment.systemPackages=45 samples, got %+v (all=%+v)", o, nm.TopOptions)
	}
	if o, ok := optByPath["services.foo.bar"]; !ok || o.Samples != 30 {
		t.Errorf("expected services.foo.bar=30 samples (mkOption meta-attr stripped), got %+v", o)
	}
	if o, ok := optByPath["systemd.services.my-daemon.description"]; !ok || o.Samples != 15 {
		t.Errorf("expected systemd.services.my-daemon.description=15 samples, got %+v", o)
	}
	if o, ok := optByPath["services.foo.enable"]; !ok || o.Samples != 10 {
		t.Errorf("expected cfg.enable -> services.foo.enable=10 samples, got %+v", o)
	}
	if o, ok := optByPath["networking.firewall.allowedTCPPorts"]; !ok || o.Samples <= 0 {
		t.Errorf("expected Derived.TopAttributes option networking.firewall.allowedTCPPorts, got %+v (all=%+v)", o, nm.TopOptions)
	}

	// Verify ranking order (highest samples first).
	for i := 1; i < len(nm.TopOptions); i++ {
		if nm.TopOptions[i].Samples > nm.TopOptions[i-1].Samples {
			t.Errorf("TopOptions not sorted descending at index %d: %+v", i, nm.TopOptions)
		}
	}

	// Render in FormatLLM and FormatHTML.
	res.NixOSModules = nm
	md := FormatLLM(res)
	for _, tok := range []string{"Most Expensive NixOS Option Paths", "environment.systemPackages", "services.foo.bar", "systemd.services.my-daemon.description"} {
		if !strings.Contains(md, tok) {
			t.Errorf("FormatLLM missing %q:\n%s", tok, md)
		}
	}

	htmlOut := FormatHTML(res)
	for _, tok := range []string{"Most Expensive Option Paths", "environment.systemPackages", "services.foo.bar", "networking.firewall.allowedTCPPorts"} {
		if !strings.Contains(htmlOut, tok) {
			t.Errorf("FormatHTML missing %q", tok)
		}
	}
}

func TestNixOSOptionPathSnippetFallback(t *testing.T) {
	// Simulate a deserialized JSON profile where source files are no longer on disk,
	// so option paths must be extracted from HotspotEntry.Snippet.
	res := &ProfileResult{
		Command: []string{"nix", "eval", ".#nixosConfigurations.box.config.system.build.toplevel"},
		Flamegraph: &FlamegraphSummary{
			TotalSamples: 100,
			FoldedStacks: []FoldedStackEntry{
				{
					Frames:  []string{"<nixpkgs>/lib/modules.nix:900:5:mergeDefinitions", "hosts/box.nix:33:5"},
					Samples: 60,
				},
				{
					Frames:  []string{"<nixpkgs>/lib/modules.nix:900:5:mergeDefinitions", "hosts/box.nix:48:5"},
					Samples: 40,
				},
			},
			TopInclusive: []HotspotEntry{
				{Display: "hosts/box.nix:33:5", NormFile: "hosts/box.nix", Scope: "user", InclSamples: 60, Snippet: "config.services.nginx.virtualHosts = mkMerge [ ... ];"},
				{Display: "hosts/box.nix:48:5", NormFile: "hosts/box.nix", Scope: "user", InclSamples: 40, Snippet: "options.myApp.port = lib.mkOption { type = lib.types.port; };"},
			},
		},
	}

	nm := DetectNixOSModules(res, 10)
	if nm == nil || len(nm.TopOptions) != 2 {
		t.Fatalf("expected 2 snippet-derived TopOptions, got %+v", nm)
	}
	if nm.TopOptions[0].OptionPath != "services.nginx.virtualHosts" || nm.TopOptions[0].Samples != 60 {
		t.Errorf("unexpected top option 0: %+v", nm.TopOptions[0])
	}
	if nm.TopOptions[1].OptionPath != "myApp.port" || nm.TopOptions[1].Samples != 40 {
		t.Errorf("unexpected top option 1: %+v", nm.TopOptions[1])
	}
}

type syncBufWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	delay time.Duration
	count int
}

func (w *syncBufWriter) Write(p []byte) (int, error) {
	if w.delay > 0 {
		time.Sleep(w.delay)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.count++
	return w.buf.Write(p)
}

func (w *syncBufWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *syncBufWriter) Writes() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.count
}

func TestLiveWriterProgressAndNonBlockingRace(t *testing.T) {
	// 1. Verify ANSI formatting + clean clear on Stop().
	fast := &syncBufWriter{}
	m := startLiveMonitor(fast, 15*time.Millisecond)
	m.Publish(1200*time.Millisecond, int64(math.Round(142.3*1024*1024)), int64(148*1024*1024), 42.1)
	time.Sleep(25 * time.Millisecond)
	m.Publish(1300*time.Millisecond, int64(150.0*1024*1024), int64(150.0*1024*1024), 50.0)
	time.Sleep(25 * time.Millisecond)
	m.Stop()
	// Verify idempotent double Stop().
	m.Stop()

	out := fast.String()
	for _, tok := range []string{"\r[nixperf live] elapsed=", "RSS=", "MiB (peak ", "MiB/s) | OOM-watch: "} {
		if !strings.Contains(out, tok) {
			t.Errorf("live ANSI output missing %q: %q", tok, out)
		}
	}
	if !strings.HasSuffix(out, "\r\033[2K") {
		t.Errorf("expected live ANSI output to end with clean clear sequence \\r\\033[2K, got tail %q", out[max(0, len(out)-20):])
	}

	// 2. Verify non-blocking Publish under slow writer + concurrent publishers under -race.
	slow := &syncBufWriter{delay: 35 * time.Millisecond}
	mSlow := startLiveMonitor(slow, 10*time.Millisecond)
	start := time.Now()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				mSlow.Publish(time.Duration(i*10)*time.Millisecond, int64((100+i)*1024*1024), int64((150+id)*1024*1024), 12.5)
			}
		}(g)
	}
	wg.Wait()
	publishElapsed := time.Since(start)
	mSlow.Stop()

	if publishElapsed > 200*time.Millisecond {
		t.Errorf("expected 200 non-blocking publishes to finish far faster than slow writer (took %v)", publishElapsed)
	}
	if slow.Writes() >= 50 {
		t.Errorf("expected snapshot coalescing under slow writer, got %d writes for 200 publishes", slow.Writes())
	}

	// 3. Verify OOM-watch classification thresholds.
	const giB = int64(1024 * 1024 * 1024)
	if got := classifyOOMWatch(200*1024*1024, 200*1024*1024, 10.0, 16*giB); got != "OK" {
		t.Errorf("expected OK, got %q", got)
	}
	if got := classifyOOMWatch(9*giB, 9*giB, 10.0, 16*giB); got != "WARN" {
		t.Errorf("expected WARN at >50%% MemAvailable, got %q", got)
	}
	if got := classifyOOMWatch(14*giB, 14*giB, 10.0, 16*giB); got != "CRITICAL" {
		t.Errorf("expected CRITICAL at >80%% MemAvailable, got %q", got)
	}
}

func TestMemSamplerWithLiveWriterLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("live /proc/<pid>/status sampling requires Linux")
	}

	var buf syncBufWriter
	sampler := startMemSamplerWithLive(os.Getpid(), time.Now(), 10*time.Millisecond, &buf)
	time.Sleep(130 * time.Millisecond)
	timeline, peakRSS := sampler.Stop()

	if len(timeline) == 0 || peakRSS <= 0 {
		t.Fatalf("expected /proc/<pid>/status samples, got len=%d peakRSS=%d", len(timeline), peakRSS)
	}
	out := buf.String()
	if !strings.Contains(out, "[nixperf live]") || !strings.HasSuffix(out, "\r\033[2K") {
		t.Errorf("expected live progress emission and clean clear from memSampler, got %q", out)
	}
}
