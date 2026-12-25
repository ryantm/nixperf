package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCLILintAndRulesExitCodes(t *testing.T) {
	if code := run([]string{"version"}); code != 0 {
		t.Fatalf("version exited %d", code)
	}
	if code := run([]string{"rules", "PERF001"}); code != 0 {
		t.Fatalf("rules PERF001 exited %d", code)
	}
	if code := run([]string{"rules", "UNKNOWN999"}); code != 2 {
		t.Fatalf("expected exit 2 for unknown rule, got %d", code)
	}

	tmp := t.TempDir()
	badFile := filepath.Join(tmp, "bad.nix")
	src := `xs: builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [] xs`
	if err := os.WriteFile(badFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// Should exit 1 on error/warning finding for CI gating.
	if code := run([]string{"lint", "-format", "sarif", badFile}); code != 1 {
		t.Fatalf("expected lint exit 1 on bad file, got %d", code)
	}
	if code := run([]string{"lint", "-format", "github", "-fail-on", "none", badFile}); code != 0 {
		t.Fatalf("expected lint exit 0 with -fail-on none, got %d", code)
	}
	// Apply deterministic fix -> re-lint should exit 0!
	if code := run([]string{"lint", "-fix", badFile}); code != 0 {
		t.Fatalf("expected lint -fix to resolve and exit 0, got %d", code)
	}
	if code := run([]string{"lint", badFile}); code != 0 {
		t.Fatalf("expected clean lint exit 0 after -fix, got %d", code)
	}

	// Superopt CLI smoke test
	if code := run([]string{"superopt", "-format", "json", "-expr", `builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs)`}); code != 0 {
		t.Fatalf("superopt -expr exited %d", code)
	}

	// Complexity CLI smoke test (requires nix-instantiate; skipped inside pure Nix build sandbox)
	if _, err := exec.LookPath("nix-instantiate"); err == nil {
		if code := run([]string{"complexity", "-format", "json", "-sizes", "20,40,80", "-fail-superlinear", "-expr", `n: let xs = builtins.genList (i: i) n; in builtins.foldl' (acc: x: acc ++ [ x ]) [ ] xs`}); code != 1 {
			t.Fatalf("expected complexity -fail-superlinear exit 1 on O(N^2) expr, got %d", code)
		}
		if code := run([]string{"complexity", "-format", "json", "-sizes", "20,40,80", "-fail-superlinear", "-expr", `n: let xs = builtins.genList (i: i) n; in builtins.map (x: x) xs`}); code != 0 {
			t.Fatalf("expected complexity -fail-superlinear exit 0 on O(N) expr, got %d", code)
		}
	}
}
