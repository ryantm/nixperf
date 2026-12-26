package autotune

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdversarialInputValidationWithoutNix(t *testing.T) {
	ctx := context.Background()

	t.Run("empty TargetFile", func(t *testing.T) {
		if _, err := Run(ctx, Options{}); err == nil {
			t.Fatalf("expected error for empty TargetFile")
		}
	})

	t.Run("non-existent TargetFile", func(t *testing.T) {
		ghost := filepath.Join(t.TempDir(), "does_not_exist.nix")
		if _, err := Run(ctx, Options{TargetFile: ghost}); err == nil {
			t.Fatalf("expected error for non-existent TargetFile")
		}
	})

	t.Run("directory as TargetFile", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := Run(ctx, Options{TargetFile: dir}); err == nil {
			t.Fatalf("expected error when TargetFile is a directory")
		}
	})
}

func TestAdversarialSyntaxBrokenAndThrowingTarget(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH; skipping live autotune adversarial test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	t.Run("syntax-broken target file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "broken.nix")
		orig := []byte("let x = ; in { a = [ 1 2 \n")
		if err := os.WriteFile(target, orig, 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := Run(ctx, Options{TargetFile: target, Apply: true}); err == nil {
			t.Fatalf("expected error for syntax-broken target file")
		}
		after, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(orig, after) {
			t.Fatalf("syntax-broken target file was modified on disk!")
		}
	})

	t.Run("throwing baseline expression", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "boom.nix")
		orig := []byte(`throw "boom"` + "\n")
		if err := os.WriteFile(target, orig, 0o644); err != nil {
			t.Fatal(err)
		}

		_, err := Run(ctx, Options{TargetFile: target, Apply: true})
		if err == nil {
			t.Fatalf("expected error when baseline throws")
		}
		after, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(orig, after) {
			t.Fatalf("throwing target file was modified on disk!")
		}
	})
}

func TestAdversarialImmutabilityApplyFalseAndDryRunTrue(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH; skipping live autotune immutability test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	dir := t.TempDir()
	target := filepath.Join(dir, "quad.nix")
	// Clearly optimizable quadratic fold -> builtins.map so autotune finds a verified winner!
	orig := []byte(`let
  xs = builtins.genList (i: i) 120;
in
builtins.length (builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [ ] xs)
`)
	if err := os.WriteFile(target, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Apply: false, DryRun: false -> MUST NOT modify target byte-for-byte
	rep1, err := Run(ctx, Options{
		TargetFile: target,
		Evaluator:  "nix",
		Apply:      false,
		DryRun:     false,
		Runs:       1,
	})
	if err != nil {
		t.Fatalf("Run(Apply:false) failed: %v", err)
	}
	if rep1.Applied {
		t.Fatalf("expected Applied=false when Apply=false")
	}
	if rep1.Winner == nil {
		t.Fatalf("expected a verified winning optimization candidate for quadratic fold")
	}
	after1, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, after1) {
		t.Fatalf("TargetFile modified despite Apply=false!\norig:\n%s\nafter:\n%s", orig, after1)
	}

	// 2. Apply: true, DryRun: true -> MUST NOT modify target byte-for-byte
	rep2, err := Run(ctx, Options{
		TargetFile: target,
		Evaluator:  "nix",
		Apply:      true,
		DryRun:     true,
		Runs:       1,
	})
	if err != nil {
		t.Fatalf("Run(DryRun:true) failed: %v", err)
	}
	if rep2.Applied {
		t.Fatalf("expected Applied=false when DryRun=true")
	}
	if rep2.Winner == nil {
		t.Fatalf("expected a verified winning candidate in DryRun mode")
	}
	after2, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, after2) {
		t.Fatalf("TargetFile modified despite DryRun=true!\norig:\n%s\nafter:\n%s", orig, after2)
	}

	// Verify both FormatLLM and FormatJSON work cleanly on the report
	llm := FormatLLM(rep2)
	if !strings.Contains(llm, "not written") {
		t.Errorf("expected FormatLLM to note patch was not written")
	}
	if _, err := FormatJSON(rep2); err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
}

