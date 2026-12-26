package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/buildfix"
	"github.com/ryantm/nixperf/internal/closure"
)

// runBuildPlanPipeline must audit every finding, trace them, and only then apply -top, so the
// user's own root derivation is never crowded out by higher-impact upstream drvs.
func TestRunBuildPlanPipelineTracesBeforeTopN(t *testing.T) {
	root := t.TempDir()
	flake := `{
  outputs = { self, nixpkgs }: let pkgs = nixpkgs.legacyPackages.x86_64-linux; in {
    packages.x86_64-linux.default = pkgs.stdenv.mkDerivation {
      pname = "nixperf";
      version = "0.1.0";
      src = ./.;
    };
  };
}
`
	if err := os.WriteFile(filepath.Join(root, "flake.nix"), []byte(flake), 0o644); err != nil {
		t.Fatal(err)
	}

	cmake := "/nix/store/" + strings.Repeat("c", 32) + "-cmake-3.30.0"
	userDrv := "/nix/store/" + strings.Repeat("a", 32) + "-nixperf-0.1.0.drv"
	nodes := map[string]*closure.Derivation{
		userDrv: {
			Path: userDrv, Name: "nixperf-0.1.0",
			Env:       map[string]string{"name": "nixperf-0.1.0", "pname": "nixperf", "version": "0.1.0", "nativeBuildInputs": cmake},
			Outputs:   []closure.DrvOutput{{Name: "out", Path: "/nix/store/x-nixperf"}},
			InputDrvs: map[string][]string{},
		},
	}
	for i := 0; i < 30; i++ {
		p := "/nix/store/" + strings.Repeat("d", 31) + string(rune('0'+i%10)) + "-upstream" + strings.Repeat("x", i) + "-1.0.drv"
		nodes[p] = &closure.Derivation{
			Path: p, Name: "upstream-1.0",
			Env:     map[string]string{"name": "upstream-1.0", "nativeBuildInputs": cmake},
			Outputs: []closure.DrvOutput{{Name: "out", Path: "/nix/store/x-up"}},
		}
		nodes[userDrv].InputDrvs[p] = []string{"out"}
	}
	g := &closure.DrvGraph{Nodes: nodes, Roots: []string{userDrv}, TotalDrvs: len(nodes)}

	out, ok, err := runBuildPlanPipeline(context.Background(), g, root, nil, 5, false, false, false)
	if err != nil || !ok {
		t.Fatalf("runBuildPlanPipeline: ok=%v err=%v", ok, err)
	}
	if len(out.Audit.Findings) != 5 || len(out.Trace.Traced) != 5 {
		t.Fatalf("want 5 findings after -top, got audit=%d trace=%d", len(out.Audit.Findings), len(out.Trace.Traced))
	}
	if out.Audit.TotalFindings <= 5 || out.Trace.TotalFindings != out.Audit.TotalFindings {
		t.Errorf("summary counts must cover all findings: audit total=%d trace total=%d", out.Audit.TotalFindings, out.Trace.TotalFindings)
	}
	first := out.Trace.Traced[0]
	if first.Scope != buildfix.ScopeUser || first.Finding.DrvPath != userDrv {
		t.Errorf("user finding must be first, got scope=%s drv=%s", first.Scope, first.Finding.DrvName)
	}
	if out.Audit.Findings[0].DrvPath != userDrv {
		t.Errorf("audit findings must follow trace priority, got %s first", out.Audit.Findings[0].DrvName)
	}
	for i := range out.Audit.Findings {
		if out.Audit.Findings[i].DrvPath != out.Trace.Traced[i].Finding.DrvPath || out.Audit.Findings[i].RuleID != out.Trace.Traced[i].Finding.RuleID {
			t.Errorf("audit/trace order mismatch at %d", i)
		}
	}
	if out.Trace.UserCount < 1 || out.Trace.UserCount+out.Trace.OverlayCount+out.Trace.UpstreamCount != out.Trace.TotalFindings {
		t.Errorf("scope counts inconsistent: %+v", out.Trace)
	}
	if llm := formatBuildPlanLLM(out); !strings.Contains(llm, "Top 5 of") || !strings.Contains(llm, "nixperf-0.1.0") {
		t.Errorf("LLM output should show Top 5 of N with nixperf-0.1.0:\n%s", llm)
	}
}
