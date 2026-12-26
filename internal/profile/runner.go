package profile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Options configures a Nix evaluation profiling session.
type Options struct {
	Expr          string   // --expr
	File          string   // --file
	Installable   string   // e.g. .#packages.x86_64-linux.default
	ExtraNixArgs  []string // extra flags passed to `nix eval` / `nix-instantiate` / `iets eval`
	Evaluator     string   // "nix" (default) or "iets"
	ProfileMode   string   // for iets: "eval" (default) or "alloc"
	Instantiate   bool     // use `nix-instantiate` instead of `nix eval`
	UseEvalCache  bool     // default false (passes --no-eval-cache)
	Impure        bool     // pass --impure
	Freq          int      // sampling frequency Hz (default 99; 0 = every call)
	AutoResample  bool     // if fast eval yields < 10 samples at Freq>0, resample at Freq=0 for attribution
	TraceCalls    bool     // pass --trace-function-calls for exact nanosecond call timing
	TraceIFD      bool     // pass --option trace-import-from-derivation true (default true)
	Runs          int      // number of measured runs (default 1)
	Warmup        int      // number of warmup runs (default 0)
	TopN          int      // number of hotspots to include (default 15)
	WorkDir       string   // working directory (default cwd)
	SaveRawDir    string   // optional directory to save raw stats.json / profile.folded / stderr.log
	Timeout       time.Duration
}

// RunSummary captures headline numbers for one measured run (used when Runs > 1).
type RunSummary struct {
	WallMs       float64 `json:"wall_ms"`
	UserCPUMs    float64 `json:"user_cpu_ms"`
	SysCPUMs     float64 `json:"sys_cpu_ms"`
	PeakRSSBytes int64   `json:"peak_rss_bytes"`
	GCTotalBytes int64   `json:"gc_total_bytes"`
	EvalCPUMs    float64 `json:"eval_cpu_ms"`
}

// MultiRunStats captures median/min/max across multiple runs.
type MultiRunStats struct {
	Runs           int          `json:"runs"`
	MedianWallMs   float64      `json:"median_wall_ms"`
	MinWallMs      float64      `json:"min_wall_ms"`
	MaxWallMs      float64      `json:"max_wall_ms"`
	MedianPeakRSS  int64        `json:"median_peak_rss_bytes"`
	MinPeakRSS     int64        `json:"min_peak_rss_bytes"`
	MaxPeakRSS     int64        `json:"max_peak_rss_bytes"`
	MedianEvalCPU  float64      `json:"median_eval_cpu_ms"`
	IndividualRuns []RunSummary `json:"individual_runs"`
}

// ProfileResult is the complete structured profiling output (serializable to JSON for LLM loops & `compare`).
type ProfileResult struct {
	SchemaVersion string             `json:"schema_version"`
	Timestamp     string             `json:"timestamp"`
	Evaluator     string             `json:"evaluator,omitempty"`
	NixVersion    string             `json:"nix_version"`
	Command       []string           `json:"command"`
	WorkDir       string             `json:"work_dir"`
	ExitCode      int                `json:"exit_code"`
	WallMs        float64            `json:"wall_ms"`
	Process       ProcessMetrics     `json:"process"`
	NixStats      *NixStats          `json:"nix_stats,omitempty"`
	IetsStats     *IetsStats         `json:"iets_stats,omitempty"`
	Derived       DerivedStats       `json:"derived"`
	Flamegraph     *FlamegraphSummary  `json:"flamegraph,omitempty"`
	CallTrace      *CallTraceSummary   `json:"call_trace,omitempty"`
	NixOSModules   *NixOSModuleSummary `json:"nixos_modules,omitempty"`
	MemoryTimeline []MemSample         `json:"memory_timeline,omitempty"`
	OOMKilled      bool                `json:"oom_killed,omitempty"`
	Anomalies      []Anomaly           `json:"anomalies"`
	MemoCandidates []MemoCandidate     `json:"memo_candidates,omitempty"`
	MultiRun       *MultiRunStats      `json:"multi_run,omitempty"`
	StdoutPreview string             `json:"stdout_preview,omitempty"`
	StdoutHash    string             `json:"stdout_hash,omitempty"`
	StderrPreview string             `json:"stderr_preview,omitempty"`
}

