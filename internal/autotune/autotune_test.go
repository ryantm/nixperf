package autotune

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/profile"
)

func TestScoreCandidateUnit(t *testing.T) {
	base := &profile.ProfileResult{
		WallMs: 100.0,
		Derived: profile.DerivedStats{
			GCTotalBytes: 10_000_000,
		},
		NixStats: &profile.NixStats{
			NrFunctionCalls: 5000,
			NrThunks:        20000,
		},
	}

	// 1. Clear improvement across deterministic metrics & wall time.
	better := &profile.ProfileResult{
		WallMs: 60.0,
		Derived: profile.DerivedStats{
			GCTotalBytes: 4_000_000,
		},
		NixStats: &profile.NixStats{
			NrFunctionCalls: 1500,
			NrThunks:        8000,
		},
	}
	compBetter := compare.Compare(base, better, compare.Thresholds{})
	score, improved, regressed, d := scoreCandidate(base, better, compBetter)
	if !improved || regressed || score <= 0 {
		t.Fatalf("expected strict improvement, got score=%.2f improved=%v regressed=%v deltas=%+v", score, improved, regressed, d)
	}
	if d.allocDeltaPct >= -50.0 {
		t.Errorf("expected -60%% alloc delta, got %.1f%%", d.allocDeltaPct)
	}

	// 2. Massive deterministic allocation reduction with tiny +3% wall jitter must still count as improved.
	noisyWin := &profile.ProfileResult{
		WallMs: 103.0,
		Derived: profile.DerivedStats{
			GCTotalBytes: 5_000_000,
		},
		NixStats: &profile.NixStats{
			NrFunctionCalls: 2500,
			NrThunks:        10000,
		},
	}
	score, improved, regressed, _ = scoreCandidate(base, noisyWin, compare.Compare(base, noisyWin, compare.Thresholds{}))
	if !improved || regressed || score <= 0 {
		t.Fatalf("expected deterministic win despite minor wall jitter, got score=%.2f improved=%v regressed=%v", score, improved, regressed)
	}

	// 3. Regression must be flagged and not accepted.
	worse := &profile.ProfileResult{
		WallMs: 130.0,
		Derived: profile.DerivedStats{
			GCTotalBytes: 14_000_000,
		},
		NixStats: &profile.NixStats{
			NrFunctionCalls: 7000,
			NrThunks:        25000,
		},
	}
	score, improved, regressed, _ = scoreCandidate(base, worse, compare.Compare(base, worse, compare.Thresholds{}))
	if improved || !regressed || score >= 0 {
		t.Fatalf("expected regression, got score=%.2f improved=%v regressed=%v", score, improved, regressed)
	}

	// 4. Identical metrics -> neither improved nor regressed.
	same := *base
	score, improved, regressed, _ = scoreCandidate(base, &same, compare.Compare(base, &same, compare.Thresholds{}))
	if improved || regressed || score != 0 {
		t.Fatalf("expected neutral result for identical metrics, got score=%.2f improved=%v regressed=%v", score, improved, regressed)
	}
}

