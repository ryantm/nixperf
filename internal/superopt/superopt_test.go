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
  staticFoos = builtins.map (x: x.foo) (builtins.filter (x: x ? foo) [ { foo = 1; } { bar = 2; } ]);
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
	if rep.AppliedFixes != 3 {
		t.Fatalf("expected 3 applied fixes, got %d (opts=%+v)", rep.AppliedFixes, rep.Optimizations)
	}
	updated, err := os.ReadFile(fpath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(updated)
	if !strings.Contains(got, `builtins.concatMap`) {
		t.Errorf("expected safe concatMap fusion for unknown objs in %s", got)
	}
	if !strings.Contains(got, `builtins.catAttrs "foo" [ { foo = 1; } { bar = 2; } ]`) {
		t.Errorf("expected sound catAttrs rewrite for static attrset list in %s", got)
	}
	if !strings.Contains(got, `builtins.any`) || strings.Contains(got, `reverseList`) {
		t.Errorf("expected multi-step deforestation in %s", got)
	}
}

func TestSynthesizePreludeAndZeroPreludeLiveVerify(t *testing.T) {
	_, nixErr := exec.LookPath("nix-instantiate")
	_, ietsErr := exec.LookPath("iets")

	// Unit tests for SynthesizePrelude shape inference (always run even without Nix/iets).
	t.Run("shape inference unit checks", func(t *testing.T) {
		p1 := SynthesizePrelude(`builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs)`)
		if !strings.Contains(p1, "objs =") || !strings.Contains(p1, "foo =") || !strings.Contains(p1, "if ") {
			t.Errorf("expected mixed attrset list for objs, got:\n%s", p1)
		}

		p2 := SynthesizePrelude(`lib.filterAttrs (k: _: builtins.hasAttr k mask) attrs`)
		if !strings.Contains(p2, "lib =") || !strings.Contains(p2, "attrs = builtins.listToAttrs") || !strings.Contains(p2, "mask = builtins.listToAttrs") {
			t.Errorf("expected lib shim + listToAttrs for attrs/mask, got:\n%s", p2)
		}

		p3 := SynthesizePrelude(`builtins.length (builtins.filter (x: x > 10) (lib.reverseList (builtins.map (y: y * 2) xs))) > 0`)
		if !strings.Contains(p3, "xs = builtins.genList") || !strings.Contains(p3, "lib =") {
			t.Errorf("expected genList for xs + lib shim, got:\n%s", p3)
		}

		p4 := SynthesizePrelude(`1 + 2`)
		if p4 != "" {
			t.Errorf("expected empty prelude for closed expr, got %q", p4)
		}
	})

	if nixErr != nil && ietsErr != nil {
		t.Skip("neither nix-instantiate nor iets found on PATH")
	}

	// End-to-end live zero-prelude verification across diverse Nix expressions!
	exprs := []string{
		`builtins.length (builtins.filter (x: x > 10) (lib.reverseList (builtins.map (y: y * 2) xs))) == 0`,
		`builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs)`,
		`builtins.concatMap (x: lib.optional (x ? bar) x.bar) objs`,
		`lib.filterAttrs (k: _: builtins.hasAttr k { b = true; d = true; }) attrs`,
		`lib.filterAttrs (k: _: !(builtins.elem k [ "a" "c" ])) attrs`,
		`builtins.elem "b" (builtins.attrNames attrs)`,
		`builtins.map (k: s.${k}) (builtins.attrNames s)`,
		`builtins.head (builtins.map (x: x.name) items)`,
		`builtins.elemAt (builtins.map (x: x + 1) xs) i`,
		`builtins.foldl' (acc: x: acc ++ [ (x * 2) ]) [ ] xs`,
		`lib.pipe xs [ (builtins.map (x: x + 1)) lib.reverseList (builtins.filter (y: y > 5)) builtins.length ] > 0`,
		`((a ++ b) ++ c) ++ d`,
		`(builtins.filter (x: x > 10) xs) ++ (builtins.filter (x: x > 10) xs)`,
		`builtins.map (x: x + builtins.length (builtins.filter (y: y > 5) ys)) xs`,
	}

	target := "nix"
	if ietsErr == nil && nixErr == nil {
		target = "both"
	} else if ietsErr == nil {
		target = "iets"
	}

	for _, expr := range exprs {
		rep, err := Run(context.Background(), Options{
			Expr:    expr,
			Target:  target,
			Verify:  true, // zero manual Prelude!
			Explain: true,
		})
		if err != nil {
			t.Fatalf("Run(%q) failed: %v", expr, err)
		}
		if len(rep.Optimizations) != 1 {
			t.Fatalf("Run(%q): expected 1 optimization, got %d", expr, len(rep.Optimizations))
		}
		opt := rep.Optimizations[0]
		if opt.Benchmark == nil || !opt.Benchmark.Verified {
			t.Fatalf("Run(%q) -> %q: zero-prelude verification failed: %+v\nprelude:\n%s",
				expr, opt.Optimized, opt.Benchmark, SynthesizePrelude(expr))
		}
		if !opt.Benchmark.SynthesizedPrelude {
			t.Errorf("Run(%q): expected SynthesizedPrelude=true", expr)
		}
		if target == "both" && !opt.Benchmark.IetsVerified {
			t.Errorf("Run(%q): expected IetsVerified=true under TargetBoth, err=%q", expr, opt.Benchmark.IetsEquivalenceErr)
		}
		t.Logf("ZERO-PRELUDE VERIFIED [%s] (vals %+.1f%%, calls %+.1f%%): %s  ==>  %s",
			target, opt.Benchmark.ValuesDeltaPct, opt.Benchmark.CallsDeltaPct, expr, opt.Optimized)
	}
}

