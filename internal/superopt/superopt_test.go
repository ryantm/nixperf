package superopt

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSuperoptExprWithLiveVerificationAndBenchmark(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}

	prelude := `let
  xs = builtins.genList (i: i) 300;
  lib = {
    reverseList = l: let n = builtins.length l; in builtins.genList (i: builtins.elemAt l (n - 1 - i)) n;
  };
in`

	rep, err := Run(context.Background(), Options{
		Expr:    `builtins.length (builtins.filter (x: x == 30) (lib.reverseList (builtins.map (y: y * 2) xs))) > 0`,
		Prelude: prelude,
		Verify:  true,
		Explain: true,
	})
	if err != nil {
		t.Fatalf("superopt.Run failed: %v", err)
	}
	if len(rep.Optimizations) != 1 {
		t.Fatalf("expected 1 optimization, got %d", len(rep.Optimizations))
	}
	opt := rep.Optimizations[0]
	if opt.Benchmark == nil || !opt.Benchmark.Verified {
		t.Fatalf("expected live verification to pass, got %+v", opt.Benchmark)
	}
	if opt.Benchmark.CallsDeltaPct >= -50.0 {
		t.Errorf("expected >50%% call reduction, got %+.1f%%", opt.Benchmark.CallsDeltaPct)
	}
	if opt.Benchmark.ListDeltaPct >= -50.0 {
		t.Errorf("expected >50%% list allocation reduction, got %+.1f%%", opt.Benchmark.ListDeltaPct)
	}
	t.Log("\n" + FormatLLM(rep, true))
}

func TestSuperoptFileFixAndDiff(t *testing.T) {
	tmp := t.TempDir()
	fpath := filepath.Join(tmp, "sample.nix")
	src := `{ lib, objs, xs }:
{
  foos = builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs);
  hasBig = builtins.length (builtins.filter (x: x > 100) (lib.reverseList (builtins.map (y: y * 2) xs))) > 0;
}
`
	if err := os.WriteFile(fpath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), Options{
		Paths:    []string{fpath},
		Fix:      true,
		ShowDiff: true,
		Explain:  true,
	})
	if err != nil {
		t.Fatalf("superopt file fix failed: %v", err)
	}
	if rep.AppliedFixes != 2 {
		t.Fatalf("expected 2 applied fixes, got %d (opts=%+v)", rep.AppliedFixes, rep.Optimizations)
	}
	updated, err := os.ReadFile(fpath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(updated)
	if !strings.Contains(got, `builtins.catAttrs "foo" objs`) {
		t.Errorf("expected catAttrs rewrite in %s", got)
	}
	if !strings.Contains(got, `builtins.any`) || strings.Contains(got, `reverseList`) {
		t.Errorf("expected multi-step deforestation in %s", got)
	}
}
