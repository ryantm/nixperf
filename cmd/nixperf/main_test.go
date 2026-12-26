package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestCLIWave1SubcommandsAndFlags(t *testing.T) {
	// Help flags for all new & updated subcommands should exit 0.
	for _, sub := range []string{"profile", "superopt", "complexity", "scale", "duel", "graph", "bisect"} {
		if code := run([]string{sub, "-h"}); code != 0 {
			t.Fatalf("%s -h exited %d", sub, code)
		}
	}

	// Argument validation error paths (exit 2, no external binaries needed).
	badInvocations := [][]string{
		{"superopt", "-target", "invalid", "-expr", "1 + 1"},
		{"complexity", "-hunt"},
		{"scale"},
		{"scale", "-workers", "0,-1", "-expr", "1 + 1"},
		{"duel"},
		{"bisect"},
		{"bisect", "-good", "HEAD~1"},
		{"graph", "-format", "invalid", t.TempDir()},
	}
	for _, args := range badInvocations {
		if code := run(args); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d", args, code)
		}
	}

	// Superopt -target nix|iets|both (pure static, no external binary needed).
	expr := `builtins.map (x: x.foo) (builtins.filter (x: x ? foo) objs)`
	for _, target := range []string{"nix", "iets", "both"} {
		if code := run([]string{"superopt", "-target", target, "-format", "json", "-expr", expr}); code != 0 {
			t.Fatalf("superopt -target %s exited %d", target, code)
		}
	}

	// Graph CLI smoke test across all formats (pure static, no external binary needed).
	graphDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(graphDir, "default.nix"), []byte(`import ./lib.nix`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(graphDir, "lib.nix"), []byte(`{ x = 1; }`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, fmtName := range []string{"llm", "json", "mermaid"} {
		if code := run([]string{"graph", "-format", fmtName, "-max-nodes", "20", graphDir}); code != 0 {
			t.Fatalf("graph -format %s exited %d", fmtName, code)
		}
	}

	// Live profile -format html smoke test (guarded on nix-instantiate).
	if _, err := exec.LookPath("nix-instantiate"); err == nil {
		htmlOut := filepath.Join(t.TempDir(), "report.html")
		if code := run([]string{"profile", "-instantiate", "-format", "html", "-out", htmlOut, "-expr", "1 + 1"}); code != 0 {
			t.Fatalf("profile -format html exited %d", code)
		}
		raw, err := os.ReadFile(htmlOut)
		if err != nil {
			t.Fatalf("read html report: %v", err)
		}
		if !strings.Contains(string(raw), "<!DOCTYPE html>") {
			t.Fatalf("expected HTML doctype in report, got %q", string(raw[:min(len(raw), 80)]))
		}

		// Live complexity -hunt smoke test (guarded on nix-instantiate).
		libFile := filepath.Join(t.TempDir(), "mini_lib.nix")
		libSrc := `{
  lin = xs: builtins.map (x: x + 1) xs;
  quad = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [ ] xs;
}`
		if err := os.WriteFile(libFile, []byte(libSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if code := run([]string{"complexity", "-hunt", "-format", "json", "-sizes", "10,20,40", "-file", libFile}); code != 0 {
			t.Fatalf("complexity -hunt exited %d", code)
		}

		// Live bisect smoke test (guarded on git + nix-instantiate).
		if _, err := exec.LookPath("git"); err == nil {
			repo := t.TempDir()
			gitRun := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = repo
				cmd.Env = append(os.Environ(),
					"GIT_AUTHOR_NAME=test",
					"GIT_AUTHOR_EMAIL=test@example.com",
					"GIT_COMMITTER_NAME=test",
					"GIT_COMMITTER_EMAIL=test@example.com",
				)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v failed: %v\n%s", args, err, out)
				}
			}
			gitRun("init")
			workFile := filepath.Join(repo, "work.nix")
			if err := os.WriteFile(workFile, []byte(`builtins.map (x: x) (builtins.genList (i: i) 20)`), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun("add", "work.nix")
			gitRun("commit", "-m", "good")
			if err := os.WriteFile(workFile, []byte(`builtins.foldl' (acc: x: acc ++ [ x ]) [ ] (builtins.genList (i: i) 40)`), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun("add", "work.nix")
			gitRun("commit", "-m", "bad")
			if code := run([]string{"bisect", "-repo", repo, "-good", "HEAD~1", "-bad", "HEAD", "-file", "work.nix", "-metric", "calls", "-format", "json"}); code != 0 {
				t.Fatalf("bisect exited %d", code)
			}
		}
	}

	// Live iets scale & duel smoke tests (guarded on iets / nix).
	if _, err := exec.LookPath("iets"); err == nil {
		if code := run([]string{"scale", "-workers", "1,2", "-runs", "1", "-format", "json", "-expr", "builtins.length (builtins.genList (i: i) 50)"}); code != 0 {
			t.Fatalf("scale exited %d", code)
		}
		if _, err := exec.LookPath("nix"); err == nil {
			if code := run([]string{"duel", "-runs", "1", "-format", "json", "-expr", "1 + 1"}); code != 0 {
				t.Fatalf("duel exited %d", code)
			}
		}
	}
}

func TestCLIWave2SubcommandsAndFlags(t *testing.T) {
	// Help & version flags for Wave 2 subcommands should exit 0.
	for _, args := range [][]string{
		{"optimize", "-h"},
		{"autotune", "-h"},
		{"mcp", "-h"},
		{"mcp", "-version"},
		{"lsp", "-h"},
		{"lsp", "-version"},
	} {
		if code := run(args); code != 0 {
			t.Fatalf("%v exited %d", args, code)
		}
	}

	// Argument validation error paths (exit 2, no external binaries needed).
	badInvocations := [][]string{
		{"optimize", "-superopt", "-superopt-target", "invalid", "-expr", "1 + 1"},
		{"autotune"},
		{"autotune", "-target", "invalid", "-file", "nonexistent.nix"},
		{"lsp", "-target", "invalid"},
	}
	for _, args := range badInvocations {
		if code := run(args); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d", args, code)
		}
	}

	// Live optimize -superopt & autotune -dry-run smoke tests (guarded on nix).
	if _, err := exec.LookPath("nix"); err == nil {
		tmp := t.TempDir()
		slowFile := filepath.Join(tmp, "slow.nix")
		src := `let xs = builtins.genList (i: i) 60; in builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] xs`
		if err := os.WriteFile(slowFile, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if code := run([]string{"optimize", "-superopt", "-superopt-target", "nix", "-format", "json", "-file", slowFile}); code != 0 {
			t.Fatalf("optimize -superopt exited %d", code)
		}
		if code := run([]string{"autotune", "-dry-run", "-runs", "1", "-format", "json", "-file", slowFile}); code != 0 {
			t.Fatalf("autotune -dry-run exited %d", code)
		}
		after, err := os.ReadFile(slowFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != src {
			t.Fatalf("autotune -dry-run modified %s", slowFile)
		}
	}
}
