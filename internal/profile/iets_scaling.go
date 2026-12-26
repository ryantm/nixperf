package profile

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/report"
	"github.com/ryantm/nixperf/internal/stats"
)

// IetsParStats captures scheduler and contention telemetry emitted by `IETS_PAR_STATS=1`.
// Example real `iets 0.4.1` line:
//
//	parallel: fibers=13 tasks=19 effect-bails=0 steals=1 parks=2 fiber-parks=1 main-parks=1 main-wait=2ms busy=89ms deadlocks=0 main-stack-resident=144K
type IetsParStats struct {
	Fibers                 int64   `json:"fibers"`
	Tasks                  int64   `json:"tasks"`
	EffectBails            int64   `json:"effect_bails"`
	Steals                 int64   `json:"steals"`
	Parks                  int64   `json:"parks"`
	FiberParks             int64   `json:"fiber_parks"`
	MainParks              int64   `json:"main_parks"`
	MainWaitMs             float64 `json:"main_wait_ms"`
	BusyMs                 float64 `json:"busy_ms"`
	Deadlocks              int64   `json:"deadlocks"`
	MainStackResidentBytes int64   `json:"main_stack_resident_bytes,omitempty"`
	Handoffs               int64   `json:"handoffs,omitempty"`
	Spins                  int64   `json:"spins,omitempty"`
}

// ScalingOptions configures a multi-worker `iets` scaling and contention sweep.
type ScalingOptions struct {
	Expr         string        // --expr
	File         string        // --file
	Installable  string        // flake installable, e.g. .#packages.x86_64-linux.default
	ExtraNixArgs []string      // extra flags passed to `iets eval`
	Impure       bool          // pass --impure
	UseEvalCache bool          // default false (passes --no-cache)
	NoStrict     bool          // default false (passes --strict unless --json/--raw/--strict already set)
	Workers      []int         // worker counts to benchmark (default []int{1, 2, 4})
	Runs         int           // measured runs per worker count (default 3)
	Warmup       int           // warmup runs per worker count (default 0)
	WorkDir      string        // working directory (default cwd)
	Timeout      time.Duration // optional overall timeout
}

// WorkerScalingPoint records median and scheduler statistics for one `--workers N` configuration.
type WorkerScalingPoint struct {
	Workers            int           `json:"workers"`
	ExitCode           int           `json:"exit_code"`
	MedianWallMs       float64       `json:"median_wall_ms"`
	MinWallMs          float64       `json:"min_wall_ms"`
	MaxWallMs          float64       `json:"max_wall_ms"`
	UserCPUMs          float64       `json:"user_cpu_ms"`
	SysCPUMs           float64       `json:"sys_cpu_ms"`
	PeakRSSBytes       int64         `json:"peak_rss_bytes"`
	ArenaBytes         int64         `json:"arena_bytes"`
	ArenaMappedBytes   int64         `json:"arena_mapped_bytes"`
	CompileMs          float64       `json:"compile_ms"`
	Calls              int64         `json:"calls"`
	Thunks             int64         `json:"thunks"`
	Speedup            float64       `json:"speedup"`             // baseline(min workers) / wall(Nw)
	ParallelEfficiency float64       `json:"parallel_efficiency"` // speedup / (workers / baseline_workers)
	ArenaScaleRatio    float64       `json:"arena_scale_ratio"`   // arena(Nw) / arena(baseline)
	RSSOverheadRatio   float64       `json:"rss_overhead_ratio"`  // rss(Nw) / rss(baseline)
	ParStats           *IetsParStats `json:"par_stats,omitempty"`
	StderrPreview      string        `json:"stderr_preview,omitempty"`
}

// ScalingResult captures the complete multi-worker `iets` scaling and contention study.
type ScalingResult struct {
	SchemaVersion   string               `json:"schema_version"`
	Timestamp       string               `json:"timestamp"`
	IetsVersion     string               `json:"iets_version"`
	Target          string               `json:"target"`
	RunsPerWorker   int                  `json:"runs_per_worker"`
	BaselineWorkers int                  `json:"baseline_workers"`
	BestWorkers     int                  `json:"best_workers"`
	MaxSpeedup      float64              `json:"max_speedup"`
	ScalingVerdict  string               `json:"scaling_verdict"` // "GOOD_SCALING", "SUBLINEAR", "CONTENDED", "SINGLE_WORKER_ONLY"
	Diagnosis       string               `json:"diagnosis"`
	Points          []WorkerScalingPoint `json:"points"`
}