func TestFormatLLMAndJSON(t *testing.T) {
	base := &profile.ProfileResult{
		ExitCode:      0,
		WallMs:        120.0,
		StdoutHash:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		StdoutPreview: "{ count = 2400; }",
		Derived:       profile.DerivedStats{GCTotalBytes: 20_000_000},
		NixStats:      &profile.NixStats{NrFunctionCalls: 4000, NrThunks: 12000},
	}
	cand := &profile.ProfileResult{
		ExitCode:      0,
		WallMs:        65.0,
		StdoutHash:    base.StdoutHash,
		StdoutPreview: "{ count = 2400; }",
		Derived:       profile.DerivedStats{GCTotalBytes: 8_000_000},
		NixStats:      &profile.NixStats{NrFunctionCalls: 1200, NrThunks: 4500},
	}
	comp := compare.Compare(base, cand, compare.Thresholds{})

	winner := CandidateResult{
		Name:           "combined",
		Strategy:       "combined",
		Description:    "Combined lint-safe + E-Graph superopt",
		Rules:          []string{"PERF006", "PERF008"},
		Status:         "selected",
		ParityPassed:   true,
		ExitCode:       0,
		BaselineHash:   base.StdoutHash,
		CandidateHash:  cand.StdoutHash,
		Score:          55.0,
		WallDeltaPct:   -45.8,
		AllocDeltaPct:  -60.0,
		CallsDeltaPct:  -70.0,
		ThunksDeltaPct: -62.5,
		Diff:           "--- a/foo.nix\n+++ b/foo.nix\n@@ -1,1 +1,1 @@\n-old\n+new\n",
		Profile:        cand,
		Comparison:     comp,
	}
	broken := CandidateResult{
		Name:           "broken-sim",
		Strategy:       "custom",
		Status:         "rejected_parity",
		ParityPassed:   false,
		ExitCode:       0,
		BaselineHash:   base.StdoutHash,
		CandidateHash:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		RejectedReason: "stdout hash mismatch (baseline=aaaaaaaaaaaa, candidate=bbbbbbbbbbbb)",
	}
	rep := &Report{
		SchemaVersion: "1",
		TargetFile:    "foo.nix",
		EvalTarget:    "foo.nix",
		Evaluator:     "nix",
		CostTarget:    "nix",
		DryRun:        true,
		Baseline:      base,
		Candidates:    []CandidateResult{winner, broken},
		Winner:        &winner,
		DurationMs:    420.5,
	}

	md := FormatLLM(rep)
	for _, want := range []string{
		"Candidate Patch Tournament",
		"Rejected Candidates (Differential Parity Oracle)",
		"Differential Parity Proof",
		"EXACT MATCH",
		"Before / After Performance Table",
		"Unified Diff",
		"```diff",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("FormatLLM missing %q:\n%s", want, md)
		}
	}

	rawJSON, err := FormatJSON(rep)
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal([]byte(rawJSON), &decoded); err != nil {
		t.Fatalf("FormatJSON output invalid JSON: %v", err)
	}
	if decoded.Winner == nil || decoded.Winner.Name != "combined" {
		t.Fatalf("decoded JSON missing winner: %+v", decoded.Winner)
	}
}

func TestAutotunePathologicalNixLive(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	srcPath := filepath.Join("..", "..", "testdata", "pathological.nix")
	origBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read testdata/pathological.nix: %v", err)
	}

	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "pathological.nix")
	if err := os.WriteFile(targetFile, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Create two simulated broken patches:
	// 1. Semantic mismatch (evaluates cleanly with exit 0, but wrong result!)
	wrongSemantic := strings.Replace(string(origBytes), "matched = builtins.length foundKeys;", "matched = 999999;", 1)
	if wrongSemantic == string(origBytes) {
		t.Fatal("failed to craft semantic mismatch patch")
	}
	// 2. Syntax error (non-zero exit code!)
	brokenSyntax := []byte("let x = ; in x")

	ctx := context.Background()

	// Phase 1: DryRun with simulated broken patches -> must reject broken patches, select verified winner, NOT modify targetFile.
	rep, err := Run(ctx, Options{
		TargetFile:    targetFile,
		Evaluator:     "nix",
		Target:        "nix",
		Strict:        true,
		Apply:         true, // overridden by DryRun: true
		DryRun:        true,
		MaxCandidates: 10,
		ExtraCandidates: []PatchSpec{
			{
				Name:        "sim-wrong-output",
				Strategy:    "custom",
				Description: "Simulated broken patch producing wrong semantic output",
				Source:      []byte(wrongSemantic),
			},
			{
				Name:        "sim-syntax-error",
				Strategy:    "custom",
				Description: "Simulated broken patch with syntax error",
				Source:      brokenSyntax,
			},
		},
	})
	if err != nil {
		t.Fatalf("autotune.Run (dry-run) failed: %v", err)
	}
	if rep.Applied {
		t.Errorf("expected Applied=false when DryRun=true")
	}
	if rep.Baseline == nil || rep.Baseline.StdoutHash == "" {
		t.Fatalf("expected baseline with non-empty StdoutHash, got %+v", rep.Baseline)
	}

	// Verify targetFile was NOT modified during DryRun!
	afterDryBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterDryBytes) != string(origBytes) {
		t.Fatalf("targetFile was modified despite DryRun=true!")
	}

	// Verify both simulated broken patches were strictly rejected by the parity oracle.
	foundWrong := false
	foundSyntax := false
	for _, c := range rep.Candidates {
		switch c.Name {
		case "sim-wrong-output":
			foundWrong = true
			if c.ParityPassed || c.Status != "rejected_parity" {
				t.Errorf("expected sim-wrong-output to be rejected_parity, got parity=%v status=%q reason=%q",
					c.ParityPassed, c.Status, c.RejectedReason)
			}
		case "sim-syntax-error":
			foundSyntax = true
			if c.ParityPassed || c.Status != "rejected_error" {
				t.Errorf("expected sim-syntax-error to be rejected_error, got parity=%v status=%q reason=%q",
					c.ParityPassed, c.Status, c.RejectedReason)
			}
		}
	}
	if !foundWrong || !foundSyntax {
		t.Fatalf("expected both simulated broken candidates in report, foundWrong=%v foundSyntax=%v", foundWrong, foundSyntax)
	}

	// Verify autotune discovered a winning, parity-verified optimization that strictly reduces work!
	if rep.Winner == nil {
		t.Fatalf("expected autotune to find a verified winner on pathological.nix; report:\n%s", FormatLLM(rep))
	}
	if !rep.Winner.ParityPassed || rep.Winner.CandidateHash != rep.Baseline.StdoutHash {
		t.Fatalf("winner failed parity invariant: %+v", rep.Winner)
	}
	if rep.Winner.AllocDeltaPct >= 0 && rep.Winner.CallsDeltaPct >= 0 && rep.Winner.ThunksDeltaPct >= 0 {
		t.Errorf("expected winner to reduce allocations/calls/thunks, got alloc=%.1f%% calls=%.1f%% thunks=%.1f%%",
			rep.Winner.AllocDeltaPct, rep.Winner.CallsDeltaPct, rep.Winner.ThunksDeltaPct)
	}
	if rep.Winner.Diff == "" {
		t.Errorf("expected non-empty unified diff for winner")
	}

	md := FormatLLM(rep)
	t.Logf("Autotune Nix LLM Report:\n%s", md)

	// Phase 2: Apply=true, DryRun=false -> writes winning patch to targetFile and verifies parity after write.
	repApply, err := Run(ctx, Options{
		TargetFile: targetFile,
		Evaluator:  "nix",
		Target:     "nix",
		Strict:     true,
		Apply:      true,
		DryRun:     false,
	})
	if err != nil {
		t.Fatalf("autotune.Run (apply) failed: %v", err)
	}
	if !repApply.Applied || repApply.Winner == nil {
		t.Fatalf("expected Applied=true and non-nil Winner, got applied=%v winner=%v", repApply.Applied, repApply.Winner)
	}
	appliedBytes, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(appliedBytes) == string(origBytes) {
		t.Fatalf("expected targetFile to be updated after Apply=true")
	}
	// Independently verify the written file still evaluates to the exact baseline StdoutHash.
	recheck, err := profile.Run(ctx, profile.Options{
		File:      targetFile,
		Evaluator: "nix",
	})
	if err != nil || recheck.ExitCode != 0 {
		t.Fatalf("recheck of applied file failed: err=%v exit=%d", err, recheck.ExitCode)
	}
	if recheck.StdoutHash != rep.Baseline.StdoutHash {
		t.Fatalf("applied file stdout hash mismatch: got %s want %s", recheck.StdoutHash, rep.Baseline.StdoutHash)
	}
}

