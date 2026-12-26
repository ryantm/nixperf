package compare

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
)

func TestBuildDuelResultAndFormatters(t *testing.T) {
	nixRes := &profile.ProfileResult{
		Evaluator:     "nix",
		NixVersion:    "nix 2.35.6",
		ExitCode:      0,
		WallMs:        240.0,
		StdoutPreview: "[ 55 55 55 ]",
		StdoutHash:    "abcdef1234567890abcdef",
		Process:       profile.ProcessMetrics{PeakRSSBytes: 120 * 1024 * 1024},
		Derived: profile.DerivedStats{
			EvalCPUMs:    210.0,
			GCTimeMs:     45.0,
			GCCycles:     6,
			GCTotalBytes: 180 * 1024 * 1024,
		},
		NixStats: &profile.NixStats{
			NrThunks:        50000,
			NrFunctionCalls: 80000,
		},
		Anomalies: []profile.Anomaly{
			{Code: "RT003", Title: "High Boehm GC overhead"},
		},
	}

	ietsRes := &profile.ProfileResult{
		Evaluator:     "iets",
		NixVersion:    "iets 0.4.1",
		ExitCode:      0,
		WallMs:        60.0,
		StdoutPreview: "[ 55 55 55 ]",
		StdoutHash:    "abcdef1234567890abcdef",
		Process:       profile.ProcessMetrics{PeakRSSBytes: 80 * 1024 * 1024},
		Derived: profile.DerivedStats{
			EvalCPUMs:    55.0,
			GCTotalBytes: 40 * 1024 * 1024,
		},
		NixStats: &profile.NixStats{
			NrThunks:        1000,
			NrFunctionCalls: 80000,
		},
		IetsStats: &profile.IetsStats{
			Thunks:           1000,
			Calls:            80000,
			ArenaBytes:       40 * 1024 * 1024,
			ArenaMappedBytes: 128 * 1024 * 1024,
			CompileMs:        1.2,
			TopBuckets: []profile.IetsObjectBucket{
				{Kind: "env", Count: 80000, Bytes: 32 * 1024 * 1024},
			},
		},
	}

	duel := BuildDuelResult("test.nix", 3, nixRes, ietsRes)
	if !duel.OutputEquivalent {
		t.Fatalf("expected OutputEquivalent=true, got false (%s)", duel.OutputNote)
	}
	if duel.Winner != "iets" {
		t.Fatalf("expected winner=iets, got %q", duel.Winner)
	}
	if duel.SpeedupFactor < 3.99 || duel.SpeedupFactor > 4.01 {
		t.Fatalf("expected 4.0x speedup, got %.2f", duel.SpeedupFactor)
	}
	if duel.RSSDeltaMiB > -39.9 || duel.RSSDeltaMiB < -40.1 {
		t.Fatalf("expected RSS delta -40 MiB, got %.2f", duel.RSSDeltaMiB)
	}
	if duel.ThunkCallDiff.NixThunks != 50000 || duel.ThunkCallDiff.IetsThunks != 1000 {
		t.Fatalf("unexpected thunk diff: %+v", duel.ThunkCallDiff)
	}

	md := FormatDuelLLM(duel)
	for _, want := range []string{
		"iets 4.00x faster",
		"Output Equivalence",
		"PASS",
		"Boehm GC (`nix`) vs Bump Arena (`iets`)",
		"Top `iets` Arena Object Buckets",
		"Only on `nix`",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatDuelLLM missing %q:\n%s", want, md)
		}
	}

	js, err := FormatDuelJSON(duel)
	if err != nil {
		t.Fatalf("FormatDuelJSON error: %v", err)
	}
	var rt DuelResult
	if err := json.Unmarshal([]byte(js), &rt); err != nil || rt.Winner != "iets" || !rt.OutputEquivalent {
		t.Fatalf("FormatDuelJSON round-trip failed: err=%v rt=%+v", err, rt)
	}

	// Output mismatch detection
	ietsBad := *ietsRes
	ietsBad.StdoutHash = "999999999999"
	ietsBad.StdoutPreview = "[ 56 56 56 ]"
	badDuel := BuildDuelResult("test.nix", 1, nixRes, &ietsBad)
	if badDuel.OutputEquivalent || badDuel.Winner != "mismatch" {
		t.Fatalf("expected mismatch verdict on divergent stdout, got equiv=%v winner=%q", badDuel.OutputEquivalent, badDuel.Winner)
	}
	if badDuel.SpeedupFactor != 0 {
		t.Fatalf("expected SpeedupFactor=0 on stdout mismatch, got %.2f", badDuel.SpeedupFactor)
	}
}

