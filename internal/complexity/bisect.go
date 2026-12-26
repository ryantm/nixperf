package complexity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/profile"
)

// BisectOptions configures a deterministic Git performance/complexity bisect run.
type BisectOptions struct {
	RepoDir      string        // Path to git repository (default ".")
	GoodRef      string        // Known-good baseline ref (commit, tag, branch, e.g. "HEAD~5")
	BadRef       string        // Regressed ref (default "HEAD")
	Expr         string        // Nix expression to evaluate inside each commit's worktree
	File         string        // Nix file (relative to RepoDir or inside RepoDir) to evaluate
	Attr         string        // Optional attribute inside File
	Installable  string        // Optional flake installable (e.g. ".#attr")
	Evaluator    string        // "nix" (default) or "iets"
	Metric       string        // Deterministic counter: "calls" (default), "values", "thunks", "list_elements", "op_updates", "arena_bytes", "gc_bytes"
	ThresholdPct float64       // Regression threshold in % above good baseline (default 10.0)
	Strict       bool          // Pass --strict to nix-instantiate / iets eval
	Impure       bool          // Pass --impure where supported
	FirstParent  bool          // Prefer --first-parent ancestry path (fallback to full ancestry-path if empty)
	Timeout      time.Duration // Total bisect timeout (0 = none)
}

// BisectStep records one deterministic evaluation of a single commit during binary search.
type BisectStep struct {
	Step        int     `json:"step"`
	Index       int     `json:"index"`
	Commit      string  `json:"commit"`
	ShortCommit string  `json:"short_commit"`
	Subject     string  `json:"subject"`
	Author      string  `json:"author,omitempty"`
	Date        string  `json:"date,omitempty"`
	MetricValue float64 `json:"metric_value"`
	Delta       float64 `json:"delta"`
	DeltaPct    float64 `json:"delta_pct"`
	Verdict     string  `json:"verdict"` // "good", "bad", "error"
	WallMs      float64 `json:"wall_ms"`
	Error       string  `json:"error,omitempty"`
}

// BisectReport is the structured result of RunBisect.
type BisectReport struct {
	RepoDir          string       `json:"repo_dir"`
	GoodRef          string       `json:"good_ref"`
	BadRef           string       `json:"bad_ref"`
	Target           string       `json:"target"`
	Evaluator        string       `json:"evaluator"`
	Metric           string       `json:"metric"`
	ThresholdPct     float64      `json:"threshold_pct"`
	TotalCommits     int          `json:"total_commits"`
	EvaluationsCount int          `json:"evaluations_count"`
	Regressed        bool         `json:"regressed"`
	GoodBaseline     BisectStep   `json:"good_baseline"`
	BadEndpoint      BisectStep   `json:"bad_endpoint"`
	LastGoodCommit   *BisectStep  `json:"last_good_commit,omitempty"`
	FirstBadCommit   *BisectStep  `json:"first_bad_commit,omitempty"`
	ChangedFiles     []string     `json:"changed_files,omitempty"`
	Steps            []BisectStep `json:"steps"`
	DurationMs       float64      `json:"duration_ms"`
}

// SupportedBisectMetrics returns the canonical list of supported deterministic bisect metrics.
func SupportedBisectMetrics() []string {
	return []string{
		"calls",
		"values",
		"thunks",
		"list_elements",
		"op_updates",
		"arena_bytes",
		"gc_bytes",
	}
}

