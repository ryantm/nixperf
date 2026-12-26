package profile

import (
	"context"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeEvaluator(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "nix"},
		{"nix", "nix"},
		{"NIX", "nix"},
		{"  nix  ", "nix"},
		{"iets", "iets"},
		{"IETS", "iets"},
		{"  iets  ", "iets"},
		{"unknown", "nix"},
	}
	for _, tc := range cases {
		if got := NormalizeEvaluator(tc.in); got != tc.want {
			t.Errorf("NormalizeEvaluator(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestResolveCostTarget(t *testing.T) {
	cases := []struct {
		target    string
		evaluator string
		want      string
	}{
		{"", "", "nix"},
		{"", "nix", "nix"},
		{"", "iets", "iets"},
		{"", "IETS", "iets"},
		{"nix", "iets", "nix"},
		{"iets", "nix", "iets"},
		{"both", "nix", "both"},
		{"BOTH", "iets", "both"},
		{"invalid", "iets", "nix"},
	}
	for _, tc := range cases {
		if got := ResolveCostTarget(tc.target, tc.evaluator); got != tc.want {
			t.Errorf("ResolveCostTarget(%q, %q) = %q, want %q", tc.target, tc.evaluator, got, tc.want)
		}
	}
}

func TestBuildEvalStatsCommand(t *testing.T) {
	if _, _, err := buildEvalStatsCommand(EvalStatsOptions{}, "nix"); err == nil {
		t.Fatal("expected error when both Expr and Installable are empty")
	}
	if _, _, err := buildEvalStatsCommand(EvalStatsOptions{Installable: ".#foo", Apply: "f: f 1"}, "iets"); err == nil {
		t.Fatal("expected error for iets installable with --apply")
	}

	bin, args, err := buildEvalStatsCommand(EvalStatsOptions{
		Expr:   "1 + 2",
		Strict: true,
		JSON:   true,
	}, "nix")
	if err != nil {
		t.Fatal(err)
	}
	wantNixInst := []string{"--eval", "--option", "eval-cache", "false", "--strict", "--json", "-E", "1 + 2"}
	if bin != "nix-instantiate" || !reflect.DeepEqual(args, wantNixInst) {
		t.Errorf("nix-instantiate cmd = (%q, %v), want (%q, %v)", bin, args, "nix-instantiate", wantNixInst)
	}

	bin, args, err = buildEvalStatsCommand(EvalStatsOptions{
		Installable: ".#fn",
		Apply:       "f: f 10",
		Impure:      true,
	}, "nix")
	if err != nil {
		t.Fatal(err)
	}
	wantNixEval := []string{"eval", "--no-eval-cache", "--apply", "f: f 10", "--impure", ".#fn"}
	if bin != "nix" || !reflect.DeepEqual(args, wantNixEval) {
		t.Errorf("nix eval cmd = (%q, %v), want (%q, %v)", bin, args, "nix", wantNixEval)
	}

	bin, args, err = buildEvalStatsCommand(EvalStatsOptions{
		Expr:   "1 + 2",
		Strict: true,
		Impure: true,
	}, "iets")
	if err != nil {
		t.Fatal(err)
	}
	wantIets := []string{"eval", "--no-cache", "--workers", "1", "--strict", "--impure", "-E", "1 + 2"}
	if bin != "iets" || !reflect.DeepEqual(args, wantIets) {
		t.Errorf("iets cmd = (%q, %v), want (%q, %v)", bin, args, "iets", wantIets)
	}
}

func TestEvalStatsLiveNix(t *testing.T) {
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found on PATH")
	}

	res, err := EvalStats(context.Background(), EvalStatsOptions{
		Evaluator:  "nix",
		Expr:       "builtins.foldl' (a: b: a + b) 0 (builtins.genList (i: i) 50)",
		Strict:     true,
		JSON:       true,
		CountCalls: true,
	})
	if err != nil {
		t.Fatalf("EvalStats(nix) failed: %v", err)
	}
	if strings.TrimSpace(string(res.Stdout)) != "1225" {
		t.Errorf("stdout = %q, want 1225", string(res.Stdout))
	}
	if res.NixStats == nil || res.NixStats.NrFunctionCalls <= 0 {
		t.Errorf("expected positive NixStats.NrFunctionCalls, got %+v", res.NixStats)
	}
	if res.WallMs <= 0 {
		t.Errorf("expected positive WallMs, got %v", res.WallMs)
	}

	// NoStats mode returns stdout without requiring stats parsing.
	noStatsRes, err := EvalStats(context.Background(), EvalStatsOptions{
		Evaluator: "nix",
		Expr:      `[ "a" "b" ]`,
		Strict:    true,
		JSON:      true,
		NoStats:   true,
	})
	if err != nil {
		t.Fatalf("EvalStats(nix, NoStats) failed: %v", err)
	}
	if strings.TrimSpace(string(noStatsRes.Stdout)) != `["a","b"]` {
		t.Errorf("NoStats stdout = %q", string(noStatsRes.Stdout))
	}
	if noStatsRes.NixStats != nil {
		t.Errorf("expected nil NixStats when NoStats=true")
	}

	// Syntax/eval error propagates cleanly.
	errRes, err := EvalStats(context.Background(), EvalStatsOptions{
		Evaluator: "nix",
		Expr:      `throw "boom"`,
		Strict:    true,
	})
	if err == nil {
		t.Fatal("expected error for throw expression")
	}
	if errRes == nil || errRes.ExitCode == 0 {
		t.Errorf("expected non-zero exit code in result, got %+v", errRes)
	}
}

func TestEvalStatsLiveIets(t *testing.T) {
	if _, err := exec.LookPath("iets"); err != nil {
		t.Skip("iets not found on PATH")
	}

	res, err := EvalStats(context.Background(), EvalStatsOptions{
		Evaluator: "iets",
		Expr:      "builtins.foldl' (a: b: a + b) 0 (builtins.genList (i: i) 50)",
		Strict:    true,
		JSON:      true,
	})
	if err != nil {
		t.Fatalf("EvalStats(iets) failed: %v", err)
	}
	if strings.TrimSpace(string(res.Stdout)) != "1225" {
		t.Errorf("stdout = %q, want 1225", string(res.Stdout))
	}
	if res.IetsStats == nil || res.IetsStats.Calls <= 0 || res.NixStats == nil {
		t.Errorf("expected populated IetsStats and synthesized NixStats, got iets=%+v nix=%+v", res.IetsStats, res.NixStats)
	}
}