func TestDuelCrossEvaluatorFrameCanonicalization(t *testing.T) {
	cases := []struct {
		in            string
		stripStoreTag bool
		want          string
	}{
		{
			in:            "«github:nixos/nixpkgs/ff8c166»/nixos/modules/system/activation/top-level.nix:64:22:checkAssertWarn",
			stripStoreTag: true,
			want:          "nixos/modules/system/activation/top-level.nix:64:22:checkAssertWarn",
		},
		{
			in:            "«git+https://github.com/org/repo?rev=abc»/lib/foo.nix:10:2:bar",
			stripStoreTag: true,
			want:          "lib/foo.nix:10:2:bar",
		},
		{
			in:            "«path:/home/user/nixfiles»/modules/pinto.nix:5:1:cfg",
			stripStoreTag: true,
			want:          "modules/pinto.nix:5:1:cfg",
		},
		{
			in:            "«flake:nixpkgs»/lib/modules.nix:1254:17:mergeDefinitions",
			stripStoreTag: true,
			want:          "lib/modules.nix:1254:17:mergeDefinitions",
		},
		{
			in:            "<source>/nixos/modules/system/activation/top-level.nix:64:22",
			stripStoreTag: true,
			want:          "nixos/modules/system/activation/top-level.nix:64:22",
		},
		{
			in:            "/nix/store/0123456789abcdefghijklmnopqrstuv-source/lib/modules.nix:1254:17:mergeDefinitions",
			stripStoreTag: true,
			want:          "lib/modules.nix:1254:17:mergeDefinitions",
		},
		{
			in:            "«nix-internal»/derivation-internal.nix:38:12:primop derivationStrict:nixos-system-home1",
			stripStoreTag: true,
			want:          "«derivation-internal»:primop derivationStrict",
		},
		{
			in:            "«derivation-internal»:36:12:«derivationStrict»",
			stripStoreTag: true,
			want:          "«derivation-internal»:primop derivationStrict",
		},
		{
			in:            "«none»:0",
			stripStoreTag: true,
			want:          "«none»",
		},
	}
	for _, tc := range cases {
		if got := CanonicalizeFrame(tc.in, tc.stripStoreTag); got != tc.want {
			t.Errorf("CanonicalizeFrame(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	nixRes := &profile.ProfileResult{
		Evaluator:  "nix",
		NixVersion: "nix 2.35.6",
		WallMs:     3800,
		StdoutHash: "samehash",
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 1000,
			TopInclusive: []profile.HotspotEntry{
				{Display: "«nix-internal»/derivation-internal.nix:38:12:primop derivationStrict:nixos-system-home1", InclPct: 84.2},
				{Display: "«github:nixos/nixpkgs/ff8c166»/nixos/modules/system/activation/top-level.nix:64:22:checkAssertWarn", InclPct: 84.2},
				{Display: "«github:nixos/nixpkgs/ff8c166»/lib/modules.nix:1254:17:mergeDefinitions", InclPct: 50.0},
			},
			Dominators: []profile.DominatorChokePoint{
				{Display: "«nix-internal»/derivation-internal.nix:38:12:primop derivationStrict:nixos-system-home1", RetainedPct: 84.2},
				{Display: "«github:nixos/nixpkgs/ff8c166»/lib/modules.nix:1254:17:mergeDefinitions", RetainedPct: 45.0},
			},
		},
	}
	ietsRes := &profile.ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		WallMs:     1750,
		StdoutHash: "samehash",
		IetsStats:  &profile.IetsStats{ArenaBytes: 500 * 1024 * 1024},
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 1000,
			TopInclusive: []profile.HotspotEntry{
				{Display: "«derivation-internal»:36:12:«derivationStrict»", InclPct: 82.8},
				{Display: "<source>/nixos/modules/system/activation/top-level.nix:64:22", InclPct: 82.7},
				{Display: "<source>/lib/modules.nix:1254:17:mergeDefinitions", InclPct: 12.0},
			},
			Dominators: []profile.DominatorChokePoint{
				{Display: "«derivation-internal»:36:12:«derivationStrict»", RetainedPct: 82.8},
				{Display: "<source>/lib/modules.nix:1254:17:mergeDefinitions", RetainedPct: 10.0},
			},
		},
	}

	duel := BuildDuelResult("home1", 3, nixRes, ietsRes)
	// derivationStrict (84.2% vs 82.8% = -1.4pp) and top-level.nix (84.2% vs 82.7% = -1.5pp)
	// must join cleanly (< 2.0pp) and NOT appear as 0% -> 84% synthetic noise!
	if len(duel.Comparison.HotspotChanges) != 1 {
		t.Fatalf("expected exactly 1 real hotspot shift (mergeDefinitions 50%%->12%%), got %+v", duel.Comparison.HotspotChanges)
	}
	h := duel.Comparison.HotspotChanges[0]
	if h.Display != "lib/modules.nix:1254:17:mergeDefinitions" || h.BeforePct != 50.0 || h.AfterPct != 12.0 {
		t.Fatalf("unexpected hotspot shift: %+v", h)
	}
	if len(duel.Comparison.DominatorChanges) != 1 {
		t.Fatalf("expected exactly 1 real dominator shift (mergeDefinitions 45%%->10%%), got %+v", duel.Comparison.DominatorChanges)
	}
	dom := duel.Comparison.DominatorChanges[0]
	if dom.Display != "lib/modules.nix:1254:17:mergeDefinitions" || dom.BeforePct != 45.0 || dom.AfterPct != 10.0 {
		t.Fatalf("unexpected dominator shift: %+v", dom)
	}
}