// Run executes the Nix evaluation under instrumentation and produces a ProfileResult.
func Run(ctx context.Context, opts Options) (*ProfileResult, error) {
	if opts.WorkDir == "" {
		wd, err := os.Getwd()
		if err == nil {
			opts.WorkDir = wd
		}
	}
	if opts.Runs <= 0 {
		opts.Runs = 1
	}
	if opts.TopN <= 0 {
		opts.TopN = 15
	}
	if opts.Freq < 0 {
		opts.Freq = 99
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	evalKind := normalizeEvaluator(opts.Evaluator)
	var nixVer string
	if evalKind == "iets" {
		nixVer = detectIetsVersion(ctx)
	} else {
		nixVer = detectNixVersion(ctx)
	}

	execSingle := func(o Options, freq int, saveRaw bool) (*ProfileResult, error) {
		if evalKind == "iets" {
			return runSingleIets(ctx, o, freq, saveRaw)
		}
		return runSingle(ctx, o, freq, saveRaw)
	}

	// Warmup runs (discarded)
	for i := 0; i < opts.Warmup; i++ {
		if _, err := execSingle(opts, opts.Freq, false); err != nil {
			return nil, fmt.Errorf("warmup run %d failed: %w", i+1, err)
		}
	}

	results := make([]*ProfileResult, 0, opts.Runs)
	for i := 0; i < opts.Runs; i++ {
		saveRaw := (i == 0) && opts.SaveRawDir != ""
		r, err := execSingle(opts, opts.Freq, saveRaw)
		if err != nil {
			return nil, err
		}
		r.NixVersion = nixVer
		r.Evaluator = evalKind
		results = append(results, r)
	}

	// Pick median run by WallMs
	chosen := results[0]
	if len(results) > 1 {
		sorted := make([]*ProfileResult, len(results))
		copy(sorted, results)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].WallMs < sorted[j].WallMs })
		chosen = sorted[len(sorted)/2]

		var walls, cpus []float64
		var rsses []int64
		var indiv []RunSummary
		for _, r := range results {
			walls = append(walls, r.WallMs)
			cpus = append(cpus, r.Derived.EvalCPUMs)
			rsses = append(rsses, r.Process.PeakRSSBytes)
			indiv = append(indiv, RunSummary{
				WallMs:       r.WallMs,
				UserCPUMs:    r.Process.UserCPUMs,
				SysCPUMs:     r.Process.SysCPUMs,
				PeakRSSBytes: r.Process.PeakRSSBytes,
				GCTotalBytes: r.Derived.GCTotalBytes,
				EvalCPUMs:    r.Derived.EvalCPUMs,
			})
		}
		sort.Float64s(walls)
		sort.Float64s(cpus)
		sort.Slice(rsses, func(i, j int) bool { return rsses[i] < rsses[j] })
		chosen.MultiRun = &MultiRunStats{
			Runs:           len(results),
			MedianWallMs:   medianFloat(walls),
			MinWallMs:      walls[0],
			MaxWallMs:      walls[len(walls)-1],
			MedianPeakRSS:  medianInt64(rsses),
			MinPeakRSS:     rsses[0],
			MaxPeakRSS:     rsses[len(rsses)-1],
			MedianEvalCPU:  medianFloat(cpus),
			IndividualRuns: indiv,
		}
		chosen.WallMs = chosen.MultiRun.MedianWallMs
		chosen.Process.PeakRSSBytes = chosen.MultiRun.MedianPeakRSS
	}

	// Smart auto-resample: if sampling at Freq > 0 yielded very few samples on a quick evaluation,
	// run one exact-call flamegraph pass (Freq=0 for nix, 1000Hz for iets) ONLY to enrich attribution.
	if opts.AutoResample && opts.Freq > 0 && chosen.ExitCode == 0 && chosen.WallMs < 350 &&
		(chosen.Flamegraph == nil || chosen.Flamegraph.TotalSamples < 10) {
		exactOpts := opts
		exactOpts.TraceCalls = false
		resampleFreq := 0
		if evalKind == "iets" {
			resampleFreq = 1000
		}
		if exactRun, err := execSingle(exactOpts, resampleFreq, false); err == nil && exactRun.Flamegraph != nil && exactRun.Flamegraph.TotalSamples > 0 {
			exactRun.Flamegraph.ResampledExact = (evalKind == "nix")
			chosen.Flamegraph = exactRun.Flamegraph
		}
	}

	chosen.NixOSModules = DetectNixOSModules(chosen, opts.TopN)
	chosen.Anomalies = DetectAnomalies(chosen)
	chosen.MemoCandidates = ComputeMemoizationCandidates(chosen, opts.TopN)
	return chosen, nil
}