var (
	reParKV    = regexp.MustCompile(`([a-zA-Z0-9_-]+)=([^\s]+)`)
	reNumUnit  = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(ns|µs|us|ms|s)$`)
	reSizeUnit = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([KMGT]?i?B|[KMGT])$`)
)

// ParseIetsParStats parses the `parallel: ...` telemetry line emitted by `IETS_PAR_STATS=1`.
func ParseIetsParStats(stderr []byte) *IetsParStats {
	if len(stderr) == 0 {
		return nil
	}
	scanner := bufio.NewScanner(bytes.NewReader(stderr))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "parallel:") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "parallel:"))
		matches := reParKV.FindAllStringSubmatch(rest, -1)
		if len(matches) == 0 {
			continue
		}
		ps := &IetsParStats{}
		for _, m := range matches {
			k, v := m[1], m[2]
			switch k {
			case "fibers":
				ps.Fibers, _ = strconv.ParseInt(v, 10, 64)
			case "tasks":
				ps.Tasks, _ = strconv.ParseInt(v, 10, 64)
			case "effect-bails", "effect_bails":
				ps.EffectBails, _ = strconv.ParseInt(v, 10, 64)
			case "steals":
				ps.Steals, _ = strconv.ParseInt(v, 10, 64)
			case "parks":
				ps.Parks, _ = strconv.ParseInt(v, 10, 64)
			case "fiber-parks", "fiber_parks":
				ps.FiberParks, _ = strconv.ParseInt(v, 10, 64)
			case "main-parks", "main_parks":
				ps.MainParks, _ = strconv.ParseInt(v, 10, 64)
			case "main-wait", "main_wait":
				ps.MainWaitMs = parseParDurationMs(v)
			case "busy":
				ps.BusyMs = parseParDurationMs(v)
			case "deadlocks":
				ps.Deadlocks, _ = strconv.ParseInt(v, 10, 64)
			case "main-stack-resident", "main_stack_resident":
				ps.MainStackResidentBytes = parseParSizeBytes(v)
			case "handoffs":
				ps.Handoffs, _ = strconv.ParseInt(v, 10, 64)
			case "spins":
				ps.Spins, _ = strconv.ParseInt(v, 10, 64)
			}
		}
		return ps
	}
	return nil
}

func parseParDurationMs(s string) float64 {
	m := reNumUnit.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return v
	}
	val, _ := strconv.ParseFloat(m[1], 64)
	switch m[2] {
	case "ns":
		return val / 1e6
	case "µs", "us":
		return val / 1e3
	case "ms":
		return val
	case "s":
		return val * 1e3
	default:
		return val
	}
}

func parseParSizeBytes(s string) int64 {
	m := reSizeUnit.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return v
	}
	val, _ := strconv.ParseFloat(m[1], 64)
	switch strings.ToUpper(m[2]) {
	case "B":
		return int64(val)
	case "K", "KB", "KIB":
		return int64(val * 1024)
	case "M", "MB", "MIB":
		return int64(val * 1024 * 1024)
	case "G", "GB", "GIB":
		return int64(val * 1024 * 1024 * 1024)
	case "T", "TB", "TIB":
		return int64(val * 1024 * 1024 * 1024 * 1024)
	default:
		return int64(val)
	}
}

// RunIetsScaling sweeps `iets eval` across multiple `--workers` counts with `IETS_PAR_STATS=1`
// and `IETS_STATS=1`, measuring speedup, parallel efficiency, arena scaling, RSS overhead, and contention.
func RunIetsScaling(ctx context.Context, opts ScalingOptions) (*ScalingResult, error) {
	if opts.WorkDir == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.WorkDir = wd
		}
	}
	if opts.Runs <= 0 {
		opts.Runs = 3
	}
	workers := normalizeWorkerList(opts.Workers)
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	ietsVer := detectIetsVersion(ctx)
	points := make([]WorkerScalingPoint, 0, len(workers))

	for _, w := range workers {
		for i := 0; i < opts.Warmup; i++ {
			if _, err := runSingleIetsWorker(ctx, opts, w); err != nil {
				return nil, fmt.Errorf("iets scaling warmup (workers=%d, run=%d): %w", w, i+1, err)
			}
		}

		var runs []singleScalingRun
		for i := 0; i < opts.Runs; i++ {
			sr, err := runSingleIetsWorker(ctx, opts, w)
			if err != nil {
				return nil, fmt.Errorf("iets scaling run (workers=%d, run=%d): %w", w, i+1, err)
			}
			runs = append(runs, sr)
		}
		points = append(points, aggregateScalingRuns(w, runs))
	}

	baselineWorkers, bestWorkers, maxSpeedup, verdict, diagnosis := AnalyzeScaling(points)
	return &ScalingResult{
		SchemaVersion:   "1",
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
		IetsVersion:     ietsVer,
		Target:          describeScalingTarget(opts),
		RunsPerWorker:   opts.Runs,
		BaselineWorkers: baselineWorkers,
		BestWorkers:     bestWorkers,
		MaxSpeedup:      maxSpeedup,
		ScalingVerdict:  verdict,
		Diagnosis:       diagnosis,
		Points:          points,
	}, nil
}