func TestDuelCapabilityGatedAnomalyDiffing(t *testing.T) {
	nixRes := &profile.ProfileResult{
		Evaluator:  "nix",
		NixVersion: "nix 2.35.6",
		WallMs:     1000,
		StdoutHash: "abc",
		Anomalies: []profile.Anomaly{
			{Code: "RT001", Title: "Quadratic attrset update"},
			{Code: "RT003", Title: "High Boehm GC overhead"},
			{Code: "RT005", Title: "High import count"},
			{Code: "RT008", Title: "High dynamic lookups"},
			{Code: "RT015", Title: "SymbolTable growth"},
			{Code: "RT017", Title: "Eval fetching", Evidence: "wall=1000 ms, user=950 ms, sys=50 ms, fetchPrimOps=8"},
			{Code: "RT021", Title: "High derivationStrict"},
			{Code: "RT026", Title: "NixOS merge amplification"},
		},
	}
	ietsRes := &profile.ProfileResult{
		Evaluator:  "iets",
		NixVersion: "iets 0.4.1",
		WallMs:     500,
		StdoutHash: "abc",
		IetsStats:  &profile.IetsStats{ArenaBytes: 200 * 1024 * 1024},
		Anomalies: []profile.Anomaly{
			{Code: "RT016", Title: "Spurious iets ratio", Evidence: "envs 10 MiB; 5000000 Nix calls vs 17000 primops (294.1x ratio)"},
		},
	}

	duel := BuildDuelResult("flake#home1", 1, nixRes, ietsRes)
	// Only RT003 (Boehm GC) should show as Only on nix; all primop-counter anomalies & spurious RT016 must be gated!
	if len(duel.Comparison.ResolvedAnomalies) != 1 || !strings.HasPrefix(duel.Comparison.ResolvedAnomalies[0], "RT003:") {
		t.Fatalf("expected only RT003 in ResolvedAnomalies, got %+v", duel.Comparison.ResolvedAnomalies)
	}
	if len(duel.Comparison.NewAnomalies) != 0 {
		t.Fatalf("expected 0 NewAnomalies (spurious RT016 gated), got %+v", duel.Comparison.NewAnomalies)
	}
	if duel.Comparison.SkippedIncomparableAnomalies < 7 {
		t.Fatalf("expected >= 7 skipped primop anomalies, got %d", duel.Comparison.SkippedIncomparableAnomalies)
	}
	md := FormatDuelLLM(duel)
	if !strings.Contains(md, "omitted from cross-evaluator diff") {
		t.Errorf("expected capability-gating note in FormatDuelLLM:\n%s", md)
	}
}

