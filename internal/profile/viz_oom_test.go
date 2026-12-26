package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFlamegraphFoldedStacksAndCap(t *testing.T) {
	var lines []string
	// Emit 550 distinct stacks to verify top-500 cap and descending sort.
	for i := 1; i <= 550; i++ {
		lines = append(lines, fmt.Sprintf("/repo/a.nix:1:1:root;/repo/b.nix:%d:1:fn%d %d", i, i, i))
	}
	// Add an ultra-deep recursive stack (300 frames) to verify depth capping.
	deepFrames := make([]string, 300)
	for i := range deepFrames {
		deepFrames[i] = fmt.Sprintf("/repo/rec.nix:%d:1:step", i+1)
	}
	lines = append(lines, strings.Join(deepFrames, ";")+" 9999")

	fg := ParseFlamegraph([]byte(strings.Join(lines, "\n")), "/repo", 99, 10)
	if len(fg.FoldedStacks) != maxFoldedStacks {
		t.Fatalf("expected FoldedStacks capped at %d, got %d", maxFoldedStacks, len(fg.FoldedStacks))
	}
	if fg.FoldedStacks[0].Samples != 9999 {
		t.Fatalf("expected highest-weight stack first (9999), got %d", fg.FoldedStacks[0].Samples)
	}
	if len(fg.FoldedStacks[0].Frames) != maxFoldedStackDepth {
		t.Fatalf("expected deep stack capped at %d frames, got %d", maxFoldedStackDepth, len(fg.FoldedStacks[0].Frames))
	}
	if fg.FoldedStacks[1].Samples != 550 {
		t.Fatalf("expected second stack weight 550, got %d", fg.FoldedStacks[1].Samples)
	}
	if fg.FoldedStacks[len(fg.FoldedStacks)-1].Samples != 52 {
		t.Fatalf("expected 500th stack weight 52, got %d", fg.FoldedStacks[len(fg.FoldedStacks)-1].Samples)
	}
}

func TestDetectNixOSModulesAttribution(t *testing.T) {
	folded := strings.Join([]string{
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:420:5:collectModules;/repo/hosts/laptop/default.nix:12:3 15",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/options.nix:120:5:mkOption;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/nixos/modules/services/web-servers/nginx/default.nix:40:5 10",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;/repo/hosts/laptop/default.nix:45:7 25",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/types.nix:600:5:check;/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-home-manager/home-manager/modules/programs/git.nix:80:3 20",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:1100:5:pushDownProperties;/repo/modules/desktop.nix:22:5:mkIf 12",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/fixed-points.nix:80:5:fix;/repo/hosts/laptop/default.nix:8:1 8",
		"/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:350:5:evalModules;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/pkgs/stdenv/generic/make-derivation.nix:200:5:mkDerivation;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/nixos/modules/services/web-servers/nginx/default.nix:150:9 10",
	}, "\n")

	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 15)
	res := &ProfileResult{
		Command:    []string{"nix", "eval", ".#nixosConfigurations.laptop.config.system.build.toplevel"},
		WorkDir:    "/repo",
		Flamegraph: fg,
	}

	nm := DetectNixOSModules(res, 15)
	if nm == nil || !nm.Detected {
		t.Fatalf("expected NixOSModules to be detected, got %+v", nm)
	}
	if !strings.Contains(nm.DetectionReason, "nixosConfigurations.") || !strings.Contains(nm.DetectionReason, "lib/modules.nix") {
		t.Errorf("unexpected DetectionReason: %q", nm.DetectionReason)
	}
	if nm.TotalModuleSamples != 100 || nm.ModuleSharePct < 99.9 {
		t.Errorf("expected 100 module samples (100%%), got %d (%.1f%%)", nm.TotalModuleSamples, nm.ModuleSharePct)
	}

	phaseMap := make(map[string]int64)
	for _, ph := range nm.PhaseBreakdown {
		phaseMap[ph.Phase] = ph.Samples
	}
	wantPhases := map[string]int64{
		"module_discovery": 15,
		"option_decls":     10,
		"config_merge":     25,
		"type_checking":    20,
		"mkif_pushdown":    12,
		"fixed_point":      8,
		"package_eval":     10,
	}
	for p, want := range wantPhases {
		if phaseMap[p] != want {
			t.Errorf("phase %q: want %d samples, got %d (full=%+v)", p, want, phaseMap[p], phaseMap)
		}
	}

	modMap := make(map[string]ModuleCost)
	for _, m := range nm.TopModules {
		modMap[m.Module] = m
	}
	if modMap["hosts/laptop/default.nix"].Samples != 48 {
		t.Errorf("expected hosts/laptop/default.nix=48 samples, got %+v", modMap["hosts/laptop/default.nix"])
	}
	if modMap["<nixpkgs>/nixos/modules/services/web-servers/nginx/default.nix"].Samples != 20 {
		t.Errorf("expected nginx module=20 samples, got %+v", modMap["<nixpkgs>/nixos/modules/services/web-servers/nginx/default.nix"])
	}
	if modMap["<home-manager>/home-manager/modules/programs/git.nix"].Samples != 20 {
		t.Errorf("expected git HM module=20 samples, got %+v", modMap["<home-manager>/home-manager/modules/programs/git.nix"])
	}
	if modMap["modules/desktop.nix"].Samples != 12 || modMap["modules/desktop.nix"].TopPhase != "mkif_pushdown" {
		t.Errorf("expected modules/desktop.nix=12 (mkif_pushdown), got %+v", modMap["modules/desktop.nix"])
	}
	if len(nm.MergeHotspots) == 0 {
		t.Errorf("expected non-empty MergeHotspots")
	}

	res.NixOSModules = nm
	md := FormatLLM(res)
	for _, tok := range []string{"NixOS / `evalModules`", "Phase Breakdown", "Most Expensive Modules", "hosts/laptop/default.nix", "mkif_pushdown"} {
		if !strings.Contains(md, tok) {
			t.Errorf("FormatLLM missing %q:\n%s", tok, md)
		}
	}
}