func TestAutotuneExternalEvalExprSafeRestoreLive(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	tmpDir := t.TempDir()
	libFile := filepath.Join(tmpDir, "helper.nix")
	origSrc := []byte(`let
  xs = builtins.genList (i: i) 600;
  doubled = builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [] xs;
  expanded = builtins.concatLists (builtins.map (x: [ x (x + 1) ]) doubled);
  hasBig = builtins.length (builtins.filter (x: x > 100) expanded) > 0;
in { count = builtins.length expanded; inherit hasBig; }
`)
	if err := os.WriteFile(libFile, origSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), Options{
		TargetFile: libFile,
		EvalExpr:   "import " + libFile,
		Evaluator:  "nix",
		Target:     "nix",
		Impure:     true,
		Strict:     true,
		DryRun:     true,
		ExtraCandidates: []PatchSpec{
			{
				Name:   "broken-syntax",
				Source: []byte("{{{ invalid nix"),
			},
		},
	})
	if err != nil {
		t.Fatalf("autotune.Run with EvalExpr failed: %v", err)
	}
	if rep.Winner == nil || !rep.Winner.ParityPassed {
		t.Fatalf("expected verified winner via EvalExpr, got:\n%s", FormatLLM(rep))
	}

	// Ensure defer restored libFile to exact original bytes despite temporary swap + broken patch!
	afterBytes, err := os.ReadFile(libFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(origSrc) {
		t.Fatalf("libFile was NOT cleanly restored after external EvalExpr autotune!")
	}

	// Also test separate EvalFile + EvalAttr wrapper importing TargetFile without needing --impure.
	wrapperFile := filepath.Join(tmpDir, "wrapper.nix")
	wrapperSrc := []byte("let m = import ./helper.nix; in { out = m.count; ok = m.hasBig; }\n")
	if err := os.WriteFile(wrapperFile, wrapperSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	repWrap, err := Run(context.Background(), Options{
		TargetFile: libFile,
		EvalFile:   wrapperFile,
		EvalAttr:   "out",
		Evaluator:  "nix",
		Target:     "nix",
		Strict:     true,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("autotune.Run with EvalFile+EvalAttr failed: %v", err)
	}
	if repWrap.Winner == nil || !repWrap.Winner.ParityPassed {
		t.Fatalf("expected verified winner via EvalFile+EvalAttr, got:\n%s", FormatLLM(repWrap))
	}
	afterWrapBytes, err := os.ReadFile(libFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterWrapBytes) != string(origSrc) {
		t.Fatalf("libFile was NOT cleanly restored after EvalFile+EvalAttr autotune!")
	}
}

func TestAutotuneSuperoptFusionLive(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "fusion.nix")
	origSrc := []byte(`let
  xs = builtins.genList (i: i) 1500;
  ys = builtins.map (x: x + 1) (builtins.map (x: x * 2) xs);
  zs = builtins.filter (x: x > 10) (builtins.filter (x: x < 2000) ys);
in builtins.length zs
`)
	if err := os.WriteFile(targetFile, origSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), Options{
		TargetFile: targetFile,
		Evaluator:  "nix",
		Target:     "nix",
		Strict:     true,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("autotune.Run (superopt fusion) failed: %v", err)
	}
	if rep.Winner == nil || !rep.Winner.ParityPassed {
		t.Fatalf("expected parity-verified superopt fusion winner, got:\n%s", FormatLLM(rep))
	}
	if rep.Winner.AllocDeltaPct >= 0 {
		t.Errorf("expected superopt fusion to reduce GC allocations, got %+.1f%%", rep.Winner.AllocDeltaPct)
	}
	t.Logf("Superopt fusion autotune winner=%s alloc=%+.1f%% calls=%+.1f%% thunks=%+.1f%% wall=%+.1f%%",
		rep.Winner.Name, rep.Winner.AllocDeltaPct, rep.Winner.CallsDeltaPct, rep.Winner.ThunksDeltaPct, rep.Winner.WallDeltaPct)
}

func TestAutotuneIncludeUnsafePERF233Live(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}

	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "fold_leak.nix")
	origSrc := []byte(`let
  xs = builtins.genList (i: i) 2000;
  res = builtins.foldl' (acc: x: { sum = acc.sum + x; count = acc.count + 1; }) { sum = 0; count = 0; } xs;
in res
`)
	if err := os.WriteFile(targetFile, origSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), Options{
		TargetFile:    targetFile,
		Evaluator:     "nix",
		Target:        "nix",
		IncludeUnsafe: true,
		Strict:        true,
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("autotune.Run (IncludeUnsafe) failed: %v", err)
	}
	hasUnsafe := false
	for _, c := range rep.Candidates {
		if c.Strategy == "lint-unsafe" || c.Strategy == "combined-unsafe" {
			hasUnsafe = true
			if !c.ParityPassed {
				t.Errorf("expected PERF233 unsafe fix to preserve parity, got %+v", c)
			}
		}
	}
	if !hasUnsafe {
		t.Fatalf("expected lint-unsafe candidate for PERF233, got candidates: %+v", rep.Candidates)
	}
	t.Logf("PERF233 IncludeUnsafe report:\n%s", FormatLLM(rep))
}