func TestSuperoptDualTargetsIetsVsNix(t *testing.T) {
	expr := `builtins.map f (builtins.map g xs)`

	repNix, err := Run(context.Background(), Options{
		Expr:   expr,
		Target: "nix",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repNix.Optimizations) != 0 {
		t.Errorf("Target=nix should not fuse opaque map-of-map, got %+v", repNix.Optimizations)
	}

	verify := false
	if _, err := exec.LookPath("iets"); err == nil {
		verify = true
	}
	repIets, err := Run(context.Background(), Options{
		Expr:   expr,
		Target: "iets",
		Verify: verify,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(repIets.Optimizations) != 1 {
		t.Fatalf("Target=iets should fuse opaque map-of-map, got %d optimizations", len(repIets.Optimizations))
	}
	if verify {
		bc := repIets.Optimizations[0].Benchmark
		if bc == nil || !bc.Verified || !bc.IetsVerified {
			t.Fatalf("Target=iets live verification failed: %+v", bc)
		}
	}
}

func TestSuperoptWithShadowingSoundness(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "with shadows bare filter",
			src:  `with { filter = p: xs: [ ]; }; builtins.length (filter (x: x > 0) [ 1 2 ]) > 0`,
		},
		{
			name: "with shadows lib",
			src:  `with { lib = { reverseList = xs: [ 99 ]; }; }; lib.reverseList (lib.reverseList [ 1 2 ])`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			fpath := filepath.Join(tmp, "shadow.nix")
			if err := os.WriteFile(fpath, []byte(tc.src+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rep, err := Run(context.Background(), Options{
				Paths:       []string{fpath},
				MinCostDrop: 15.0,
				Fix:         true,
			})
			if err != nil {
				t.Fatalf("superopt.Run failed: %v", err)
			}
			if rep.AppliedFixes != 0 || len(rep.Optimizations) != 0 {
				t.Fatalf("expected 0 optimizations under with-shadowing, got %d (%+v)", len(rep.Optimizations), rep.Optimizations)
			}
		})
	}
}
