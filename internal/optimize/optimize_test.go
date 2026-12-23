package optimize

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
)

func TestOptimizeCorrelatesHotspotsWithStaticFindings(t *testing.T) {
	if _, err := exec.LookPath("nix"); err != nil {
		t.Skip("nix not in PATH")
	}
	samplePath, err := filepath.Abs(filepath.Join("..", "..", "testdata", "pathological.nix"))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Run(context.Background(), Options{
		Profile: profile.Options{
			File:         samplePath,
			Freq:         99,
			AutoResample: true,
			TraceIFD:     true,
		},
	})
	if err != nil {
		t.Fatalf("optimize.Run failed: %v", err)
	}
	if len(rep.ConfirmedHot) == 0 {
		t.Fatalf("expected correlated hot findings, got none")
	}
	hasLineMatch := false
	for _, cf := range rep.ConfirmedHot {
		if cf.Correlation == "line_match" {
			hasLineMatch = true
			break
		}
	}
	if !hasLineMatch {
		t.Errorf("expected at least one direct line_match correlation, got %+v", rep.ConfirmedHot)
	}
	md := FormatLLM(rep)
	if !strings.Contains(md, "Priority 1: Confirmed-Hot Pathological Patterns") {
		t.Errorf("missing expected section in LLM dossier:\n%s", md)
	}
}