func TestAutotunePathologicalIetsLive(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not in PATH")
	}

	srcPath := filepath.Join("..", "..", "testdata", "pathological.nix")
	origBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read testdata/pathological.nix: %v", err)
	}
	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "pathological.nix")
	if err := os.WriteFile(targetFile, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	wrongSemantic := strings.Replace(string(origBytes), "matched = builtins.length foundKeys;", "matched = 123456;", 1)

	rep, err := Run(context.Background(), Options{
		TargetFile: targetFile,
		Evaluator:  "iets",
		Target:     "iets",
		Strict:     true,
		DryRun:     true,
		ExtraCandidates: []PatchSpec{
			{
				Name:   "sim-iets-wrong-output",
				Source: []byte(wrongSemantic),
			},
		},
	})
	if err != nil {
		t.Fatalf("autotune.Run (iets) failed: %v", err)
	}
	if rep.Winner == nil || !rep.Winner.ParityPassed {
		t.Fatalf("expected verified winner on iets, got:\n%s", FormatLLM(rep))
	}
	for _, c := range rep.Candidates {
		if c.Name == "sim-iets-wrong-output" && (c.ParityPassed || c.Status != "rejected_parity") {
			t.Errorf("expected iets parity oracle to reject wrong output, got %+v", c)
		}
	}
	t.Logf("Autotune iets LLM Report:\n%s", FormatLLM(rep))
}