func TestDetectNixOSModulesNegative(t *testing.T) {
	folded := "/repo/math.nix:5:1:fib;/repo/math.nix:5:1:fib 50\n"
	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 10)
	res := &ProfileResult{
		Command:    []string{"nix", "eval", "--expr", "1 + 1"},
		WorkDir:    "/repo",
		Flamegraph: fg,
	}
	if nm := DetectNixOSModules(res, 10); nm != nil {
		t.Fatalf("expected nil NixOSModules for plain arithmetic eval, got %+v", nm)
	}
}

func TestLiveNixOSEvalModulesAutoDetect(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not on PATH")
	}
	libDir := "/home/ryantm/p/nixpkgs/lib"
	if _, err := os.Stat(filepath.Join(libDir, "modules.nix")); err != nil {
		t.Skip("/home/ryantm/p/nixpkgs/lib/modules.nix not available")
	}

	tmpDir := t.TempDir()
	userMod := filepath.Join(tmpDir, "my-service.nix")
	modSrc := `{ lib, ... }: {
  options.myService.items = lib.mkOption {
    type = lib.types.listOf lib.types.int;
    default = [];
  };
  config.myService.items = lib.mkIf true (builtins.genList (i: i * 2) 40);
}
`
	if err := os.WriteFile(userMod, []byte(modSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	expr := fmt.Sprintf(
		`let lib = import %s; in builtins.length (lib.evalModules { modules = [ %s ({ ... }: { config.myService.items = [ 100 200 ]; }) ]; }).config.myService.items`,
		libDir, userMod,
	)

	res, err := Run(context.Background(), Options{
		Expr:         expr,
		Impure:       true,
		WorkDir:      tmpDir,
		Freq:         0, // exact call sampling so fast eval gets full module attribution
		AutoResample: false,
	})
	if err != nil {
		t.Fatalf("live evalModules Run failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("live evalModules exited %d: %s", res.ExitCode, res.StderrPreview)
	}
	if res.Flamegraph == nil || len(res.Flamegraph.FoldedStacks) == 0 {
		t.Fatalf("expected non-empty FoldedStacks on live evalModules run")
	}
	if res.NixOSModules == nil || !res.NixOSModules.Detected {
		t.Fatalf("expected NixOSModules auto-detected on live lib.evalModules run, got %+v", res.NixOSModules)
	}
	if len(res.NixOSModules.PhaseBreakdown) == 0 {
		t.Errorf("expected non-empty PhaseBreakdown on live lib.evalModules run")
	}
	if len(res.NixOSModules.MergeHotspots) == 0 {
		t.Errorf("expected non-empty MergeHotspots on live lib.evalModules run")
	}
	t.Logf("Live evalModules detected: reason=%q share=%.1f%% phases=%d modules=%d",
		res.NixOSModules.DetectionReason, res.NixOSModules.ModuleSharePct,
		len(res.NixOSModules.PhaseBreakdown), len(res.NixOSModules.TopModules))

	htmlOut := FormatHTML(res)
	if !strings.Contains(htmlOut, "evalModules") || !strings.Contains(htmlOut, "Evaluation Phase Breakdown") {
		t.Errorf("expected NixOS module panel in HTML for live evalModules run")
	}
}

func TestMemTimelineParsingAndOOMDetection(t *testing.T) {
	statusSample := `Name:	nix
State:	R (running)
Tgid:	12345
VmPeak:	  412000 kB
VmSize:	  400000 kB
VmHWM:	  256000 kB
VmRSS:	  196608 kB
RssAnon:	  180000 kB
`
	rss, hwm, ok := parseProcStatusMemory([]byte(statusSample))
	if !ok {
		t.Fatalf("expected parseProcStatusMemory to succeed")
	}
	if rss != 196608*1024 || hwm != 256000*1024 {
		t.Fatalf("unexpected parsed values: rss=%d hwm=%d", rss, hwm)
	}

	if _, _, ok := parseProcStatusMemory([]byte("Name:\tnix\nState:\tS\n")); ok {
		t.Errorf("expected ok=false when no VmRSS/VmHWM lines present")
	}

	// Exit 137 -> OOMKilled
	oom, code := detectOOMKilled(context.Background(), 137, nil, "", nil, 100*1024*1024)
	if !oom || code != 137 {
		t.Errorf("expected exit 137 => oom=true, code=137; got oom=%v code=%d", oom, code)
	}

	// std::bad_alloc in stderr -> OOMKilled
	oom, _ = detectOOMKilled(context.Background(), 1, nil, "error: std::bad_alloc", nil, 50*1024*1024)
	if !oom {
		t.Errorf("expected std::bad_alloc => oom=true")
	}

	// Context timeout cancellation must NOT be misclassified as OOM even with exit 137
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	oom, _ = detectOOMKilled(cancelCtx, 137, nil, "", nil, 100*1024*1024)
	if oom {
		t.Errorf("expected cancelled context timeout NOT to be misclassified as OOM")
	}

	// Memory spike crash (SIGABRT 134 with 3x growth >= 512 MiB)
	spikeTL := []MemSample{
		{ElapsedMs: 10, RSSBytes: 128 * 1024 * 1024},
		{ElapsedMs: 50, RSSBytes: 380 * 1024 * 1024},
		{ElapsedMs: 100, RSSBytes: 640 * 1024 * 1024},
	}
	oom, _ = detectOOMKilled(context.Background(), 134, nil, "", spikeTL, 640*1024*1024)
	if !oom {
		t.Errorf("expected memory spike crash => oom=true")
	}

	// Normal exit 0 -> not OOM
	oom, _ = detectOOMKilled(context.Background(), 0, nil, "", spikeTL, 640*1024*1024)
	if oom {
		t.Errorf("expected exit 0 => oom=false")
	}
}

func TestLiveMemSamplerAndSIGKILLSurvival(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc/<pid>/status required")
	}

	// 1. Sample our own live process for ~70ms at 10ms intervals and verify race-free Stop() idempotency.
	start := time.Now()
	sampler := startMemSampler(os.Getpid(), start, 10*time.Millisecond)
	time.Sleep(65 * time.Millisecond)
	tl, peak := sampler.Stop()
	// Second Stop() must be safe and return same data.
	tl2, peak2 := sampler.Stop()

	if len(tl) < 2 {
		t.Fatalf("expected >= 2 live /proc RSS samples, got %d", len(tl))
	}
	if peak <= 0 || peak != peak2 || len(tl) != len(tl2) {
		t.Fatalf("unexpected peak/idempotent stop: peak=%d peak2=%d len1=%d len2=%d", peak, peak2, len(tl), len(tl2))
	}
	for i := 1; i < len(tl); i++ {
		if tl[i].ElapsedMs < tl[i-1].ElapsedMs {
			t.Errorf("non-monotonic elapsed_ms at index %d: %v < %v", i, tl[i].ElapsedMs, tl[i-1].ElapsedMs)
		}
		if tl[i].RSSBytes <= 0 {
			t.Errorf("expected positive RSSBytes at index %d, got %d", i, tl[i].RSSBytes)
		}
	}

	// 2. Spawn a child process, sample its RSS, then send SIGKILL to simulate an OOM kill.
	shPath, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not on PATH")
	}
	cmd := exec.Command(shPath, "-c", "sleep 2")
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child failed: %v", err)
	}
	cs := startMemSampler(cmd.Process.Pid, t0, 10*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	_ = cmd.Process.Kill()
	waitErr := cmd.Wait()
	childTL, childPeak := cs.Stop()

	ee, ok := waitErr.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected *exec.ExitError on SIGKILL, got %v", waitErr)
	}
	oom, normExit := detectOOMKilled(context.Background(), ee.ExitCode(), cmd.ProcessState, "", childTL, childPeak)
	if !oom || normExit != 137 {
		t.Fatalf("expected SIGKILL => oom=true, exit=137; got oom=%v exit=%d (rawExit=%d)", oom, normExit, ee.ExitCode())
	}
	if len(childTL) == 0 || childPeak <= 0 {
		t.Errorf("expected partial MemoryTimeline & peakRSS preserved on SIGKILL, got len=%d peak=%d", len(childTL), childPeak)
	}

	// Verify OOM diagnosis renders cleanly in FormatLLM.
	res := &ProfileResult{
		Evaluator:      "nix",
		NixVersion:     "nix 2.35",
		Command:        []string{"nix", "eval", ".#heavy"},
		ExitCode:       normExit,
		WallMs:         55.0,
		Process:        ProcessMetrics{PeakRSSBytes: childPeak},
		MemoryTimeline: childTL,
		OOMKilled:      oom,
	}
	md := FormatLLM(res)
	if !strings.Contains(md, "OOM KILLED") || !strings.Contains(md, "Partial telemetry preserved") {
		t.Errorf("expected OOM diagnosis in FormatLLM:\n%s", md)
	}
}

