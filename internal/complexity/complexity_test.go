package complexity

import (
	"context"
	"os/exec"
	"testing"
)

func TestFitComplexityClasses(t *testing.T) {
	sizes := []int{20, 40, 80, 160}

	cases := []struct {
		name      string
		vals      []float64
		wantBigO  string
		wantSuper bool
	}{
		{"constant", []float64{5, 5, 5, 5}, "O(1)", false},
		{"linear", []float64{20, 40, 80, 160}, "O(N)", false},
		{"nlogn", []float64{86, 213, 506, 1171}, "O(N log N)", false},
		{"quadratic", []float64{400, 1600, 6400, 25600}, "O(N^2)", true},
		{"quadratic_with_offset", []float64{150, 500, 1800, 6800}, "O(N^2)", true},
		{"cubic", []float64{8000, 64000, 512000, 4096000}, "O(N^3)", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fit := FitComplexity(sizes, tc.vals)
			if fit.BigO != tc.wantBigO || fit.Superlinear != tc.wantSuper {
				t.Errorf("got BigO=%s super=%v (exp=%.2f, tail=%.2f), want BigO=%s super=%v",
					fit.BigO, fit.Superlinear, fit.Exponent, fit.TailExponent, tc.wantBigO, tc.wantSuper)
			}
		})
	}

	// Exponential check on small sizes
	expFit := FitComplexity([]int{4, 8, 12, 16}, []float64{16, 256, 4096, 65536})
	if !expFit.Superlinear || expFit.ExpBase < 1.8 {
		t.Errorf("expected exponential O(2.00^N), got %+v", expFit)
	}
}

func TestComplexityLiveNixQuadraticVsLinear(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}

	// Quadratic O(N^2) foldl' ++
	quadRep, err := Run(context.Background(), Options{
		Expr:   `n: let xs = builtins.genList (i: i) n; in builtins.foldl' (acc: x: acc ++ [ x ]) [ ] xs`,
		Sizes:  []int{25, 50, 100, 200},
		Strict: true,
	})
	if err != nil {
		t.Fatalf("quadratic run failed: %v", err)
	}
	if !quadRep.HasSuperlinear || quadRep.OverallBigO != "O(N^2)" {
		t.Fatalf("expected O(N^2) superlinear for foldl' ++, got %s (super=%v)\n%s",
			quadRep.OverallBigO, quadRep.HasSuperlinear, FormatLLM(quadRep))
	}
	t.Log("Quadratic report:\n" + FormatLLM(quadRep))

	// Linear O(N) builtins.map
	linRep, err := Run(context.Background(), Options{
		Expr:   `n: let xs = builtins.genList (i: i) n; in builtins.map (x: x) xs`,
		Sizes:  []int{25, 50, 100, 200},
		Strict: true,
	})
	if err != nil {
		t.Fatalf("linear run failed: %v", err)
	}
	if linRep.HasSuperlinear || linRep.OverallBigO != "O(N)" {
		t.Fatalf("expected O(N) non-superlinear for map, got %s (super=%v)\n%s",
			linRep.OverallBigO, linRep.HasSuperlinear, FormatLLM(linRep))
	}

	// Exponential O(1.62^N) naive Fibonacci
	fibRep, err := Run(context.Background(), Options{
		Expr:   `n: let fib = k: if k <= 1 then k else fib (k - 1) + fib (k - 2); in fib n`,
		Sizes:  []int{6, 10, 14, 18},
		Strict: true,
	})
	if err != nil {
		t.Fatalf("fib run failed: %v", err)
	}
	if !fibRep.HasSuperlinear || len(fibRep.SuperlinearFuncs) == 0 {
		t.Fatalf("expected exponential fib detection, got:\n%s", FormatLLM(fibRep))
	}
	t.Log("Fibonacci exponential report:\n" + FormatLLM(fibRep))
}

func TestComplexityLiveIetsBackend(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not found on PATH")
	}
	quadRep, err := Run(context.Background(), Options{
		Evaluator: "iets",
		Expr:      `n: let xs = builtins.genList (i: i) n; in builtins.foldl' (acc: x: acc ++ [ x ]) [ ] xs`,
		Sizes:     []int{25, 50, 100, 200},
		Strict:    true,
	})
	if err != nil {
		t.Fatalf("iets complexity failed: %v", err)
	}
	if quadRep.Evaluator != "iets" || !quadRep.HasSuperlinear || quadRep.OverallBigO != "O(N^2)" {
		t.Fatalf("expected iets O(N^2) superlinear, got eval=%q BigO=%s super=%v\n%s",
			quadRep.Evaluator, quadRep.OverallBigO, quadRep.HasSuperlinear, FormatLLM(quadRep))
	}
}