func buildCommand(opts Options, statsPath, profilePath string, freq int) (string, []string) {
	if opts.Instantiate {
		args := []string{"--eval"}
		if !opts.UseEvalCache {
			args = append(args, "--option", "eval-cache", "false")
		}
		args = append(args,
			"--option", "eval-profiler", "flamegraph",
			"--option", "eval-profile-file", profilePath,
			"--option", "eval-profiler-frequency", strconv.Itoa(freq),
		)
		if opts.TraceIFD {
			args = append(args, "--option", "trace-import-from-derivation", "true")
		}
		if opts.TraceCalls {
			args = append(args, "--trace-function-calls")
		}
		if opts.Expr != "" {
			args = append(args, "-E", opts.Expr)
		}
		args = append(args, opts.ExtraNixArgs...)
		if opts.File != "" {
			args = append(args, opts.File)
		}
		return "nix-instantiate", args
	}

	args := []string{"eval"}
	if !opts.UseEvalCache {
		args = append(args, "--no-eval-cache")
	}
	if opts.Impure {
		args = append(args, "--impure")
	}
	args = append(args,
		"--eval-profiler", "flamegraph",
		"--eval-profile-file", profilePath,
		"--option", "eval-profiler-frequency", strconv.Itoa(freq),
	)
	if opts.TraceIFD {
		args = append(args, "--option", "trace-import-from-derivation", "true")
	}
	if opts.TraceCalls {
		args = append(args, "--trace-function-calls")
	}
	if opts.Expr != "" {
		args = append(args, "--expr", opts.Expr)
	}
	if opts.File != "" {
		args = append(args, "--file", opts.File)
	}
	args = append(args, opts.ExtraNixArgs...)
	if opts.Installable != "" {
		args = append(args, opts.Installable)
	}
	return "nix", args
}

