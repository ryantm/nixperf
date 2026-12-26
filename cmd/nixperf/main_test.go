package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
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

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	code := fn()
	_ = w.Close()
	os.Stdout = origStdout
	<-done
	_ = r.Close()
	return code, buf.String()
}

func TestCLIWave5LintConfigPresetsRichDiffAndPGO(t *testing.T) {
	// 1. Config + overrides + CLI precedence
	tmp := t.TempDir()
	badFile := filepath.Join(tmp, "bad.nix")
	badSrc := "xs: builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [] xs\n"
	if err := os.WriteFile(badFile, []byte(badSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "nixperf.toml")
	cfgSrc := `
preset = "minimal"
fail_on = "none"
color = "never"
`
	if err := os.WriteFile(cfgPath, []byte(cfgSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Config sets fail_on = "none", so exit code should be 0 even with PERF001 error.
	code, out := captureStdout(t, func() int {
		return run([]string{"lint", "-config", cfgPath, "-format", "rich", badFile})
	})
	if code != 0 {
		t.Fatalf("expected exit 0 with config fail_on=none, got %d\nout:\n%s", code, out)
	}
	if !strings.Contains(out, "PERF001") || !strings.Contains(out, "-->") || strings.Contains(out, "\x1b[") {
		t.Fatalf("unexpected rich output (expected PERF001, -->, no ANSI):\n%s", out)
	}

	// Explicit CLI -fail-on error overrides config fail_on = "none".
	if code := run([]string{"lint", "-config", cfgPath, "-fail-on", "error", "-format", "rich", "-color", "never", badFile}); code != 1 {
		t.Fatalf("expected CLI -fail-on error to override config and exit 1, got %d", code)
	}

	// 2. All curated presets + invalid preset error path
	for _, p := range []string{"strict", "recommended", "minimal", "iets", "nixos"} {
		code, out := captureStdout(t, func() int {
			return run([]string{"lint", "-no-config", "-preset", p, "-fail-on", "none", "-format", "text", badFile})
		})
		if code != 0 {
			t.Fatalf("lint -preset %s exited %d", p, code)
		}
		if p == "iets" && !strings.Contains(out, "[iets-amplified]") {
			t.Fatalf("expected [iets-amplified] annotation for -preset iets, got:\n%s", out)
		}
	}
	if code := run([]string{"lint", "-no-config", "-preset", "bogus", badFile}); code != 2 {
		t.Fatalf("expected exit 2 for unknown preset, got %d", code)
	}

	// 3. Profile-guided lint (-profile)
	profPath := filepath.Join(tmp, "prof.json")
	prof := &profile.ProfileResult{
		WorkDir: tmp,
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 100,
			UserHotspots: []profile.HotspotEntry{
				{File: badFile, NormFile: "bad.nix", Line: 1, InclPct: 42.5, SelfPct: 42.5},
			},
		},
	}
	profBytes, err := json.Marshal(prof)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profPath, profBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	code, out = captureStdout(t, func() int {
		return run([]string{"lint", "-no-config", "-profile", profPath, "-suppress-cold-info=true", "-fail-on", "none", "-format", "text", badFile})
	})
	if code != 0 {
		t.Fatalf("lint -profile exited %d", code)
	}
	if !strings.Contains(out, "[HOT 42.5%]") {
		t.Fatalf("expected [HOT 42.5%%] in PGO lint output, got:\n%s", out)
	}

	// 4. Git diff ratcheting (-diff-only and -new-from-rev)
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
			if gOut, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, gOut)
			}
		}
		gitRun("init")
		oldFile := filepath.Join(repo, "old.nix")
		if err := os.WriteFile(oldFile, []byte("xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun("add", "old.nix")
		gitRun("commit", "-m", "initial")

		// No working-tree changes -> -diff-only should report 0 findings and exit 0.
		code, out = captureStdout(t, func() int {
			return run([]string{"lint", "-no-config", "-diff-only", repo})
		})
		if code != 0 {
			t.Fatalf("expected exit 0 with clean working tree and -diff-only, got %d\nout:\n%s", code, out)
		}

		// Add a second commit with a new pathological file, then check -new-from-rev HEAD~1.
		newFile := filepath.Join(repo, "new.nix")
		if err := os.WriteFile(newFile, []byte("xs: builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [] xs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun("add", "new.nix")
		gitRun("commit", "-m", "add new")

		code, out = captureStdout(t, func() int {
			return run([]string{"lint", "-no-config", "-new-from-rev", "HEAD~1", repo})
		})
		if code != 1 {
			t.Fatalf("expected exit 1 with -new-from-rev HEAD~1, got %d\nout:\n%s", code, out)
		}
		if !strings.Contains(out, "new.nix") || strings.Contains(out, "old.nix") {
			t.Fatalf("expected only new.nix in -new-from-rev output, got:\n%s", out)
		}
	}
}

func TestCLIWave5CompareHTMLAndProfileExports(t *testing.T) {
	tmp := t.TempDir()
	basePath := filepath.Join(tmp, "base.json")
	candPath := filepath.Join(tmp, "cand.json")

	base := &profile.ProfileResult{
		Command: []string{"nix", "eval", "--expr", "base"},
		WallMs:  120.0,
		Process: profile.ProcessMetrics{UserCPUMs: 100.0, SysCPUMs: 15.0, PeakRSSBytes: 50 * 1024 * 1024},
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 100,
			TopInclusive: []profile.HotspotEntry{
				{Display: "foo", NormFile: "a.nix", Line: 10, InclSamples: 80, InclPct: 80.0},
			},
		},
	}
	cand := &profile.ProfileResult{
		Command: []string{"nix", "eval", "--expr", "cand"},
		WallMs:  60.0,
		Process: profile.ProcessMetrics{UserCPUMs: 50.0, SysCPUMs: 8.0, PeakRSSBytes: 35 * 1024 * 1024},
		Flamegraph: &profile.FlamegraphSummary{
			TotalSamples: 50,
			TopInclusive: []profile.HotspotEntry{
				{Display: "foo", NormFile: "a.nix", Line: 10, InclSamples: 30, InclPct: 60.0},
			},
		},
	}
	for p, r := range map[string]*profile.ProfileResult{basePath: base, candPath: cand} {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code, htmlOut := captureStdout(t, func() int {
		return run([]string{"compare", "-format", "html", basePath, candPath})
	})
	if code != 0 {
		t.Fatalf("compare -format html exited %d", code)
	}
	if !strings.Contains(htmlOut, "<!DOCTYPE html>") {
		t.Fatalf("expected HTML doctype from compare -format html, got %q", htmlOut[:min(len(htmlOut), 120)])
	}

	// Guarded profile -format speedscope and -format firefox tests.
	if _, err := exec.LookPath("nix"); err == nil {
		ssOut := filepath.Join(tmp, "profile.speedscope.json")
		if code := run([]string{"profile", "-format", "speedscope", "-out", ssOut, "-expr", "1 + 1"}); code != 0 {
			t.Fatalf("profile -format speedscope exited %d", code)
		}
		raw, err := os.ReadFile(ssOut)
		if err != nil {
			t.Fatalf("read speedscope: %v", err)
		}
		if !strings.Contains(string(raw), "speedscope.app") {
			t.Fatalf("expected speedscope schema in output, got %q", string(raw[:min(len(raw), 120)]))
		}

		ffOut := filepath.Join(tmp, "profile.firefox.json")
		if code := run([]string{"profile", "-format", "firefox", "-out", ffOut, "-expr", "1 + 1"}); code != 0 {
			t.Fatalf("profile -format firefox exited %d", code)
		}
		raw, err = os.ReadFile(ffOut)
		if err != nil {
			t.Fatalf("read firefox profile: %v", err)
		}
		if !strings.Contains(string(raw), `"threads"`) {
			t.Fatalf("expected Firefox Profiler threads JSON, got %q", string(raw[:min(len(raw), 120)]))
		}
	}
}