type singleScalingRun struct {
	exitCode      int
	wallMs        float64
	userCPUMs     float64
	sysCPUMs      float64
	peakRSSBytes  int64
	ietsStats     *IetsStats
	parStats      *IetsParStats
	stderrPreview string
}

func buildIetsScalingArgs(opts ScalingOptions, workers int) []string {
	args := []string{"eval"}
	if !opts.UseEvalCache {
		args = append(args, "--no-cache")
	}
	if opts.Impure {
		args = append(args, "--impure")
	}
	args = append(args, "--workers", strconv.Itoa(workers))
	if !opts.NoStrict && !hasAnyFlag(opts.ExtraNixArgs, "--strict", "--json", "--raw") {
		args = append(args, "--strict")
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
	return args
}

func runSingleIetsWorker(ctx context.Context, opts ScalingOptions, workers int) (singleScalingRun, error) {
	args := buildIetsScalingArgs(opts, workers)
	cmd := exec.CommandContext(ctx, "iets", args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(),
		"IETS_STATS=1",
		"IETS_PAR_STATS=1",
		"IETS_PROGRESS=0",
	)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	start := time.Now()
	runErr := cmd.Run()
	wall := time.Since(start)

	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return singleScalingRun{}, fmt.Errorf("failed to execute iets: %w", runErr)
		}
	}

	pm := extractProcessMetrics(cmd.ProcessState)
	ist, _ := ParseIetsStats(stderrBuf.Bytes())
	ps := ParseIetsParStats(stderrBuf.Bytes())
	rss := pm.PeakRSSBytes
	if ist != nil && ist.RSSBytes > rss {
		rss = ist.RSSBytes
	}

	return singleScalingRun{
		exitCode:      exitCode,
		wallMs:        float64(wall.Microseconds()) / 1000.0,
		userCPUMs:     pm.UserCPUMs,
		sysCPUMs:      pm.SysCPUMs,
		peakRSSBytes:  rss,
		ietsStats:     ist,
		parStats:      ps,
		stderrPreview: truncatePreview(filterIetsNoiseStderr(stderrBuf.String()), 400),
	}, nil
}

func aggregateScalingRuns(workers int, runs []singleScalingRun) WorkerScalingPoint {
	if len(runs) == 0 {
		return WorkerScalingPoint{Workers: workers}
	}
	sorted := make([]singleScalingRun, len(runs))
	copy(sorted, runs)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].wallMs < sorted[j].wallMs })
	med := sorted[len(sorted)/2]

	walls := make([]float64, len(sorted))
	rsses := make([]float64, len(sorted))
	for i, r := range sorted {
		walls[i] = r.wallMs
		rsses[i] = float64(r.peakRSSBytes)
	}
	wallSummary := stats.Summary(walls)
	rssSummary := stats.Summary(rsses)

	pt := WorkerScalingPoint{
		Workers:       workers,
		ExitCode:      med.exitCode,
		MedianWallMs:  wallSummary.Median,
		MinWallMs:     wallSummary.Min,
		MaxWallMs:     wallSummary.Max,
		UserCPUMs:     med.userCPUMs,
		SysCPUMs:      med.sysCPUMs,
		PeakRSSBytes:  int64(rssSummary.Median),
		ParStats:      med.parStats,
		StderrPreview: med.stderrPreview,
	}
	if med.ietsStats != nil {
		pt.ArenaBytes = med.ietsStats.ArenaBytes
		pt.ArenaMappedBytes = med.ietsStats.ArenaMappedBytes
		pt.CompileMs = med.ietsStats.CompileMs
		pt.Calls = med.ietsStats.Calls
		pt.Thunks = med.ietsStats.Thunks
	}
	return pt
}

