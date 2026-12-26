package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestCLIWave7HelpServeAndConsolidatedFlags(t *testing.T) {
	// 1. Grouped top-level help contains the 3 clean sections.
	code, helpOut := captureStdout(t, func() int {
		return run([]string{"--help"})
	})
	if code != 0 {
		t.Fatalf("--help exited %d", code)
	}
	for _, section := range []string{"Core Workflow:", "Inspect & Fix:", "Editor, Agent & Reference:"} {
		if !strings.Contains(helpOut, section) {
			t.Fatalf("expected %q in --help output:\n%s", section, helpOut)
		}
	}

	// 2. `nixperf help <command>` works for all commands, subcommands, and aliases.
	for _, helpArgs := range [][]string{
		{"help"},
		{"help", "help"},
		{"help", "lint"},
		{"help", "profile"},
		{"help", "optimize"},
		{"help", "compare"},
		{"help", "complexity"},
		{"help", "superopt"},
		{"help", "graph"},
		{"help", "serve"},
		{"help", "serve", "mcp"},
		{"help", "serve", "lsp"},
		{"help", "rules"},
		{"help", "version"},
		{"help", "scale"},
		{"help", "duel"},
		{"help", "bisect"},
		{"help", "autotune"},
		{"help", "mcp"},
		{"help", "lsp"},
	} {
		if code := run(helpArgs); code != 0 {
			t.Fatalf("%v exited %d, want 0", helpArgs, code)
		}
	}
	if code := run([]string{"help", "nonexistent"}); code != 2 {
		t.Fatalf("help nonexistent exited %d, want 2", code)
	}

	// 3. `nixperf serve` umbrella and exact alias parity with `mcp` / `lsp`.
	if code := run([]string{"serve", "-h"}); code != 0 {
		t.Fatalf("serve -h exited %d, want 0", code)
	}
	if code := run([]string{"serve", "mcp", "-h"}); code != 0 {
		t.Fatalf("serve mcp -h exited %d, want 0", code)
	}
	if code := run([]string{"serve", "lsp", "-h"}); code != 0 {
		t.Fatalf("serve lsp -h exited %d, want 0", code)
	}
	if code := run([]string{"serve"}); code != 2 {
		t.Fatalf("serve (no args) exited %d, want 2", code)
	}
	if code := run([]string{"serve", "unknown"}); code != 2 {
		t.Fatalf("serve unknown exited %d, want 2", code)
	}
	if code := run([]string{"serve", "lsp", "-target", "invalid"}); code != 2 {
		t.Fatalf("serve lsp -target invalid exited %d, want 2", code)
	}

	c1, mcpDirect := captureStdout(t, func() int { return run([]string{"mcp", "-version"}) })
	c2, mcpServe := captureStdout(t, func() int { return run([]string{"serve", "mcp", "-version"}) })
	if c1 != 0 || c2 != 0 || mcpDirect != mcpServe || !strings.Contains(mcpServe, "nixperf mcp") {
		t.Fatalf("mcp vs serve mcp version mismatch: c1=%d c2=%d direct=%q serve=%q", c1, c2, mcpDirect, mcpServe)
	}

	c1, lspDirect := captureStdout(t, func() int { return run([]string{"lsp", "-version"}) })
	c2, lspServe := captureStdout(t, func() int { return run([]string{"serve", "lsp", "-version"}) })
	if c1 != 0 || c2 != 0 || lspDirect != lspServe || !strings.Contains(lspServe, "nixperf lsp") {
		t.Fatalf("lsp vs serve lsp version mismatch: c1=%d c2=%d direct=%q serve=%q", c1, c2, lspDirect, lspServe)
	}

	// 4. Consolidated flags on Core 5 commands: -h and validation error parity.
	for _, helpArgs := range [][]string{
		{"profile", "-scale", "-h"},
		{"compare", "-duel", "-h"},
		{"optimize", "-autotune", "-h"},
		{"complexity", "-bisect", "-h"},
	} {
		if code := run(helpArgs); code != 0 {
			t.Fatalf("%v exited %d, want 0", helpArgs, code)
		}
	}

	badConsolidated := [][]string{
		{"profile", "-evaluator", "invalid", "-expr", "1 + 1"},
		{"profile", "-scale"},
		{"profile", "-scale=0,-1", "-expr", "1 + 1"},
		{"compare", "-duel"},
		{"compare", "-duel=bogus"},
		{"optimize", "-evaluator", "invalid", "-expr", "1 + 1"},
		{"optimize", "-autotune"},
		{"optimize", "-autotune", "-target", "invalid", "-file", "x.nix"},
		{"optimize", "-autotune=bogus"},
		{"complexity", "-evaluator", "invalid", "-expr", "n: n"},
		{"complexity", "-bisect"},
		{"complexity", "-bisect", "-good", "HEAD~1"},
		{"complexity", "-bisect=bogus"},
	}
	for _, args := range badConsolidated {
		if code := run(args); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d", args, code)
		}
	}

	// 5. Live parity smoke tests for consolidated flags (guarded by tool availability).
	if _, err := exec.LookPath("nix"); err == nil {
		tmp := t.TempDir()
		slowFile := filepath.Join(tmp, "slow.nix")
		src := `let xs = builtins.genList (i: i) 40; in builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] xs`
		if err := os.WriteFile(slowFile, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if code := run([]string{"optimize", "-autotune", "-dry-run", "-runs", "1", "-format", "json", "-file", slowFile}); code != 0 {
			t.Fatalf("optimize -autotune -dry-run exited %d", code)
		}
		after, err := os.ReadFile(slowFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != src {
			t.Fatalf("optimize -autotune -dry-run modified %s", slowFile)
		}
	}

	if _, err := exec.LookPath("iets"); err == nil {
		if code := run([]string{"profile", "-scale", "1,2", "-runs", "1", "-format", "json", "-expr", "builtins.length (builtins.genList (i: i) 40)"}); code != 0 {
			t.Fatalf("profile -scale 1,2 exited %d", code)
		}
		if _, err := exec.LookPath("nix"); err == nil {
			if code := run([]string{"compare", "-duel", "-runs", "1", "-format", "json", "-expr", "1 + 1"}); code != 0 {
				t.Fatalf("compare -duel exited %d", code)
			}
		}
	}
}

func TestFlagHelpers(t *testing.T) {
	if ev, err := validateEvaluator(""); err != nil || ev != "nix" {
		t.Fatalf("validateEvaluator('') = %q, %v", ev, err)
	}
	if ev, err := validateEvaluator(" IETS "); err != nil || ev != "iets" {
		t.Fatalf("validateEvaluator(' IETS ') = %q, %v", ev, err)
	}
	if _, err := validateEvaluator("invalid"); err == nil {
		t.Fatal("expected error for invalid evaluator")
	}

	if tgt, err := validateTarget("target", " BOTH "); err != nil || tgt != "both" {
		t.Fatalf("validateTarget = %q, %v", tgt, err)
	}
	if _, err := validateTarget("target", "other"); err == nil {
		t.Fatal("expected error for invalid target")
	}

	sizes, err := parseSizeList("10, 20, 40", "size")
	if err != nil || len(sizes) != 3 || sizes[0] != 10 || sizes[2] != 40 {
		t.Fatalf("parseSizeList = %v, %v", sizes, err)
	}
	for _, bad := range []string{"", "0", "-5", "10,abc"} {
		if _, err := parseSizeList(bad, "size"); err == nil {
			t.Fatalf("expected parseSizeList(%q) to fail", bad)
		}
	}

	// Mode flag extraction with optional worker list and `--` preservation.
	ok, val, rest := extractModeFlag([]string{"-scale", "1,2,4", "-runs", "2", "--", "--extra"}, "scale", looksLikeSizeList)
	if !ok || val != "1,2,4" || strings.Join(rest, " ") != "-runs 2 -- --extra" {
		t.Fatalf("extractModeFlag positional: ok=%v val=%q rest=%v", ok, val, rest)
	}
	ok, val, rest = extractModeFlag([]string{"-scale", ".#attr"}, "scale", looksLikeSizeList)
	if !ok || val != "" || strings.Join(rest, " ") != ".#attr" {
		t.Fatalf("extractModeFlag installable: ok=%v val=%q rest=%v", ok, val, rest)
	}
	ok, _, _ = extractModeFlag([]string{"-expr", "-scale"}, "scale", looksLikeSizeList)
	if ok {
		t.Fatal("expected -scale after -expr to be treated as value of -expr, not mode flag")
	}
}

func TestCLIWave8IntegratedEngines(t *testing.T) {
	// 1. Top-level --help has 3 clean groups including refactor and closure + cost alias.
	code, helpOut := captureStdout(t, func() int {
		return run([]string{"--help"})
	})
	if code != 0 {
		t.Fatalf("--help exited %d", code)
	}
	for _, want := range []string{"Core Workflow:", "Inspect & Fix:", "Editor, Agent & Reference:", "refactor", "closure", "'cost'"} {
		if !strings.Contains(helpOut, want) {
			t.Fatalf("expected %q in --help:\n%s", want, helpOut)
		}
	}

	// 2. Help subcommands for new commands & aliases.
	for _, helpArgs := range [][]string{
		{"help", "refactor"},
		{"help", "closure"},
		{"help", "cost"},
		{"refactor", "-h"},
		{"closure", "-h"},
		{"cost", "-h"},
	} {
		if code := run(helpArgs); code != 0 {
			t.Fatalf("%v exited %d, want 0", helpArgs, code)
		}
	}

	// 3. Argument validation errors (exit 2, offline).
	for _, bad := range [][]string{
		{"lint", "-watch", "-stdin"},
		{"lint", "-watch", "-watch-interval", "0s", "."},
		{"refactor", "-format", "invalid", t.TempDir()},
		{"closure"},
		{"closure", "-evaluator", "invalid", "-expr", "1"},
		{"closure", "-bloat-kb", "-1", "-expr", "1"},
		{"closure", "-top", "0", "-expr", "1"},
		{"closure", "-max-nodes", "0", "-expr", "1"},
		{"profile", "-dual", "-evaluator", "nix", "-expr", "1 + 1"},
		{"profile", "-dual", "-format", "pprof", "-expr", "1 + 1"},
		{"cost", "-format", "invalid", "-expr", "1 + 1"},
	} {
		if code := run(bad); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d", bad, code)
		}
	}

	// 4. lint -cache cold + warm run (verify cache hit stats & valid JSON/SARIF stdout).
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "cache")
	nixFile := filepath.Join(tmp, "sample.nix")
	if err := os.WriteFile(nixFile, []byte("xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, outCold := captureStdout(t, func() int {
		return run([]string{"lint", "-no-config", "-cache", "-cache-dir", cacheDir, "-fail-on", "none", "-format", "text", nixFile})
	})
	if code != 0 || !strings.Contains(outCold, "Cache: 0/1 file(s) hit") {
		t.Fatalf("cold lint -cache: code=%d out=%q", code, outCold)
	}
	code, outWarm := captureStdout(t, func() int {
		return run([]string{"lint", "-no-config", "-cache", "-cache-dir", cacheDir, "-fail-on", "none", "-format", "text", nixFile})
	})
	if code != 0 || !strings.Contains(outWarm, "Cache: 1/1 file(s) hit") {
		t.Fatalf("warm lint -cache: code=%d out=%q", code, outWarm)
	}
	// JSON stdout must remain valid JSON even when -cache is enabled!
	code, outJSON := captureStdout(t, func() int {
		return run([]string{"lint", "-no-config", "-cache", "-cache-dir", cacheDir, "-fail-on", "none", "-format", "json", nixFile})
	})
	if code != 0 {
		t.Fatalf("lint -cache -format json exited %d", code)
	}
	var lintJSON map[string]any
	if err := json.Unmarshal([]byte(outJSON), &lintJSON); err != nil {
		t.Fatalf("lint -cache -format json broke JSON stdout: %v\n%s", err, outJSON)
	}
	// LLM metadata includes cache stats.
	code, outLLM := captureStdout(t, func() int {
		return run([]string{"lint", "-no-config", "-cache", "-cache-dir", cacheDir, "-fail-on", "none", "-format", "llm", nixFile})
	})
	if code != 0 || !strings.Contains(outLLM, "- **Cache**: 1/1 file(s) hit") {
		t.Fatalf("lint -cache -format llm missing cache metadata: code=%d out=%q", code, outLLM)
	}

	// 5. lint -watch exits cleanly on context cancellation.
	watchCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	code, watchOut := captureStdout(t, func() int {
		return cmdLintWithContext(watchCtx, []string{"-no-config", "-watch", "-watch-interval", "40ms", "-cache-dir", cacheDir, "-fail-on", "none", "-format", "text", nixFile})
	})
	if code != 0 || !strings.Contains(watchOut, "PERF001") {
		t.Fatalf("lint -watch: code=%d out=%q", code, watchOut)
	}

	// 6. complexity -static and `cost` alias (offline, zero evaluator required).
	code, staticOut := captureStdout(t, func() int {
		return run([]string{"complexity", "-static", "-format", "llm", "-expr", "xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs"})
	})
	if code != 0 || !strings.Contains(staticOut, "quadratic_fold") {
		t.Fatalf("complexity -static: code=%d out=%q", code, staticOut)
	}
	code, costJSON := captureStdout(t, func() int {
		return run([]string{"cost", "-format", "json", "-fail-superlinear", nixFile})
	})
	if code != 1 {
		t.Fatalf("expected cost -fail-superlinear exit 1 on quadratic file, got %d\n%s", code, costJSON)
	}
	var costObj map[string]any
	if err := json.Unmarshal([]byte(costJSON), &costObj); err != nil {
		t.Fatalf("cost -format json invalid: %v", err)
	}

	// 7. refactor subcommand (dry-run + apply + strictly advisory flake.lock never modifies flake.nix).
	refDir := t.TempDir()
	refFile := filepath.Join(refDir, "hoist.nix")
	refSrc := "lib: xs: builtins.map (x: lib.strings.toUpper (lib.strings.trim x)) xs\n"
	if err := os.WriteFile(refFile, []byte(refSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	flakeNix := filepath.Join(refDir, "flake.nix")
	flakeSrc := "{ inputs.nixpkgs.url = \"github:NixOS/nixpkgs\"; outputs = _: {}; }\n"
	if err := os.WriteFile(flakeNix, []byte(flakeSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	flakeLock := filepath.Join(refDir, "flake.lock")
	lockSrc := `{
  "version": 7,
  "root": "root",
  "nodes": {
    "root": { "inputs": { "nixpkgs": "nixpkgs", "other": "other" } },
    "nixpkgs": { "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "1111111111111111111111111111111111111111", "lastModified": 1700000000 } },
    "other": { "inputs": { "nixpkgs": "nixpkgs_2" }, "locked": { "type": "github", "owner": "foo", "repo": "bar", "rev": "2222222222222222222222222222222222222222", "lastModified": 1700000000 } },
    "nixpkgs_2": { "locked": { "type": "github", "owner": "NixOS", "repo": "nixpkgs", "rev": "3333333333333333333333333333333333333333", "lastModified": 1690000000 } }
  }
}`
	if err := os.WriteFile(flakeLock, []byte(lockSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	code, refDryOut := captureStdout(t, func() int {
		return run([]string{"refactor", "-format", "llm", refDir})
	})
	if code != 0 || !strings.Contains(refDryOut, "PERF112") || !strings.Contains(refDryOut, "Advisory Only") {
		t.Fatalf("refactor dry-run: code=%d out=%q", code, refDryOut)
	}
	if got, _ := os.ReadFile(refFile); string(got) != refSrc {
		t.Fatalf("refactor dry-run modified %s", refFile)
	}
	code, refApplyOut := captureStdout(t, func() int {
		return run([]string{"refactor", "-apply", "-format", "text", refDir})
	})
	if code != 0 || !strings.Contains(refApplyOut, "mode=applied") {
		t.Fatalf("refactor -apply: code=%d out=%q", code, refApplyOut)
	}
	if got, _ := os.ReadFile(refFile); string(got) == refSrc {
		t.Fatalf("expected refactor -apply to update %s", refFile)
	}
	if got, _ := os.ReadFile(flakeNix); string(got) != flakeSrc {
		t.Fatalf("HARD CONSTRAINT VIOLATED: refactor -apply modified flake.nix")
	}

	// 8. closure subcommand (offline synthetic .drv across all 4 formats + blast radius).
	drvDir := t.TempDir()
	drvPath := filepath.Join(drvDir, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-app-1.0.drv")
	drvContent := `Derive([("out","/nix/store/11111111111111111111111111111111-app-1.0","","")],[],["/nix/store/44444444444444444444444444444444-my-src"],"x86_64-linux","/bin/sh",["-c","echo hi"],[("bigScript","` + strings.Repeat("a", 2048) + `"),("name","app-1.0")])`
	if err := os.WriteFile(drvPath, []byte(drvContent), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, fmtName := range []string{"llm", "json", "mermaid", "html"} {
		code, cOut := captureStdout(t, func() int {
			return run([]string{"closure", "-drv", drvPath, "-blast-radius", "my-src", "-bloat-kb", "1", "-format", fmtName})
		})
		if code != 0 {
			t.Fatalf("closure -format %s exited %d", fmtName, code)
		}
		if fmtName == "json" {
			var obj map[string]any
			if err := json.Unmarshal([]byte(cOut), &obj); err != nil {
				t.Fatalf("closure -format json invalid: %v", err)
			}
		} else if fmtName == "mermaid" && !strings.HasPrefix(cOut, "flowchart LR") {
			t.Fatalf("closure -format mermaid unexpected output: %q", cOut)
		} else if fmtName == "html" && !strings.Contains(cOut, "<!DOCTYPE html>") {
			t.Fatalf("closure -format html missing doctype")
		}
	}

	// 9. Live profile -format pprof & -live (guarded on nix-instantiate).
	if _, err := exec.LookPath("nix-instantiate"); err == nil {
		pprofOut := filepath.Join(tmp, "eval.pb.gz")
		if code := run([]string{"profile", "-instantiate", "-live", "-format", "pprof", "-out", pprofOut, "-expr", "builtins.length (builtins.genList (i: i) 50)"}); code != 0 {
			t.Fatalf("profile -format pprof exited %d", code)
		}
		raw, err := os.ReadFile(pprofOut)
		if err != nil {
			t.Fatalf("read pprof: %v", err)
		}
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("pprof output is not valid gzip: %v", err)
		}
		pb, err := io.ReadAll(gr)
		_ = gr.Close()
		if err != nil || len(pb) == 0 {
			t.Fatalf("pprof gzip payload empty or unreadable: err=%v len=%d", err, len(pb))
		}
	}

	// 10. Live profile -dual (guarded on iets).
	if _, err := exec.LookPath("iets"); err == nil {
		code, dualJSON := captureStdout(t, func() int {
			return run([]string{"profile", "-dual", "-format", "json", "-expr", "builtins.length (builtins.genList (i: i) 100)"})
		})
		if code != 0 {
			t.Fatalf("profile -dual exited %d", code)
		}
		var dualObj map[string]any
		if err := json.Unmarshal([]byte(dualJSON), &dualObj); err != nil {
			t.Fatalf("profile -dual json invalid: %v", err)
		}
	}
}

func TestCLIWave11OptimizeHTMLDuelArgsAndStaticInterproc(t *testing.T) {
	// 1. expandExtraArgs supports both space-separated flag strings and repeatable flags (plus quotes).
	gotSingle := expandExtraArgs([]string{"--lint absolute-path-in-drv=off"})
	if len(gotSingle) != 2 || gotSingle[0] != "--lint" || gotSingle[1] != "absolute-path-in-drv=off" {
		t.Fatalf("expandExtraArgs single string = %#v", gotSingle)
	}
	gotRepeat := expandExtraArgs([]string{"--option warn-dirty false", "--argstr msg 'hello world'", "--impure"})
	wantRepeat := []string{"--option", "warn-dirty", "false", "--argstr", "msg", "hello world", "--impure"}
	if strings.Join(gotRepeat, "|") != strings.Join(wantRepeat, "|") {
		t.Fatalf("expandExtraArgs repeatable = %#v, want %#v", gotRepeat, wantRepeat)
	}

	// extractModeFlag respects -nix-args and -iets-args as known value flags.
	if ok, _, _ := extractModeFlag([]string{"-iets-args", "-duel"}, "duel", nil); ok {
		t.Fatal("expected -duel after -iets-args to be treated as flag value, not mode flag")
	}
	if ok, _, rest := extractModeFlag([]string{"-duel", "-nix-args", "--option warn-dirty false", "-iets-args", "--lint absolute-path-in-drv=off", "-expr", "1 + 1"}, "duel", nil); !ok || len(rest) != 6 {
		t.Fatalf("extractModeFlag duel with extra args: ok=%v rest=%#v", ok, rest)
	}

	// 2. Whole-repo inter-procedural complexity -static (cross-file O(N^3) + NixOS static findings; offline).
	repoDir := t.TempDir()
	aSrc := `{
  quad = xs: builtins.foldl' (acc: x: acc ++ [ x ]) [] xs;
}
`
	bSrc := `let
  a = import ./a.nix;
in
{
  runQuad = groups: map (g: a.quad g) groups;
}
`
	modSrc := `{ config, lib, pkgs, ... }:
{
  options.services.demo.enable = lib.mkEnableOption "demo";
  config = lib.optionalAttrs config.services.demo.enable {
    environment.systemPackages = [ pkgs.hello ];
  };
}
`
	for name, content := range map[string]string{"a.nix": aSrc, "b.nix": bSrc, "mod.nix": modSrc} {
		if err := os.WriteFile(filepath.Join(repoDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	code, staticJSON := captureStdout(t, func() int {
		return run([]string{"complexity", "-static", "-format", "json", "-fail-superlinear", repoDir})
	})
	if code != 1 {
		t.Fatalf("expected complexity -static -fail-superlinear exit 1, got %d\n%s", code, staticJSON)
	}
	var staticRep struct {
		Findings []struct {
			Kind         string   `json:"kind"`
			BigO         string   `json:"big_o"`
			FunctionName string   `json:"function_name"`
			CallChain    []string `json:"call_chain"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(staticJSON), &staticRep); err != nil {
		t.Fatalf("invalid complexity -static json: %v\n%s", err, staticJSON)
	}
	foundCrossFile := false
	foundNixOS := false
	for _, f := range staticRep.Findings {
		if f.Kind == "cross_file_superlinear" && f.BigO == "O(N^3)" && f.FunctionName == "runQuad" {
			foundCrossFile = true
		}
		if f.Kind == "nixos_unconditional_eval" {
			foundNixOS = true
		}
	}
	if !foundCrossFile {
		t.Fatalf("expected cross_file_superlinear O(N^3) finding for runQuad, got: %+v", staticRep.Findings)
	}
	if !foundNixOS {
		t.Fatalf("expected nixos_unconditional_eval finding for mod.nix, got: %+v", staticRep.Findings)
	}

	code, staticLLM := captureStdout(t, func() int {
		return run([]string{"complexity", "-static", "-format", "llm", repoDir})
	})
	if code != 0 || !strings.Contains(staticLLM, "cross_file_superlinear") || !strings.Contains(staticLLM, "nixos_unconditional_eval") {
		t.Fatalf("complexity -static llm missing expected sections: code=%d out=\n%s", code, staticLLM)
	}

	// 3. Live optimize -format html (Executive Performance Studio; guarded on nix).
	if _, err := exec.LookPath("nix"); err == nil {
		tmp := t.TempDir()
		slowFile := filepath.Join(tmp, "slow.nix")
		src := `let xs = builtins.genList (i: i) 40; in builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] xs`
		if err := os.WriteFile(slowFile, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		htmlOut := filepath.Join(tmp, "studio.html")
		if code := run([]string{"optimize", "-format", "html", "-out", htmlOut, "-file", slowFile}); code != 0 {
			t.Fatalf("optimize -format html -out exited %d", code)
		}
		raw, err := os.ReadFile(htmlOut)
		if err != nil {
			t.Fatalf("read optimize html: %v", err)
		}
		htmlStr := string(raw)
		for _, want := range []string{"<!DOCTYPE html>", "Executive Overview", "Lint &amp; Fixes"} {
			if !strings.Contains(htmlStr, want) {
				t.Fatalf("optimize -format html missing %q (len=%d)", want, len(htmlStr))
			}
		}

		// Also verify stdout output when -out is omitted.
		code, stdoutHTML := captureStdout(t, func() int {
			return run([]string{"optimize", "-format", "html", "-file", slowFile})
		})
		if code != 0 || !strings.Contains(stdoutHTML, "<!DOCTYPE html>") {
			t.Fatalf("optimize -format html stdout: code=%d len=%d", code, len(stdoutHTML))
		}
	}

	// 4. Live duel / compare -duel with -nix-args, -iets-args, and non-zero exit on EvalFailed.
	if _, err := exec.LookPath("nix"); err == nil {
		if _, err := exec.LookPath("iets"); err == nil {
			code, duelJSON := captureStdout(t, func() int {
				return run([]string{
					"compare", "-duel",
					"-runs", "1",
					"-format", "json",
					"-nix-args", "--option warn-dirty false",
					"-iets-args", "--lint absolute-path-in-drv=off",
					"-expr", "1 + 1",
				})
			})
			if code != 0 {
				t.Fatalf("compare -duel with -nix-args/-iets-args exited %d\n%s", code, duelJSON)
			}
			var duelObj map[string]any
			if err := json.Unmarshal([]byte(duelJSON), &duelObj); err != nil {
				t.Fatalf("invalid duel json: %v\n%s", err, duelJSON)
			}
			if eq, _ := duelObj["output_equivalent"].(bool); !eq {
				t.Fatalf("expected output_equivalent=true, got %#v", duelObj["output_equivalent"])
			}

			// EvalFailed must print the formatted report (including stderr) AND exit 1.
			code, failLLM := captureStdout(t, func() int {
				return run([]string{"duel", "-runs", "1", "-format", "llm", "-expr", `throw "wave11-boom"`})
			})
			if code != 1 {
				t.Fatalf("expected duel EvalFailed exit 1, got %d\n%s", code, failLLM)
			}
			if !strings.Contains(failLLM, "wave11-boom") || !strings.Contains(failLLM, "Evaluator Failure") {
				t.Fatalf("expected stderr and Evaluator Failure banner in duel report, got:\n%s", failLLM)
			}
		}
	}
}

func TestCLIWave13BuildCommands(t *testing.T) {
	// 1. Help & top-level usage include `build` under Core Workflow with 3 clean sections.
	code, helpOut := captureStdout(t, func() int {
		return run([]string{"--help"})
	})
	if code != 0 {
		t.Fatalf("--help exited %d", code)
	}
	for _, want := range []string{"Core Workflow:", "Inspect & Fix:", "Editor, Agent & Reference:", "  build "} {
		if !strings.Contains(helpOut, want) {
			t.Fatalf("expected %q in --help:\n%s", want, helpOut)
		}
	}
	if code := run([]string{"help", "build"}); code != 0 {
		t.Fatalf("help build exited %d, want 0", code)
	}
	if code := run([]string{"build", "-h"}); code != 0 {
		t.Fatalf("build -h exited %d, want 0", code)
	}
	// Missing target and invalid flags exit 2.
	for _, bad := range [][]string{
		{"build"},
		{"build", "-plan-only"},
		{"build", "-evaluator", "bogus", "-plan-only", "-expr", "1"},
		{"build", "-top", "0", "-from-log", "nope.log"},
		{"build", "-format", "xml", "-from-log", "nope.log"},
	} {
		if code := run(bad); code != 2 {
			t.Fatalf("expected exit 2 for %v, got %d", bad, code)
		}
	}

	tmp := t.TempDir()

	// 2. `nixperf build -from-log` across all 4 formats: llm, json, html, trace.
	log1Path := filepath.Join(tmp, "build1.log")
	log1 := strings.Join([]string{
		`@nix {"action":"start","id":1,"type":102,"text":"realising","timestamp":1700000000.0}`,
		`@nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-libfoo-1.0.drv","",1,1],"timestamp":1700000000.1}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["configurePhase"],"timestamp":1700000000.2}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["buildPhase"],"timestamp":1700000002.2}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["installPhase"],"timestamp":1700000008.2}`,
		`@nix {"action":"stop","id":2,"timestamp":1700000008.6}`,
		`@nix {"action":"start","id":3,"parent":1,"type":108,"fields":["/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-zlib-1.3","https://cache.nixos.org"],"timestamp":1700000000.1}`,
		`@nix {"action":"stop","id":3,"timestamp":1700000000.5}`,
		`@nix {"action":"stop","id":1,"timestamp":1700000008.7}`,
	}, "\n") + "\n"
	if err := os.WriteFile(log1Path, []byte(log1), 0o644); err != nil {
		t.Fatal(err)
	}

	code, llmOut := captureStdout(t, func() int {
		return run([]string{"build", "-from-log", log1Path, "-max-jobs", "4", "-format", "llm"})
	})
	if code != 0 || !strings.Contains(llmOut, "libfoo-1.0") || !strings.Contains(llmOut, "Weighted Critical Path") {
		t.Fatalf("build -from-log llm failed: code=%d\n%s", code, llmOut)
	}

	beforeJSONPath := filepath.Join(tmp, "before-build.json")
	if code := run([]string{"build", "-from-log", log1Path, "-max-jobs", "4", "-format", "json", "-out", beforeJSONPath}); code != 0 {
		t.Fatalf("build -from-log json exited %d", code)
	}
	beforeRaw, err := os.ReadFile(beforeJSONPath)
	if err != nil {
		t.Fatalf("read before-build.json: %v", err)
	}
	var buildObj map[string]any
	if err := json.Unmarshal(beforeRaw, &buildObj); err != nil {
		t.Fatalf("invalid build json: %v", err)
	}
	if buildObj["total_drvs"] == nil || buildObj["critical_path"] == nil {
		t.Fatalf("build json missing expected keys: %s", string(beforeRaw))
	}

	htmlOutPath := filepath.Join(tmp, "build.html")
	if code := run([]string{"build", "-from-log", log1Path, "-format", "html", "-out", htmlOutPath}); code != 0 {
		t.Fatalf("build -from-log html exited %d", code)
	}
	htmlBytes, err := os.ReadFile(htmlOutPath)
	if err != nil || !strings.Contains(string(htmlBytes), "<!DOCTYPE html>") || !strings.Contains(string(htmlBytes), "libfoo-1.0") {
		t.Fatalf("build -from-log html invalid: err=%v len=%d", err, len(htmlBytes))
	}

	traceOutPath := filepath.Join(tmp, "build.trace.json")
	if code := run([]string{"build", "-from-log", log1Path, "-format", "trace", "-out", traceOutPath}); code != 0 {
		t.Fatalf("build -from-log trace exited %d", code)
	}
	traceBytes, err := os.ReadFile(traceOutPath)
	if err != nil {
		t.Fatalf("read trace: %v", err)
	}
	var traceObj struct {
		TraceEvents []map[string]any `json:"traceEvents"`
	}
	if err := json.Unmarshal(traceBytes, &traceObj); err != nil || len(traceObj.TraceEvents) == 0 {
		t.Fatalf("invalid chrome trace output: err=%v events=%d", err, len(traceObj.TraceEvents))
	}

	// 3. `nixperf compare` auto-detects two BuildProfile JSONs (llm, json, and regression gate).
	log2Path := filepath.Join(tmp, "build2.log")
	log2 := strings.Join([]string{
		`@nix {"action":"start","id":1,"type":102,"text":"realising","timestamp":1700000000.0}`,
		`@nix {"action":"start","id":2,"parent":1,"type":105,"fields":["/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-libfoo-1.0.drv","",1,1],"timestamp":1700000000.1}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["configurePhase"],"timestamp":1700000000.2}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["buildPhase"],"timestamp":1700000001.2}`,
		`@nix {"action":"result","id":2,"type":104,"fields":["installPhase"],"timestamp":1700000003.2}`,
		`@nix {"action":"stop","id":2,"timestamp":1700000003.5}`,
		`@nix {"action":"start","id":3,"parent":1,"type":108,"fields":["/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-zlib-1.3","https://cache.nixos.org"],"timestamp":1700000000.1}`,
		`@nix {"action":"stop","id":3,"timestamp":1700000000.4}`,
		`@nix {"action":"stop","id":1,"timestamp":1700000003.6}`,
	}, "\n") + "\n"
	if err := os.WriteFile(log2Path, []byte(log2), 0o644); err != nil {
		t.Fatal(err)
	}
	afterJSONPath := filepath.Join(tmp, "after-build.json")
	if code := run([]string{"build", "-from-log", log2Path, "-format", "json", "-out", afterJSONPath}); code != 0 {
		t.Fatalf("build -from-log log2 json exited %d", code)
	}

	code, diffLLM := captureStdout(t, func() int {
		return run([]string{"compare", beforeJSONPath, afterJSONPath})
	})
	if code != 0 || !strings.Contains(diffLLM, "IMPROVED") || !strings.Contains(diffLLM, "libfoo-1.0") {
		t.Fatalf("compare build profiles llm failed: code=%d\n%s", code, diffLLM)
	}

	code, diffJSON := captureStdout(t, func() int {
		return run([]string{"compare", "-format", "json", beforeJSONPath, afterJSONPath})
	})
	if code != 0 {
		t.Fatalf("compare build profiles json failed: code=%d\n%s", code, diffJSON)
	}
	var diffObj map[string]any
	if err := json.Unmarshal([]byte(diffJSON), &diffObj); err != nil {
		t.Fatalf("compare build diff json invalid: %v\n%s", err, diffJSON)
	}
	if diffObj["verdict"] != "improved" {
		t.Fatalf("expected verdict=improved, got %v", diffObj["verdict"])
	}

	// Reversed comparison (faster -> slower) should trip -max-time-regression 10 with exit 1.
	code, _ = captureStdout(t, func() int {
		return run([]string{"compare", "-max-time-regression", "10", afterJSONPath, beforeJSONPath})
	})
	if code != 1 {
		t.Fatalf("expected compare build regression gate exit 1, got %d", code)
	}

	// 4. `nixperf closure -audit` on offline .drv fixture (llm & json).
	drvPath := filepath.Join(tmp, "cccccccccccccccccccccccccccccccc-serial-app-1.0.drv")
	drvContent := `Derive([("out","/nix/store/11111111111111111111111111111111-serial-app-1.0","","")],[],["/nix/store/44444444444444444444444444444444-src"],"x86_64-linux","/bin/sh",["-c","make"],[("buildPhase","make"),("name","serial-app-1.0"),("nativeBuildInputs","/nix/store/55555555555555555555555555555555-gnumake-4.4"),("pname","serial-app"),("stdenv","/nix/store/66666666666666666666666666666666-stdenv-linux")])`
	if err := os.WriteFile(drvPath, []byte(drvContent), 0o644); err != nil {
		t.Fatal(err)
	}

	code, closureAuditLLM := captureStdout(t, func() int {
		return run([]string{"closure", "-audit", "-drv", drvPath, "-format", "llm"})
	})
	if code != 0 || !strings.Contains(closureAuditLLM, "BLD005") {
		t.Fatalf("closure -audit llm missing BLD005: code=%d\n%s", code, closureAuditLLM)
	}

	code, closureAuditJSON := captureStdout(t, func() int {
		return run([]string{"closure", "-audit", "-drv", drvPath, "-format", "json"})
	})
	if code != 0 {
		t.Fatalf("closure -audit json exited %d\n%s", code, closureAuditJSON)
	}
	var caObj struct {
		Summary   map[string]any `json:"summary"`
		PlanAudit struct {
			TotalFindings int            `json:"total_findings"`
			ByRule        map[string]int `json:"by_rule"`
		} `json:"plan_audit"`
	}
	if err := json.Unmarshal([]byte(closureAuditJSON), &caObj); err != nil {
		t.Fatalf("closure -audit json invalid: %v\n%s", err, closureAuditJSON)
	}
	if caObj.Summary == nil || caObj.PlanAudit.TotalFindings == 0 || caObj.PlanAudit.ByRule["BLD005"] == 0 {
		t.Fatalf("closure -audit json missing summary or BLD005: %+v", caObj)
	}

	// 5. LookPath-guarded live `nixperf build -plan-only -fix-dry-run` (pure offline derivation).
	if _, err := exec.LookPath("nix-instantiate"); err == nil {
		liveDir := t.TempDir()
		liveNix := filepath.Join(liveDir, "default.nix")
		liveSrc := `let
  stdenv = {
    mkDerivation = args: derivation {
      name = "${args.pname}-${args.version}";
      pname = args.pname;
      version = args.version;
      system = builtins.currentSystem;
      builder = "/bin/sh";
      args = [ "-c" "echo ok > $out" ];
      nativeBuildInputs = args.nativeBuildInputs or "";
      buildPhase = args.buildPhase or "make";
    };
  };
in
stdenv.mkDerivation {
  pname = "live-cli-app";
  version = "1.0";
  nativeBuildInputs = "/nix/store/55555555555555555555555555555555-gnumake-4.4";
  buildPhase = "make";
}
`
		if err := os.WriteFile(liveNix, []byte(liveSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		code, planLLM := captureStdout(t, func() int {
			return run([]string{"build", "-plan-only", "-fix-dry-run", "-verify", "-workspace", liveDir, "-file", liveNix, "-format", "llm"})
		})
		if code != 0 {
			t.Fatalf("live build -plan-only -fix-dry-run llm exited %d\n%s", code, planLLM)
		}
		for _, want := range []string{"BLD005", "enableParallelBuilding = true;", "PASS"} {
			if !strings.Contains(planLLM, want) {
				t.Fatalf("live build -plan-only llm missing %q:\n%s", want, planLLM)
			}
		}

		code, planJSON := captureStdout(t, func() int {
			return run([]string{"build", "-plan-only", "-fix-dry-run", "-workspace", liveDir, "-file", liveNix, "-format", "json"})
		})
		if code != 0 {
			t.Fatalf("live build -plan-only -fix-dry-run json exited %d\n%s", code, planJSON)
		}
		var planObj map[string]any
		if err := json.Unmarshal([]byte(planJSON), &planObj); err != nil {
			t.Fatalf("live build -plan-only json invalid: %v\n%s", err, planJSON)
		}
		if planObj["audit"] == nil || planObj["trace"] == nil || planObj["fix_plan"] == nil {
			t.Fatalf("live build -plan-only json missing sections: %s", planJSON)
		}

		// Verify dry-run never modified file on disk.
		if got, _ := os.ReadFile(liveNix); string(got) != liveSrc {
			t.Fatalf("build -plan-only -fix-dry-run modified default.nix on disk!")
		}
	}
}