// RunBisect performs an O(log C) deterministic binary search over git commits between
// GoodRef and BadRef using a temporary detached git worktree (never mutating the user's
// working tree) and pinpoints the exact first commit that regressed the chosen counter.
func RunBisect(ctx context.Context, opts BisectOptions) (*BisectReport, error) {
	start := time.Now()
	if opts.RepoDir == "" {
		opts.RepoDir = "."
	}
	if opts.GoodRef == "" {
		return nil, fmt.Errorf("bisect requires GoodRef")
	}
	if opts.BadRef == "" {
		opts.BadRef = "HEAD"
	}
	if opts.Expr == "" && opts.File == "" && opts.Installable == "" {
		return nil, fmt.Errorf("bisect requires Expr, File, or Installable")
	}

	evalKind := strings.ToLower(strings.TrimSpace(opts.Evaluator))
	if evalKind != "iets" {
		evalKind = "nix"
	}

	metric := strings.ToLower(strings.TrimSpace(opts.Metric))
	if metric == "" {
		metric = "calls"
	}
	if !isValidBisectMetric(metric) {
		return nil, fmt.Errorf("unsupported bisect metric %q (supported: %s)", metric, strings.Join(SupportedBisectMetrics(), ", "))
	}

	thresholdPct := opts.ThresholdPct
	if thresholdPct <= 0 {
		thresholdPct = 10.0
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	absRepo, err := filepath.Abs(opts.RepoDir)
	if err != nil {
		return nil, fmt.Errorf("resolve repo dir: %w", err)
	}
	repoRootOut, err := gitOutput(ctx, absRepo, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository (%s): %w", absRepo, err)
	}
	repoRoot := strings.TrimSpace(repoRootOut)

	goodSHA, err := gitRevParse(ctx, repoRoot, opts.GoodRef)
	if err != nil {
		return nil, fmt.Errorf("resolve GoodRef %q: %w", opts.GoodRef, err)
	}
	badSHA, err := gitRevParse(ctx, repoRoot, opts.BadRef)
	if err != nil {
		return nil, fmt.Errorf("resolve BadRef %q: %w", opts.BadRef, err)
	}
	if goodSHA == badSHA {
		return nil, fmt.Errorf("GoodRef (%s) and BadRef (%s) resolve to the same commit %s", opts.GoodRef, opts.BadRef, shortSHA(goodSHA))
	}

	// Verify ancestry: GoodRef must be an ancestor of BadRef.
	if _, err := gitOutput(ctx, repoRoot, "merge-base", "--is-ancestor", goodSHA, badSHA); err != nil {
		return nil, fmt.Errorf("GoodRef %s (%s) is not an ancestor of BadRef %s (%s)", opts.GoodRef, shortSHA(goodSHA), opts.BadRef, shortSHA(badSHA))
	}

	commits, err := resolveCommitChain(ctx, repoRoot, goodSHA, badSHA, opts.FirstParent)
	if err != nil {
		return nil, err
	}
	if len(commits) < 2 {
		return nil, fmt.Errorf("commit range %s..%s contains fewer than 2 commits", shortSHA(goodSHA), shortSHA(badSHA))
	}

	// Compute relative path for File if inside the repository so we evaluate the worktree copy.
	fileRelToRoot, fileInsideRepo := resolveRepoRelativeFile(absRepo, repoRoot, opts.File)

	// Create temporary detached git worktree; always remove and prune on exit (even on cancellation).
	wtParent, err := os.MkdirTemp("", "nixperf-bisect-*")
	if err != nil {
		return nil, fmt.Errorf("create temp worktree dir: %w", err)
	}
	wtDir := filepath.Join(wtParent, "wt")
	if _, err := gitOutput(ctx, repoRoot, "worktree", "add", "--detach", wtDir, commits[0]); err != nil {
		_ = os.RemoveAll(wtParent)
		return nil, fmt.Errorf("git worktree add: %w", err)
	}
	defer func() {
		// Use background commands so cleanup runs even if ctx was cancelled.
		_ = exec.Command("git", "-C", repoRoot, "worktree", "remove", "--force", wtDir).Run()
		_ = os.RemoveAll(wtParent)
		_ = exec.Command("git", "-C", repoRoot, "worktree", "prune").Run()
	}()

	rep := &BisectReport{
		RepoDir:      repoRoot,
		GoodRef:      opts.GoodRef,
		BadRef:       opts.BadRef,
		Target:       describeBisectTarget(opts),
		Evaluator:    evalKind,
		Metric:       metric,
		ThresholdPct: thresholdPct,
		TotalCommits: len(commits),
	}

	evalCommit := func(idx int, hasBaseline bool, baseline float64) BisectStep {
		sha := commits[idx]
		meta := readCommitMeta(ctx, repoRoot, sha)
		step := BisectStep{
			Step:        len(rep.Steps) + 1,
			Index:       idx,
			Commit:      sha,
			ShortCommit: shortSHA(sha),
			Subject:     meta.subject,
			Author:      meta.author,
			Date:        meta.date,
		}

		if _, err := gitOutput(ctx, wtDir, "checkout", "--detach", "--force", sha); err != nil {
			step.Verdict = "error"
			step.Error = fmt.Sprintf("checkout failed: %v", err)
			rep.Steps = append(rep.Steps, step)
			rep.EvaluationsCount++
			return step
		}

		evalFile := opts.File
		if opts.File != "" && fileInsideRepo {
			evalFile = filepath.Join(wtDir, fileRelToRoot)
		}

		val, wallMs, err := evalSingleCounter(ctx, evalKind, metric, bisectEvalTarget{
			Expr:        opts.Expr,
			File:        evalFile,
			Attr:        opts.Attr,
			Installable: opts.Installable,
			Strict:      opts.Strict,
			Impure:      opts.Impure,
			WorkDir:     wtDir,
		})
		step.WallMs = wallMs
		if err != nil {
			step.Verdict = "error"
			step.Error = err.Error()
			rep.Steps = append(rep.Steps, step)
			rep.EvaluationsCount++
			return step
		}

		step.MetricValue = val
		if hasBaseline {
			step.Delta = val - baseline
			step.DeltaPct = computeDeltaPct(val, baseline)
			if isRegressed(val, baseline, thresholdPct) {
				step.Verdict = "bad"
			} else {
				step.Verdict = "good"
			}
		} else {
			step.Verdict = "good"
		}

		rep.Steps = append(rep.Steps, step)
		rep.EvaluationsCount++
		return step
	}

	// Step 1: Measure GoodRef baseline (commits[0]).
	goodStep := evalCommit(0, false, 0)
	if goodStep.Verdict == "error" {
		return nil, fmt.Errorf("baseline GoodRef %s failed to evaluate: %s", goodStep.ShortCommit, goodStep.Error)
	}
	baseline := goodStep.MetricValue
	rep.GoodBaseline = goodStep

	// Step 2: Measure BadRef endpoint (commits[len-1]).
	lastIdx := len(commits) - 1
	badStep := evalCommit(lastIdx, true, baseline)
	if badStep.Verdict == "error" {
		return nil, fmt.Errorf("endpoint BadRef %s failed to evaluate: %s", badStep.ShortCommit, badStep.Error)
	}
	rep.BadEndpoint = badStep

	if badStep.Verdict != "bad" {
		rep.Regressed = false
		rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
		return rep, nil
	}

	rep.Regressed = true
	lo := 0
	hi := lastIdx
	lastGood := goodStep
	firstBad := badStep
	tested := map[int]bool{0: true, lastIdx: true}

	// Step 3: Binary search on (lo, hi) in O(log C) evaluations.
	for hi-lo > 1 {
		mid := pickUntestedMid(lo, hi, tested)
		if mid < 0 {
			break // all intermediate commits failed to evaluate
		}
		tested[mid] = true
		s := evalCommit(mid, true, baseline)
		switch s.Verdict {
		case "bad":
			hi = mid
			firstBad = s
		case "good":
			lo = mid
			lastGood = s
		case "error":
			// Skip broken commit; pickUntestedMid will probe nearest untested neighbor.
		}
	}

	rep.LastGoodCommit = &lastGood
	rep.FirstBadCommit = &firstBad
	rep.ChangedFiles = readCommitChangedFiles(ctx, repoRoot, firstBad.Commit)
	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func pickUntestedMid(lo, hi int, tested map[int]bool) int {
	mid := lo + (hi-lo)/2
	if mid > lo && mid < hi && !tested[mid] {
		return mid
	}
	for offset := 1; offset < hi-lo; offset++ {
		if mid+offset < hi && !tested[mid+offset] {
			return mid + offset
		}
		if mid-offset > lo && !tested[mid-offset] {
			return mid - offset
		}
	}
	return -1
}

func computeDeltaPct(val, baseline float64) float64 {
	if baseline == 0 {
		if val == 0 {
			return 0
		}
		if val > 0 {
			return 100.0
		}
		return -100.0
	}
	pct := ((val - baseline) / baseline) * 100.0
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	return round2(pct)
}

func isRegressed(val, baseline, thresholdPct float64) bool {
	if baseline == 0 {
		return val > 0
	}
	return ((val-baseline)/baseline)*100.0 >= thresholdPct
}

func isValidBisectMetric(m string) bool {
	switch m {
	case "calls", "values", "thunks", "list_elements", "op_updates", "arena_bytes", "gc_bytes":
		return true
	default:
		return false
	}
}

func extractBisectMetric(metric, evalKind string, st *profile.NixStats, ist *profile.IetsStats) (float64, error) {
	if evalKind == "iets" {
		if ist == nil || st == nil {
			return 0, fmt.Errorf("missing iets telemetry")
		}
		switch metric {
		case "calls":
			return float64(ist.Calls), nil
		case "values":
			return float64(st.Values.Number), nil
		case "thunks":
			return float64(st.NrThunks), nil
		case "list_elements":
			// iets records exact bytes across list buckets (8 bytes per element slot).
			return float64(st.List.Bytes) / 8.0, nil
		case "op_updates":
			return float64(ist.Buckets["attrs_upd"].Bytes), nil
		case "arena_bytes":
			return float64(ist.ArenaBytes), nil
		case "gc_bytes":
			return float64(ist.ArenaBytes), nil
		}
	} else {
		if st == nil {
			return 0, fmt.Errorf("missing Nix telemetry")
		}
		switch metric {
		case "calls":
			return float64(st.NrFunctionCalls), nil
		case "values":
			return float64(st.Values.Number), nil
		case "thunks":
			return float64(st.NrThunks), nil
		case "list_elements":
			return float64(st.List.Elements), nil
		case "op_updates":
			return float64(st.NrOpUpdateValuesCopied), nil
		case "arena_bytes":
			return float64(st.Values.Bytes + st.Envs.Bytes + st.Sets.Bytes + st.List.Bytes + st.Symbols.Bytes), nil
		case "gc_bytes":
			return float64(st.GC.TotalBytes), nil
		}
	}
	return 0, fmt.Errorf("unsupported metric %q", metric)
}

type bisectEvalTarget struct {
	Expr        string
	File        string
	Attr        string
	Installable string
	Strict      bool
	Impure      bool
	WorkDir     string
}

func evalSingleCounter(ctx context.Context, evalKind, metric string, t bisectEvalTarget) (float64, float64, error) {
	if evalKind == "iets" {
		return evalSingleCounterIets(ctx, metric, t)
	}
	return evalSingleCounterNix(ctx, metric, t)
}

func evalSingleCounterNix(ctx context.Context, metric string, t bisectEvalTarget) (float64, float64, error) {
	tmpDir, err := os.MkdirTemp("", "nixperf-bisect-stats-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(tmpDir)
	statsPath := filepath.Join(tmpDir, "stats.json")

	var cmd *exec.Cmd
	if t.Installable != "" {
		args := []string{"eval", "--no-eval-cache"}
		if t.Impure {
			args = append(args, "--impure")
		}
		args = append(args, t.Installable)
		cmd = exec.CommandContext(ctx, "nix", args...)
	} else {
		var evalExpr string
		if t.Expr != "" {
			evalExpr = t.Expr
		} else {
			abs, err := filepath.Abs(t.File)
			if err != nil {
				abs = t.File
			}
			evalExpr = fmt.Sprintf("(import %s)", nixPathExpr(abs))
			if t.Attr != "" {
				evalExpr = fmt.Sprintf("(%s.%s)", evalExpr, t.Attr)
			}
		}
		args := []string{"--eval", "--option", "eval-cache", "false"}
		if t.Strict {
			args = append(args, "--strict")
		}
		args = append(args, "-E", evalExpr)
		cmd = exec.CommandContext(ctx, "nix-instantiate", args...)
	}

	cmd.Dir = t.WorkDir
	cmd.Env = append(os.Environ(),
		"NIX_SHOW_STATS=1",
		"NIX_COUNT_CALLS=1",
		"NIX_SHOW_STATS_PATH="+statsPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	t0 := time.Now()
	if err := cmd.Run(); err != nil {
		return 0, 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	wallMs := float64(time.Since(t0).Microseconds()) / 1000.0

	raw, err := os.ReadFile(statsPath)
	if err != nil {
		return 0, wallMs, err
	}
	st, err := profile.ParseNixStats(raw)
	if err != nil {
		return 0, wallMs, err
	}
	val, err := extractBisectMetric(metric, "nix", st, nil)
	return val, wallMs, err
}

func evalSingleCounterIets(ctx context.Context, metric string, t bisectEvalTarget) (float64, float64, error) {
	args := []string{"eval", "--no-cache", "--workers", "1"}
	if t.Strict {
		args = append(args, "--strict")
	}
	if t.Impure || t.Installable == "" {
		args = append(args, "--impure")
	}
	if t.Installable != "" {
		args = append(args, t.Installable)
	} else if t.Expr != "" {
		args = append(args, "-E", t.Expr)
	} else {
		abs, err := filepath.Abs(t.File)
		if err != nil {
			abs = t.File
		}
		evalExpr := fmt.Sprintf("(import %s)", nixPathExpr(abs))
		if t.Attr != "" {
			evalExpr = fmt.Sprintf("(%s.%s)", evalExpr, t.Attr)
		}
		args = append(args, "-E", evalExpr)
	}

	cmd := exec.CommandContext(ctx, "iets", args...)
	cmd.Dir = t.WorkDir
	cmd.Env = append(os.Environ(), "IETS_STATS=1", "IETS_PROGRESS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	t0 := time.Now()
	if err := cmd.Run(); err != nil {
		return 0, 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	wallMs := float64(time.Since(t0).Microseconds()) / 1000.0

	ist, synth := profile.ParseIetsStats(stderr.Bytes())
	if ist == nil || synth == nil {
		return 0, wallMs, fmt.Errorf("failed to parse IETS_STATS output")
	}
	val, err := extractBisectMetric(metric, "iets", synth, ist)
	return val, wallMs, err
}

func resolveCommitChain(ctx context.Context, repoRoot, goodSHA, badSHA string, firstParent bool) ([]string, error) {
	revRange := fmt.Sprintf("%s..%s", goodSHA, badSHA)

	var out string
	var err error
	if firstParent {
		out, err = gitOutput(ctx, repoRoot, "rev-list", "--reverse", "--ancestry-path", "--first-parent", revRange)
		if err != nil || strings.TrimSpace(out) == "" {
			out, err = gitOutput(ctx, repoRoot, "rev-list", "--reverse", "--ancestry-path", revRange)
		}
	} else {
		out, err = gitOutput(ctx, repoRoot, "rev-list", "--reverse", "--ancestry-path", revRange)
	}
	if err != nil {
		return nil, fmt.Errorf("git rev-list %s: %w", revRange, err)
	}

	commits := []string{goodSHA}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		sha := strings.TrimSpace(line)
		if sha != "" && sha != goodSHA {
			commits = append(commits, sha)
		}
	}
	if commits[len(commits)-1] != badSHA {
		commits = append(commits, badSHA)
	}
	return commits, nil
}

func resolveRepoRelativeFile(absRepo, repoRoot, file string) (string, bool) {
	if file == "" {
		return "", false
	}
	candidate := file
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absRepo, candidate)
	}
	candidate = filepath.Clean(candidate)
	if real, err := filepath.EvalSymlinks(candidate); err == nil {
		candidate = real
	}
	root := repoRoot
	if realRoot, err := filepath.EvalSymlinks(repoRoot); err == nil {
		root = realRoot
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return rel, true
}

type commitMeta struct {
	subject string
	author  string
	date    string
}

func readCommitMeta(ctx context.Context, repoRoot, sha string) commitMeta {
	out, err := gitOutput(ctx, repoRoot, "show", "-s", "--format=%s%n%an%n%aI", sha)
	if err != nil {
		return commitMeta{}
	}
	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	var m commitMeta
	if len(lines) > 0 {
		m.subject = lines[0]
	}
	if len(lines) > 1 {
		m.author = lines[1]
	}
	if len(lines) > 2 {
		m.date = lines[2]
	}
	return m
}

func readCommitChangedFiles(ctx context.Context, repoRoot, sha string) []string {
	out, err := gitOutput(ctx, repoRoot, "diff-tree", "--no-commit-id", "--name-only", "-r", sha)
	if err != nil {
		return nil
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.TrimSpace(line); f != "" {
			files = append(files, f)
		}
	}
	return files
}

func gitRevParse(ctx context.Context, repoRoot, ref string) (string, error) {
	out, err := gitOutput(ctx, repoRoot, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}

func describeBisectTarget(opts BisectOptions) string {
	if opts.Installable != "" {
		return opts.Installable
	}
	if opts.File != "" {
		if opts.Attr != "" {
			return opts.File + "#" + opts.Attr
		}
		return opts.File
	}
	s := strings.TrimSpace(opts.Expr)
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

// FormatBisectLLM renders an LLM-ready markdown report for a deterministic git bisect run.
func FormatBisectLLM(rep *BisectReport) string {
	var b strings.Builder
	b.WriteString("# nixperf Deterministic Git Performance Bisect Report\n\n")
	fmt.Fprintf(&b, "- **Repository**: `%s`\n", rep.RepoDir)
	fmt.Fprintf(&b, "- **Range**: `%s`..`%s` (%d commits)\n", rep.GoodRef, rep.BadRef, rep.TotalCommits)
	fmt.Fprintf(&b, "- **Target**: `%s` (evaluator: `%s`)\n", rep.Target, rep.Evaluator)
	fmt.Fprintf(&b, "- **Deterministic metric**: `%s` (regression threshold: `+%.1f%%`)\n", rep.Metric, rep.ThresholdPct)
	fmt.Fprintf(&b, "- **Evaluations used**: **%d** of %d commits (%.1f ms total)\n", rep.EvaluationsCount, rep.TotalCommits, rep.DurationMs)

	if !rep.Regressed {
		fmt.Fprintf(&b, "- **Verdict**: **No regression detected** (`%s`: %.0f -> %.0f, %+.2f%% < +%.1f%%)\n\n",
			rep.Metric, rep.GoodBaseline.MetricValue, rep.BadEndpoint.MetricValue, rep.BadEndpoint.DeltaPct, rep.ThresholdPct)
	} else if rep.FirstBadCommit != nil {
		fb := rep.FirstBadCommit
		fmt.Fprintf(&b, "- **Verdict**: **FIRST BAD COMMIT PINPOINTED: `%s`** — %s\n", fb.ShortCommit, fb.Subject)
		fmt.Fprintf(&b, "  - **Full SHA**: `%s`\n", fb.Commit)
		if fb.Author != "" {
			fmt.Fprintf(&b, "  - **Author**: %s (%s)\n", fb.Author, fb.Date)
		}
		fmt.Fprintf(&b, "  - **Metric jump**: `%s` %.0f -> **%.0f** (**%+.2f%%**)\n",
			rep.Metric, rep.GoodBaseline.MetricValue, fb.MetricValue, fb.DeltaPct)
		if rep.LastGoodCommit != nil {
			fmt.Fprintf(&b, "  - **Last good commit**: `%s` — %s (`%.0f`)\n",
				rep.LastGoodCommit.ShortCommit, rep.LastGoodCommit.Subject, rep.LastGoodCommit.MetricValue)
		}
		if len(rep.ChangedFiles) > 0 {
			fmt.Fprintf(&b, "  - **Changed files**: `%s`\n", strings.Join(rep.ChangedFiles, "`, `"))
		}
		b.WriteString("\n")
	}

	b.WriteString("## Bisect Search Trace\n\n")
	b.WriteString("| Step | Commit | Subject | Metric | Delta vs Good | Verdict | Wall ms |\n")
	b.WriteString("| ---: | :--- | :--- | ---: | ---: | :--- | ---: |\n")
	for _, s := range rep.Steps {
		deltaStr := "baseline"
		if s.Step > 1 {
			if s.Verdict == "error" {
				deltaStr = "err"
			} else {
				deltaStr = fmt.Sprintf("%+.0f (%+.1f%%)", s.Delta, s.DeltaPct)
			}
		}
		valStr := fmt.Sprintf("%.0f", s.MetricValue)
		if s.Verdict == "error" {
			valStr = "ERR"
		}
		fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | **%s** | %.1f |\n",
			s.Step, s.ShortCommit, s.Subject, valStr, deltaStr, s.Verdict, s.WallMs)
	}
	b.WriteString("\n")
	return b.String()
}

// FormatBisectJSON renders BisectReport as indented JSON.
func FormatBisectJSON(rep *BisectReport) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