func TestDuelSafeErrorHandlingAndNoBogusSpeedup(t *testing.T) {
	nixFailed := &profile.ProfileResult{
		Evaluator:     "nix",
		NixVersion:    "nix 2.35.6",
		ExitCode:      1,
		WallMs:        12.0,
		StderrPreview: "error: unrecognised flag '--lint'",
		MultiRun: &profile.MultiRunStats{
			Runs: 3,
			IndividualRuns: []profile.RunSummary{
				{WallMs: 12}, {WallMs: 11}, {WallMs: 13},
			},
		},
	}
	ietsOK := &profile.ProfileResult{
		Evaluator:     "iets",
		NixVersion:    "iets 0.4.1",
		ExitCode:      0,
		WallMs:        65.0,
		StdoutHash:    "deadbeef",
		StdoutPreview: "42",
		IetsStats:     &profile.IetsStats{ArenaBytes: 10 * 1024 * 1024},
		MultiRun: &profile.MultiRunStats{
			Runs: 3,
			IndividualRuns: []profile.RunSummary{
				{WallMs: 65}, {WallMs: 64}, {WallMs: 66},
			},
		},
	}

	duel := BuildDuelResult("test.nix", 3, nixFailed, ietsOK)
	if !duel.EvalFailed || duel.OutputEquivalent {
		t.Fatalf("expected EvalFailed=true, OutputEquivalent=false; got %+v", duel)
	}
	if duel.Winner != "mismatch" {
		t.Fatalf("expected Winner=mismatch, got %q", duel.Winner)
	}
	if duel.SpeedupFactor != 0 || duel.WallStats != nil || duel.RSSStats != nil {
		t.Fatalf("expected no speedup/stats on evaluator failure, got speedup=%.2f wallStats=%v", duel.SpeedupFactor, duel.WallStats)
	}
	if duel.NixExitCode != 1 || !strings.Contains(duel.NixStderr, "unrecognised flag '--lint'") {
		t.Fatalf("expected nix stderr surfaced in DuelResult, got exit=%d stderr=%q", duel.NixExitCode, duel.NixStderr)
	}

	md := FormatDuelLLM(duel)
	if strings.Contains(md, "faster") || strings.Contains(md, "speedup)") {
		t.Errorf("FormatDuelLLM must NEVER claim speedup when evaluator fails:\n%s", md)
	}
	for _, want := range []string{"Evaluator Failure", "unrecognised flag '--lint'", "N/A (comparison invalid)"} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatDuelLLM missing %q:\n%s", want, md)
		}
	}

	// Both evaluators failing with same non-zero exit code must ALSO suppress speedup claims.
	ietsFailed := &profile.ProfileResult{
		Evaluator:     "iets",
		NixVersion:    "iets 0.4.1",
		ExitCode:      1,
		WallMs:        3.0,
		StderrPreview: "error: undefined variable 'nope'",
		IetsStats:     &profile.IetsStats{},
	}
	bothFail := BuildDuelResult("bad.nix", 1, nixFailed, ietsFailed)
	if !bothFail.EvalFailed || bothFail.OutputEquivalent || bothFail.SpeedupFactor != 0 || bothFail.Winner != "mismatch" && bothFail.Winner != "error" {
		t.Fatalf("expected EvalFailed and SpeedupFactor=0 when both fail, got %+v", bothFail)
	}
	mdBoth := FormatDuelLLM(bothFail)
	if strings.Contains(mdBoth, "faster") || strings.Contains(mdBoth, "speedup)") {
		t.Errorf("FormatDuelLLM must NEVER claim speedup when both evaluators fail:\n%s", mdBoth)
	}
}

func TestLiveDuelNixVsIets(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not in PATH")
	}

	expr := `let fib = n: if n <= 1 then n else fib (n - 1) + fib (n - 2); in { a = fib 18; b = builtins.genList (i: i * i) 20; }`
	duel, err := RunDuel(context.Background(), DuelOptions{
		Expr: expr,
		Runs: 2,
	})
	if err != nil {
		t.Fatalf("RunDuel failed: %v", err)
	}
	if !duel.OutputEquivalent {
		t.Fatalf("expected equivalent output between nix and iets, got: %s (nix=%q, iets=%q)",
			duel.OutputNote, duel.NixProfile.StdoutPreview, duel.IetsProfile.StdoutPreview)
	}
	if duel.SpeedupFactor <= 0 || duel.NixProfile.NixStats == nil || duel.IetsProfile.IetsStats == nil {
		t.Fatalf("incomplete duel telemetry: speedup=%.2f nixStats=%v ietsStats=%v",
			duel.SpeedupFactor, duel.NixProfile.NixStats != nil, duel.IetsProfile.IetsStats != nil)
	}
	t.Logf("Live Duel: winner=%s speedup=%.2fx nix=%.1fms iets=%.1fms equiv=%v",
		duel.Winner, duel.SpeedupFactor, duel.NixProfile.WallMs, duel.IetsProfile.WallMs, duel.OutputEquivalent)

	// Also verify --json output normalization equivalence
	jsonDuel, err := RunDuel(context.Background(), DuelOptions{
		Expr:         `{ x = 1 + 2; y = [ "a" "b" ]; }`,
		ExtraNixArgs: []string{"--json"},
		Runs:         1,
	})
	if err != nil {
		t.Fatalf("RunDuel --json failed: %v", err)
	}
	if !jsonDuel.OutputEquivalent {
		t.Fatalf("expected --json normalized equivalence, got: %s", jsonDuel.OutputNote)
	}
}