func TestAdversarialEvalExprFailureGuaranteedFileRestore(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH; skipping live autotune EvalExpr restore test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	dir := t.TempDir()
	target := filepath.Join(dir, "module.nix")
	orig := []byte(`{ x = 21 + 21; }` + "\n")
	if err := os.WriteFile(target, orig, 0o600); err != nil {
		t.Fatal(err)
	}

	// EvalExpr imports target directly, forcing useTempCopy=false (in-place swap + defer restore).
	evalExpr := fmt.Sprintf("(import %s).x", target)

	rep, err := Run(ctx, Options{
		TargetFile: target,
		EvalExpr:   evalExpr,
		Evaluator:  "nix",
		Impure:     true,
		Apply:      true, // even with Apply:true, ALL candidates fail/mismatch so original MUST be restored!
		Runs:       1,
		ExtraCandidates: []PatchSpec{
			{
				Name:     "broken-syntax",
				Strategy: "custom",
				Source:   []byte(`{ x = ; broken`),
			},
			{
				Name:     "runtime-throw",
				Strategy: "custom",
				Source:   []byte(`{ x = throw "boom inside candidate"; }`),
			},
			{
				Name:     "parity-mismatch",
				Strategy: "custom",
				Source:   []byte(`{ x = 999999; }`),
			},
		},
	})
	if err != nil {
		t.Fatalf("Run with EvalExpr and failing candidates returned error: %v", err)
	}
	if rep.Winner != nil || rep.Applied {
		t.Fatalf("expected no winner and Applied=false when all candidates fail/mismatch, got winner=%+v applied=%v", rep.Winner, rep.Applied)
	}
	if len(rep.Candidates) < 3 {
		t.Fatalf("expected >= 3 evaluated candidates, got %d", len(rep.Candidates))
	}
	statusByName := make(map[string]CandidateResult)
	for _, c := range rep.Candidates {
		statusByName[c.Name] = c
	}
	if c := statusByName["broken-syntax"]; c.Status != "rejected_error" || c.ParityPassed {
		t.Errorf("broken-syntax: got status=%s parity=%v, want rejected_error/false", c.Status, c.ParityPassed)
	}
	if c := statusByName["runtime-throw"]; c.Status != "rejected_error" || c.ParityPassed {
		t.Errorf("runtime-throw: got status=%s parity=%v, want rejected_error/false", c.Status, c.ParityPassed)
	}
	if c := statusByName["parity-mismatch"]; c.Status != "rejected_parity" || c.ParityPassed {
		t.Errorf("parity-mismatch: got status=%s parity=%v, want rejected_parity/false", c.Status, c.ParityPassed)
	}

	// File on disk MUST be byte-for-byte identical to orig with preserved mode!
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, after) {
		t.Fatalf("TargetFile was NOT restored after EvalExpr candidate failures!\nwant: %q\ngot:  %q", orig, after)
	}
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("TargetFile permissions changed: got %o, want 0600", st.Mode().Perm())
	}

	// Also verify restore when per-evaluation timeout triggers mid-EvalExpr!
	repTimeout, err := Run(ctx, Options{
		TargetFile: target,
		EvalExpr:   evalExpr,
		Evaluator:  "nix",
		Impure:     true,
		Timeout:    200 * time.Millisecond,
		ExtraCandidates: []PatchSpec{
			{
				Name:     "slow-infinite-ish",
				Strategy: "custom",
				// Infinite recursion or deep blowup that fails or times out
				Source: []byte(`let f = n: if n == 0 then 42 else f (n - 1) + f (n - 1); in { x = f 30; }`),
			},
		},
	})
	if err == nil && repTimeout != nil {
		// Candidate should be rejected (timeout or error) and file MUST be restored!
		for _, c := range repTimeout.Candidates {
			if c.Name == "slow-infinite-ish" && c.ParityPassed {
				t.Errorf("expected slow-infinite-ish to fail/timeout, got parity passed")
			}
		}
	}
	afterTimeout, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, afterTimeout) {
		t.Fatalf("TargetFile was NOT restored after EvalExpr timeout!\nwant: %q\ngot:  %q", orig, afterTimeout)
	}
}