func TestFormatSpeedscopeSchema(t *testing.T) {
	if _, err := FormatSpeedscope(nil); err == nil {
		t.Fatalf("expected error for nil ProfileResult")
	}

	folded := "/repo/flake.nix:10:5:mkApp;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:42:3:foldl' 80\n" +
		"/repo/modules/foo.nix:25:9:buildSet;primop:listToAttrs 20\n"
	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 10)
	res := &ProfileResult{
		Evaluator:  "nix",
		WallMs:     120.0,
		Flamegraph: fg,
	}

	raw, err := FormatSpeedscope(res)
	if err != nil {
		t.Fatalf("FormatSpeedscope error: %v", err)
	}

	var doc struct {
		Schema             string `json:"$schema"`
		Version            string `json:"version"`
		ActiveProfileIndex int    `json:"activeProfileIndex"`
		Shared             struct {
			Frames []struct {
				Name string `json:"name"`
				File string `json:"file"`
				Line int    `json:"line"`
				Col  int    `json:"col"`
			} `json:"frames"`
		} `json:"shared"`
		Profiles []struct {
			Type       string  `json:"type"`
			Name       string  `json:"name"`
			Unit       string  `json:"unit"`
			StartValue int64   `json:"startValue"`
			EndValue   int64   `json:"endValue"`
			Samples    [][]int `json:"samples"`
			Weights    []int64 `json:"weights"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid Speedscope JSON: %v\n%s", err, raw)
	}
	if doc.Schema != "https://www.speedscope.app/file-format-schema.json" {
		t.Errorf("unexpected $schema: %q", doc.Schema)
	}
	if doc.Version != "0.0.1" {
		t.Errorf("expected version 0.0.1, got %q", doc.Version)
	}
	if len(doc.Profiles) != 1 {
		t.Fatalf("expected 1 profile, got %d", len(doc.Profiles))
	}
	p := doc.Profiles[0]
	if p.Type != "sampled" || p.Unit != "none" || p.StartValue != 0 || p.EndValue != 100 {
		t.Errorf("unexpected profile header: %+v", p)
	}
	if len(p.Samples) != 2 || len(p.Weights) != 2 {
		t.Fatalf("expected 2 samples & weights, got %d / %d", len(p.Samples), len(p.Weights))
	}
	if len(doc.Shared.Frames) != 4 {
		t.Errorf("expected 4 unique shared frames, got %d", len(doc.Shared.Frames))
	}
	for si, stack := range p.Samples {
		for _, fIdx := range stack {
			if fIdx < 0 || fIdx >= len(doc.Shared.Frames) {
				t.Errorf("sample %d frame index %d out of bounds [0, %d)", si, fIdx, len(doc.Shared.Frames))
			}
		}
	}

	// Empty flamegraph must still emit valid JSON with non-null arrays.
	emptyRaw, err := FormatSpeedscope(&ProfileResult{Evaluator: "nix"})
	if err != nil {
		t.Fatalf("FormatSpeedscope on empty result failed: %v", err)
	}
	if strings.Contains(emptyRaw, `"frames": null`) || strings.Contains(emptyRaw, `"samples": null`) || strings.Contains(emptyRaw, `"weights": null`) {
		t.Errorf("Speedscope JSON must emit [] rather than null:\n%s", emptyRaw)
	}
}

func TestFormatFirefoxProfilerSchema(t *testing.T) {
	if _, err := FormatFirefoxProfiler(nil); err == nil {
		t.Fatalf("expected error for nil ProfileResult")
	}

	folded := "/repo/flake.nix:10:5:mkApp;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/lists.nix:42:3:foldl' 80\n" +
		"/repo/flake.nix:10:5:mkApp;/repo/modules/foo.nix:25:9:buildSet 20\n"
	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 10)
	res := &ProfileResult{
		Evaluator:  "nix",
		WallMs:     200.0,
		Flamegraph: fg,
		MemoryTimeline: []MemSample{
			{ElapsedMs: 10, RSSBytes: 32 * 1024 * 1024},
			{ElapsedMs: 100, RSSBytes: 64 * 1024 * 1024},
		},
	}

	raw, err := FormatFirefoxProfiler(res)
	if err != nil {
		t.Fatalf("FormatFirefoxProfiler error: %v", err)
	}

	var doc ffProfile
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid Firefox Profiler JSON: %v\n%s", err, raw)
	}
	if doc.Meta.Version != 29 || len(doc.Meta.Categories) < 4 {
		t.Errorf("unexpected meta: %+v", doc.Meta)
	}
	if len(doc.Threads) != 1 {
		t.Fatalf("expected 1 thread, got %d", len(doc.Threads))
	}
	th := doc.Threads[0]
	if th.Samples.Length != 2 || len(th.Samples.Stack) != 2 || len(th.Samples.Time) != 2 || len(th.Samples.Weight) != 2 {
		t.Fatalf("samples table length mismatch: %+v", th.Samples)
	}
	if th.FuncTable.Length != len(th.FuncTable.Name) || th.FuncTable.Length != len(th.FuncTable.IsJS) || th.FuncTable.Length != 3 {
		t.Fatalf("funcTable inconsistent: %+v", th.FuncTable)
	}
	if th.FrameTable.Length != len(th.FrameTable.Func) || th.FrameTable.Length != 3 {
		t.Fatalf("frameTable inconsistent: %+v", th.FrameTable)
	}
	// Prefix-compressed stackTable: mkApp (0), mkApp->foldl' (1), mkApp->buildSet (2) => 3 entries!
	if th.StackTable.Length != 3 || len(th.StackTable.Frame) != 3 || len(th.StackTable.Prefix) != 3 {
		t.Fatalf("expected 3 prefix-compressed stack entries, got %+v", th.StackTable)
	}
	if th.StackTable.Prefix[0] != nil {
		t.Errorf("expected root stack entry prefix=nil, got %v", *th.StackTable.Prefix[0])
	}
	for i, sIdx := range th.Samples.Stack {
		if sIdx < 0 || sIdx >= th.StackTable.Length {
			t.Errorf("sample %d stack index %d out of bounds [0, %d)", i, sIdx, th.StackTable.Length)
		}
	}
	for i, nameIdx := range th.FuncTable.Name {
		if nameIdx < 0 || nameIdx >= len(th.StringArray) {
			t.Errorf("func %d name index %d out of bounds [0, %d)", i, nameIdx, len(th.StringArray))
		}
	}
	if len(doc.Counters) != 1 || doc.Counters[0].Name != "RSS" || doc.Counters[0].Samples.Length != 2 {
		t.Errorf("expected RSS memory counter in Firefox Profiler export, got %+v", doc.Counters)
	}
}

func TestFormatHTMLUpgrades(t *testing.T) {
	folded := strings.Join([]string{
		"/repo/hosts/prod/default.nix:10:1:config;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:900:5:mergeDefinitions;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/types.nix:600:5:check 60",
		"/repo/hosts/prod/default.nix:10:1:config;/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-nixpkgs/lib/modules.nix:1100:5:pushDownProperties;/repo/modules/net.nix:5:1:mkIf 40",
	}, "\n")
	fg := ParseFlamegraph([]byte(folded), "/repo", 99, 10)

	r := &ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		WorkDir:    "/repo",
		Command:    []string{"iets", "eval", ".#nixosConfigurations.prod.config.system.build.toplevel"},
		ExitCode:   137,
		OOMKilled:  true,
		WallMs:     450.0,
		Process:    ProcessMetrics{UserCPUMs: 400.0, SysCPUMs: 30.0, PeakRSSBytes: 512 * 1024 * 1024},
		MemoryTimeline: []MemSample{
			{ElapsedMs: 10, RSSBytes: 64 * 1024 * 1024},
			{ElapsedMs: 200, RSSBytes: 256 * 1024 * 1024},
			{ElapsedMs: 440, RSSBytes: 512 * 1024 * 1024},
		},
		Flamegraph: fg,
		IetsStats: &IetsStats{
			ArenaBytes:         128 * 1024 * 1024,
			ArenaMappedBytes:   256 * 1024 * 1024,
			ProfileMode:        "alloc",
			TotalStoreAddBytes: 15 * 1024 * 1024,
			StoreAdds: []IetsStoreAdd{
				{Event: "store-add", Kind: "tree", Size: 10 * 1024 * 1024, From: "/repo/assets/images", At: "flake.nix:14:5"},
				{Event: "store-add", Kind: "tree", Size: 4 * 1024 * 1024, From: "/repo/assets/fonts", At: "flake.nix:18:5"},
				{Event: "store-add", Kind: "flat", Size: 1 * 1024 * 1024, From: "/repo/src/app.nix", At: "src/app.nix:3:1"},
			},
		},
		CallTrace: &CallTraceSummary{
			TotalEvents: 10,
			IFDEvents: []string{
				"warning: import from derivation '/nix/store/xxx-gen.drv'",
			},
			TopByIncl: []CallSiteTiming{
				{Display: "flake.nix:22:3:readGenerated", Scope: "user", Calls: 2, TotalInclMs: 185.5, TotalSelfMs: 2.1, MaxInclMs: 120.0},
			},
		},
	}
	r.NixOSModules = DetectNixOSModules(r, 10)

	out := FormatHTML(r)
	for _, want := range []string{
		"<!DOCTYPE html>",
		"OOM KILLED",
		"OOM Kill Detected",
		"Live RSS Memory Timeline",
		`class="rss-sparkline"`,
		"<polyline",
		"Icicle Flamegraph",
		`id="icicleSvg"`,
		`id="resetZoomBtn"`,
		"Sandwich (Callers/Callees)",
		"SANDWICH_DATA",
		`id="sandwichList"`,
		`id="sandwichCallers"`,
		`id="sandwichCallees"`,
		"NixOS / <code>evalModules</code> Attribution",
		"Evaluation Phase Breakdown",
		"Most Expensive Modules",
		"IFD &amp; Store-Copy Blast-Radius Summary",
		"Store-Copy Blast Radius",
		"assets/",
		"Import-From-Derivation (IFD) Events",
		"flake.nix:22:3:readGenerated",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("upgraded FormatHTML missing expected token %q", want)
		}
	}
	if strings.Contains(out, "<script src=") || strings.Contains(out, "<link rel=\"stylesheet\"") {
		t.Errorf("upgraded FormatHTML must remain strictly zero-dependency")
	}
}
