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
