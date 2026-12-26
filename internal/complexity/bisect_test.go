package complexity

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ryantm/nixperf/internal/profile"
)

func TestBisectUnitHelpers(t *testing.T) {
	// Verify all 7 documented metrics map cleanly on both Nix and iets.
	nixSt := &profile.NixStats{
		NrFunctionCalls:        100,
		Values:                 profile.NixAllocBucket{Number: 200, Bytes: 3200},
		Envs:                   profile.NixAllocBucket{Bytes: 400},
		Sets:                   profile.NixAllocBucket{Bytes: 500},
		Symbols:                profile.NixAllocBucket{Bytes: 100},
		NrThunks:               300,
		List:                   profile.NixListStats{Elements: 400, Bytes: 800},
		NrOpUpdateValuesCopied: 500,
		GC:                     profile.NixGCStats{TotalBytes: 6000},
	}
	ietsSt := &profile.IetsStats{
		Calls:      110,
		Thunks:     310,
		ArenaBytes: 7777,
		Buckets: map[string]profile.IetsObjectBucket{
			"attrs_upd": {Kind: "attrs_upd", Count: 10, Bytes: 640},
		},
	}

	for _, m := range SupportedBisectMetrics() {
		if !isValidBisectMetric(m) {
			t.Errorf("SupportedBisectMetrics contains invalid metric %q", m)
		}
		vNix, err := extractBisectMetric(m, "nix", nixSt, nil)
		if err != nil || vNix <= 0 {
			t.Errorf("nix metric %q => (%v, %v), want positive value", m, vNix, err)
		}
		vIets, err := extractBisectMetric(m, "iets", nixSt, ietsSt)
		if err != nil || vIets <= 0 {
			t.Errorf("iets metric %q => (%v, %v), want positive value", m, vIets, err)
		}
	}

	if isValidBisectMetric("nonexistent_metric") {
		t.Error("expected nonexistent_metric to be invalid")
	}

	if !isRegressed(110, 100, 10.0) {
		t.Error("expected +10% to trigger regression at threshold 10%")
	}
	if isRegressed(109.9, 100, 10.0) {
		t.Error("expected +9.9% not to trigger regression at threshold 10%")
	}
	if !isRegressed(5, 0, 10.0) || isRegressed(0, 0, 10.0) {
		t.Error("unexpected zero-baseline regression check")
	}

	// Verify RunBisect rejects invalid metric before invoking git.
	_, err := RunBisect(context.Background(), BisectOptions{
		RepoDir: t.TempDir(),
		GoodRef: "HEAD~1",
		BadRef:  "HEAD",
		Expr:    "1 + 1",
		Metric:  "bogus_metric",
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported bisect metric") {
		t.Errorf("expected unsupported metric error, got %v", err)
	}
}

func TestBisectLiveSixCommitsRegression(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	if _, err := exec.LookPath("nix-instantiate"); err != nil {
		t.Skip("nix-instantiate not found")
	}

	repoDir, shas := createSixCommitRegressionRepo(t)

	// Add an uncommitted dirty file in the working tree to prove RunBisect never touches it!
	dirtyPath := filepath.Join(repoDir, "UNCOMMITTED_WORK.txt")
	if err := os.WriteFile(dirtyPath, []byte("keep me intact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	headBefore, err := gitOutput(context.Background(), repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live Nix bisect: commit #4 (shas[3]) introduces O(N^2) foldl' ++ regression!
	nixRep, err := RunBisect(context.Background(), BisectOptions{
		RepoDir:      repoDir,
		GoodRef:      shas[0],
		BadRef:       shas[5],
		File:         "bench.nix",
		Evaluator:    "nix",
		Metric:       "list_elements",
		ThresholdPct: 10.0,
		Strict:       true,
	})
	if err != nil {
		t.Fatalf("Nix RunBisect failed: %v", err)
	}

	t.Log("Nix bisect report:\n" + FormatBisectLLM(nixRep))

	if !nixRep.Regressed {
		t.Fatalf("expected Regressed=true, got false")
	}
	if nixRep.TotalCommits != 6 {
		t.Errorf("expected TotalCommits=6, got %d", nixRep.TotalCommits)
	}
	if nixRep.EvaluationsCount > 4 {
		t.Errorf("expected <= 4 evals for 6 commits, got %d", nixRep.EvaluationsCount)
	}
	if nixRep.FirstBadCommit == nil || nixRep.FirstBadCommit.Commit != shas[3] {
		t.Fatalf("expected FirstBadCommit = commit #4 (%s), got %+v", shortSHA(shas[3]), nixRep.FirstBadCommit)
	}
	if nixRep.LastGoodCommit == nil || nixRep.LastGoodCommit.Commit != shas[2] {
		t.Fatalf("expected LastGoodCommit = commit #3 (%s), got %+v", shortSHA(shas[2]), nixRep.LastGoodCommit)
	}
	foundBench := false
	for _, f := range nixRep.ChangedFiles {
		if f == "bench.nix" {
			foundBench = true
		}
	}
	if !foundBench {
		t.Errorf("expected ChangedFiles to include bench.nix, got %v", nixRep.ChangedFiles)
	}

	// Verify FormatBisectLLM and FormatBisectJSON.
	llm := FormatBisectLLM(nixRep)
	if !strings.Contains(llm, shortSHA(shas[3])) || !strings.Contains(llm, "FIRST BAD COMMIT PINPOINTED") {
		t.Errorf("unexpected FormatBisectLLM output:\n%s", llm)
	}
	js, err := FormatBisectJSON(nixRep)
	if err != nil {
		t.Fatalf("FormatBisectJSON failed: %v", err)
	}
	var decoded BisectReport
	if err := json.Unmarshal([]byte(js), &decoded); err != nil {
		t.Fatalf("invalid BisectReport JSON: %v", err)
	}
	if decoded.FirstBadCommit == nil || decoded.FirstBadCommit.Commit != shas[3] {
		t.Errorf("round-tripped JSON lost FirstBadCommit: %+v", decoded.FirstBadCommit)
	}

	// Verify user's working tree and HEAD were NOT mutated, and temp worktree was cleaned up!
	dirtyContent, err := os.ReadFile(dirtyPath)
	if err != nil || string(dirtyContent) != "keep me intact\n" {
		t.Fatalf("dirty working tree file was altered or deleted: err=%v content=%q", err, string(dirtyContent))
	}
	headAfter, err := gitOutput(context.Background(), repoDir, "rev-parse", "HEAD")
	if err != nil || headAfter != headBefore {
		t.Fatalf("repo HEAD changed: before=%q after=%q", headBefore, headAfter)
	}
	wtList, err := gitOutput(context.Background(), repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(wtList, "worktree ") != 1 {
		t.Errorf("expected temp worktree to be cleaned up, git worktree list:\n%s", wtList)
	}

	// 2. Verify no-regression range (commits #1..#3) terminates in 2 evals with Regressed=false.
	noRegRep, err := RunBisect(context.Background(), BisectOptions{
		RepoDir:      repoDir,
		GoodRef:      shas[0],
		BadRef:       shas[2],
		File:         "bench.nix",
		Evaluator:    "nix",
		Metric:       "list_elements",
		ThresholdPct: 10.0,
		Strict:       true,
	})
	if err != nil {
		t.Fatalf("no-regression RunBisect failed: %v", err)
	}
	if noRegRep.Regressed || noRegRep.EvaluationsCount != 2 {
		t.Errorf("expected Regressed=false in 2 evals, got regressed=%v evals=%d", noRegRep.Regressed, noRegRep.EvaluationsCount)
	}

	// 3. Live iets bisect on the exact same 6 commits if iets is on PATH!
	if _, err := exec.LookPath("iets"); err == nil {
		ietsRep, err := RunBisect(context.Background(), BisectOptions{
			RepoDir:      repoDir,
			GoodRef:      shas[0],
			BadRef:       shas[5],
			File:         "bench.nix",
			Evaluator:    "iets",
			Metric:       "arena_bytes",
			ThresholdPct: 10.0,
			Strict:       true,
		})
		if err != nil {
			t.Fatalf("iets RunBisect failed: %v", err)
		}
		t.Log("iets bisect report:\n" + FormatBisectLLM(ietsRep))

		if !ietsRep.Regressed {
			t.Fatalf("expected iets Regressed=true")
		}
		if ietsRep.EvaluationsCount > 4 {
			t.Errorf("expected <= 4 evals on iets, got %d", ietsRep.EvaluationsCount)
		}
		if ietsRep.FirstBadCommit == nil || ietsRep.FirstBadCommit.Commit != shas[3] {
			t.Fatalf("expected iets FirstBadCommit = commit #4 (%s), got %+v", shortSHA(shas[3]), ietsRep.FirstBadCommit)
		}
	}
}

func createSixCommitRegressionRepo(t *testing.T) (string, []string) {
	t.Helper()
	dir := t.TempDir()

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=nixperf-test",
			"GIT_AUTHOR_EMAIL=test@nixperf.local",
			"GIT_COMMITTER_NAME=nixperf-test",
			"GIT_COMMITTER_EMAIL=test@nixperf.local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	runGit("config", "user.name", "nixperf-test")
	runGit("config", "user.email", "test@nixperf.local")

	commit := func(file, content, msg string) string {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit("add", file)
		runGit("commit", "-m", msg)
		return runGit("rev-parse", "HEAD")
	}

	linearNix := `let
  xs = builtins.genList (i: i) 120;
in
builtins.map (x: x + 1) xs
`
	quadNix := `let
  xs = builtins.genList (i: i) 120;
in
builtins.foldl' (acc: x: acc ++ [ (x + 1) ]) [ ] xs
`

	var shas []string
	shas = append(shas, commit("bench.nix", linearNix, "commit 1: initial linear map implementation"))
	shas = append(shas, commit("README.md", "# bench repo\n", "commit 2: add README"))
	shas = append(shas, commit("bench.nix", "# still linear\n"+linearNix, "commit 3: add comment to linear bench"))
	shas = append(shas, commit("bench.nix", quadNix, "commit 4: refactor to foldl' ++ (introduces O(N^2) regression)"))
	shas = append(shas, commit("README.md", "# bench repo\nupdated docs\n", "commit 5: update README"))
	shas = append(shas, commit("NOTES.md", "misc notes\n", "commit 6: add notes"))
	return dir, shas
}