// AnalyzeScaling computes speedup, parallel efficiency, arena scaling, and RSS overhead relative to
// the lowest worker count in points (mutating derived ratios in place) and classifies contention.
func AnalyzeScaling(points []WorkerScalingPoint) (baselineWorkers, bestWorkers int, maxSpeedup float64, verdict, diagnosis string) {
	if len(points) == 0 {
		return 0, 0, 0, "SINGLE_WORKER_ONLY", "No scaling points collected."
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Workers < points[j].Workers })

	base := points[0]
	baselineWorkers = base.Workers
	bestWorkers = base.Workers
	maxSpeedup = 1.0

	var maxEff float64
	var anyMulti bool
	var maxMainWaitShare float64
	var totalDeadlocks, totalBails, totalParks, totalSteals int64
	var maxRSSOverhead float64 = 1.0

	for i := range points {
		p := &points[i]
		if base.MedianWallMs > 0 && p.MedianWallMs > 0 {
			p.Speedup = base.MedianWallMs / p.MedianWallMs
		} else {
			p.Speedup = 1.0
		}
		workerScale := float64(p.Workers) / float64(max(1, baselineWorkers))
		if workerScale > 0 {
			p.ParallelEfficiency = p.Speedup / workerScale
		}
		if base.ArenaBytes > 0 && p.ArenaBytes > 0 {
			p.ArenaScaleRatio = float64(p.ArenaBytes) / float64(base.ArenaBytes)
		} else if p.ArenaBytes > 0 {
			p.ArenaScaleRatio = 1.0
		}
		if base.PeakRSSBytes > 0 && p.PeakRSSBytes > 0 {
			p.RSSOverheadRatio = float64(p.PeakRSSBytes) / float64(base.PeakRSSBytes)
		} else if p.PeakRSSBytes > 0 {
			p.RSSOverheadRatio = 1.0
		}

		if p.Speedup > maxSpeedup {
			maxSpeedup = p.Speedup
			bestWorkers = p.Workers
		}
		if p.Workers > baselineWorkers {
			anyMulti = true
			if p.ParallelEfficiency > maxEff {
				maxEff = p.ParallelEfficiency
			}
			if p.RSSOverheadRatio > maxRSSOverhead {
				maxRSSOverhead = p.RSSOverheadRatio
			}
			if p.ParStats != nil {
				totalDeadlocks += p.ParStats.Deadlocks
				totalBails += p.ParStats.EffectBails
				totalParks += p.ParStats.Parks + p.ParStats.FiberParks + p.ParStats.MainParks
				totalSteals += p.ParStats.Steals
				if p.MedianWallMs > 0 {
					share := p.ParStats.MainWaitMs / p.MedianWallMs
					if share > maxMainWaitShare {
						maxMainWaitShare = share
					}
				}
			}
		}
	}

	if !anyMulti {
		return baselineWorkers, bestWorkers, maxSpeedup, "SINGLE_WORKER_ONLY", "Only one worker count was measured; pass multiple worker counts (e.g. 1,2,4) to measure scaling."
	}

	switch {
	case totalDeadlocks > 0 || maxSpeedup < 1.05 || (maxMainWaitShare >= 0.30 && maxSpeedup < 1.3):
		verdict = "CONTENDED"
		var reasons []string
		if totalDeadlocks > 0 {
			reasons = append(reasons, fmt.Sprintf("%d scheduler deadlock(s)", totalDeadlocks))
		}
		if maxSpeedup < 1.05 {
			reasons = append(reasons, fmt.Sprintf("no wall-time speedup (best %.2fx at %d workers)", maxSpeedup, bestWorkers))
		}
		if maxMainWaitShare >= 0.30 {
			reasons = append(reasons, fmt.Sprintf("main thread waited %.0f%% of wall time", maxMainWaitShare*100))
		}
		if totalBails > 0 {
			reasons = append(reasons, fmt.Sprintf("%d effect-bail(s)", totalBails))
		}
		if maxRSSOverhead >= 1.5 {
			reasons = append(reasons, fmt.Sprintf("%.2fx peak RSS overhead", maxRSSOverhead))
		}
		diagnosis = "Multi-worker evaluation did not scale cleanly (" + strings.Join(reasons, "; ") + "). Workload is likely sequential, too short to amortize fiber/arena overhead, or blocked on shared thunks."
	case maxSpeedup >= 1.5 && maxEff >= 0.55:
		verdict = "GOOD_SCALING"
		diagnosis = fmt.Sprintf("Strong parallel scaling: %.2fx speedup at %d workers (peak efficiency %.0f%%; steals=%d, parks=%d, peak RSS overhead %.2fx).",
			maxSpeedup, bestWorkers, maxEff*100, totalSteals, totalParks, maxRSSOverhead)
	default:
		verdict = "SUBLINEAR"
		diagnosis = fmt.Sprintf("Moderate sublinear scaling: %.2fx speedup at %d workers (peak efficiency %.0f%%; steals=%d, parks=%d, effect-bails=%d, peak RSS overhead %.2fx). Check Amdahl serial sections, IR compile time, or shared thunk dependencies.",
			maxSpeedup, bestWorkers, maxEff*100, totalSteals, totalParks, totalBails, maxRSSOverhead)
	}
	return baselineWorkers, bestWorkers, maxSpeedup, verdict, diagnosis
}