func runSingle(ctx context.Context, opts Options, freq int, saveRaw bool) (*ProfileResult, error) {
	tmpDir, err := os.MkdirTemp("", "nixperf-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	statsPath := filepath.Join(tmpDir, "stats.json")
	profilePath := filepath.Join(tmpDir, "profile.folded")

	bin, args := buildCommand(opts, statsPath, profilePath, freq)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(),
		"NIX_SHOW_STATS=1",
		"NIX_COUNT_CALLS=1",
		"NIX_SHOW_STATS_PATH="+statsPath,
	)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to execute %s: %w", bin, err)
	}
	sampler := startMemSampler(cmd.Process.Pid, start, defaultMemSampleInterval)
	runErr := cmd.Wait()
	timeline, sampledPeakRSS := sampler.Stop()
	wall := time.Since(start)

	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return nil, fmt.Errorf("failed to execute %s: %w", bin, runErr)
		}
	}

	pm := extractProcessMetrics(cmd.ProcessState)
	if sampledPeakRSS > pm.PeakRSSBytes {
		pm.PeakRSSBytes = sampledPeakRSS
	}
	stderrStr := stderrBuf.String()
	oomKilled, exitCode := detectOOMKilled(ctx, exitCode, cmd.ProcessState, stderrStr, timeline, pm.PeakRSSBytes)

	res := &ProfileResult{
		SchemaVersion:  "1",
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
		Command:        append([]string{bin}, args...),
		WorkDir:        opts.WorkDir,
		ExitCode:       exitCode,
		WallMs:         float64(wall.Microseconds()) / 1000.0,
		Process:        pm,
		MemoryTimeline: timeline,
		OOMKilled:      oomKilled,
		StdoutPreview:  truncatePreview(stdoutBuf.String(), 300),
		StdoutHash:     hashNormalizedOutput(stdoutBuf.Bytes()),
		StderrPreview:  truncatePreview(filterNonTraceStderr(stderrStr), 600),
	}

	// Parse Nix stats JSON
	if rawStats, err := os.ReadFile(statsPath); err == nil && len(rawStats) > 0 {
		if parsed, err := ParseNixStats(rawStats); err == nil {
			res.NixStats = parsed
			res.Derived = ComputeDerivedStats(parsed, opts.WorkDir, opts.TopN)
		}
		if saveRaw && opts.SaveRawDir != "" {
			_ = os.MkdirAll(opts.SaveRawDir, 0o755)
			_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "stats.json"), rawStats, 0o644)
		}
	}

	// Parse folded flamegraph
	if rawProf, err := os.ReadFile(profilePath); err == nil && len(rawProf) > 0 {
		res.Flamegraph = ParseFlamegraph(rawProf, opts.WorkDir, freq, opts.TopN)
		if saveRaw && opts.SaveRawDir != "" {
			_ = os.MkdirAll(opts.SaveRawDir, 0o755)
			_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "profile.folded"), rawProf, 0o644)
		}
	}

	// Parse call trace & IFD lines from stderr
	ct := ParseCallTrace(stderrBuf.Bytes(), opts.WorkDir, opts.TopN)
	if ct.TotalEvents > 0 || len(ct.IFDEvents) > 0 {
		res.CallTrace = ct
	}
	if saveRaw && opts.SaveRawDir != "" {
		_ = os.MkdirAll(opts.SaveRawDir, 0o755)
		_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "stdout.txt"), stdoutBuf.Bytes(), 0o644)
		_ = os.WriteFile(filepath.Join(opts.SaveRawDir, "stderr.log"), stderrBuf.Bytes(), 0o644)
	}

	return res, nil
}

// LoadProfileJSON reads a previously saved ProfileResult JSON file.
func LoadProfileJSON(path string) (*ProfileResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r ProfileResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func detectNixVersion(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "nix", "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func filterNonTraceStderr(s string) string {
	var kept []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.HasPrefix(ln, "function-trace ") {
			continue
		}
		if strings.TrimSpace(ln) != "" {
			kept = append(kept, ln)
		}
	}
	return strings.Join(kept, "\n")
}

func truncatePreview(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// hashNormalizedOutput computes a SHA-256 hex digest of trimmed evaluator stdout.
// If the trimmed output is valid JSON, it compacts it first so pretty-printed `nix eval --json`
// and compact `iets eval --json` produce identical digests.
func hashNormalizedOutput(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if (trimmed[0] == '{' || trimmed[0] == '[' || trimmed[0] == '"') && json.Valid(trimmed) {
		var buf bytes.Buffer
		if err := json.Compact(&buf, trimmed); err == nil {
			trimmed = buf.Bytes()
		}
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:])
}

func medianFloat(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2.0
}

func medianInt64(sorted []int64) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}