// FormatScalingLLM renders a concise Markdown scaling and scheduler-contention report.
func FormatScalingLLM(r *ScalingResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# `iets` Multi-Worker Scaling & Contention Profile — **%s**\n\n", r.ScalingVerdict)
	fmt.Fprintf(&b, "- **Evaluator**: `%s`\n", r.IetsVersion)
	if r.Target != "" {
		fmt.Fprintf(&b, "- **Target**: `%s`\n", r.Target)
	}
	fmt.Fprintf(&b, "- **Runs per worker count**: %d | **Best**: `%d` workers (**%.2fx** speedup vs `%d`w)\n",
		r.RunsPerWorker, r.BestWorkers, r.MaxSpeedup, r.BaselineWorkers)
	fmt.Fprintf(&b, "- **Diagnosis**: %s\n\n", r.Diagnosis)

	b.WriteString("## 1. Throughput & Memory Scaling\n\n")
	b.WriteString("| Workers | Median Wall | Range | Speedup | Efficiency | Peak RSS (Ratio) | Arena (Ratio) | Compile |\n")
	b.WriteString("| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, p := range r.Points {
		fmt.Fprintf(&b, "| %d | %.1f ms | %.1f–%.1f ms | %.2fx | %.0f%% | %.1f MiB (%.2fx) | %.2f MiB (%.2fx) | %.2f ms |\n",
			p.Workers, p.MedianWallMs, p.MinWallMs, p.MaxWallMs,
			p.Speedup, p.ParallelEfficiency*100.0,
			bytesToMiB(p.PeakRSSBytes), p.RSSOverheadRatio,
			bytesToMiB(p.ArenaBytes), p.ArenaScaleRatio,
			p.CompileMs)
	}
	b.WriteString("\n")

	hasPar := false
	for _, p := range r.Points {
		if p.ParStats != nil {
			hasPar = true
			break
		}
	}
	if hasPar {
		b.WriteString("## 2. Parallel Scheduler & Contention Stats (`IETS_PAR_STATS=1`)\n\n")
		b.WriteString("| Workers | Fibers | Tasks | Steals | Parks (Fiber/Main) | Effect Bails | Main Wait | Busy | Deadlocks | Stack RSS |\n")
		b.WriteString("| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
		for _, p := range r.Points {
			if p.ParStats == nil {
				fmt.Fprintf(&b, "| %d | — | — | — | — | — | — | — | — | — |\n", p.Workers)
				continue
			}
			ps := p.ParStats
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %d (%d/%d) | %d | %.1f ms | %.1f ms | %d | %.0f KiB |\n",
				p.Workers, fmtInt(ps.Fibers), fmtInt(ps.Tasks), fmtInt(ps.Steals),
				ps.Parks, ps.FiberParks, ps.MainParks, ps.EffectBails,
				ps.MainWaitMs, ps.BusyMs, ps.Deadlocks, float64(ps.MainStackResidentBytes)/1024.0)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// FormatScalingJSON formats ScalingResult as indented JSON.
func FormatScalingJSON(r *ScalingResult) (string, error) {
	return report.MarshalJSON(r)
}

func normalizeWorkerList(in []int) []int {
	if len(in) == 0 {
		return []int{1, 2, 4}
	}
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, w := range in {
		if w <= 0 || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	if len(out) == 0 {
		return []int{1, 2, 4}
	}
	sort.Ints(out)
	return out
}

func hasAnyFlag(args []string, flags ...string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f {
				return true
			}
		}
	}
	return false
}

func describeScalingTarget(opts ScalingOptions) string {
	switch {
	case opts.Installable != "":
		return opts.Installable
	case opts.File != "":
		return opts.File
	case opts.Expr != "":
		return truncatePreview(opts.Expr, 80)
	default:
		return "<unknown>"
	}
}
