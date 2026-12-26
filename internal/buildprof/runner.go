package buildprof

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
)

// SchemaVersion identifies the JSON schema version of BuildProfile outputs.
const SchemaVersion = "1"

// Options configures live `nix build` profiling or offline log analysis.
type Options struct {
	Installable string        `json:"installable,omitempty"`
	File        string        `json:"file,omitempty"`
	Attr        string        `json:"attr,omitempty"`
	Expr        string        `json:"expr,omitempty"`
	ExtraArgs   []string      `json:"extra_args,omitempty"`
	FromLog     string        `json:"from_log,omitempty"`
	WorkDir     string        `json:"work_dir,omitempty"`
	MaxJobs     int           `json:"max_jobs,omitempty"`
	Cores       int           `json:"cores,omitempty"`
	Impure      bool          `json:"impure,omitempty"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	LiveWriter  io.Writer     `json:"-"`
}

// CriticalNode represents one derivation on the weighted critical path.
type CriticalNode struct {
	DrvPath             string  `json:"drv_path"`
	Name                string  `json:"name"`
	Kind                string  `json:"kind"` // "build" or "substitute"
	DurationMs          float64 `json:"duration_ms"`
	CumulativeMs        float64 `json:"cumulative_ms"`
	ShareOfCriticalPct  float64 `json:"share_of_critical_pct"`
	ShareOfWallPct      float64 `json:"share_of_wall_pct"`
	WhatIfHalfSavedMs   float64 `json:"what_if_half_saved_ms"`
	WhatIfCachedSavedMs float64 `json:"what_if_cached_saved_ms"`
	DominantPhase       string  `json:"dominant_phase,omitempty"`
}

// PhaseSummary aggregates execution time for one stdenv phase across all built derivations.
type PhaseSummary struct {
	Phase      string  `json:"phase"`
	TotalMs    float64 `json:"total_ms"`
	SharePct   float64 `json:"share_pct"`
	Count      int     `json:"count"`
	MaxMs      float64 `json:"max_ms"`
	SlowestDrv string  `json:"slowest_drv,omitempty"`
}

// BuildProfile is the complete structured output of Nix build execution monitoring & analysis.
type BuildProfile struct {
	SchemaVersion string   `json:"schema_version"`
	Timestamp     string   `json:"timestamp"`
	NixVersion    string   `json:"nix_version,omitempty"`
	Command       []string `json:"command,omitempty"`
	Target        string   `json:"target,omitempty"`
	Source        string   `json:"source"` // "live" or "log"
	ExitCode      int      `json:"exit_code"`
	MaxJobs       int      `json:"max_jobs,omitempty"`
	Cores         int      `json:"cores,omitempty"`

	// Wall & phase timings
	WallTimeMs        float64 `json:"wall_time_ms"`
	EvalTimeMs        float64 `json:"eval_time_ms"`
	BuildPhaseWallMs  float64 `json:"build_phase_wall_ms"`
	SubstituteWallMs  float64 `json:"substitute_wall_ms"`
	TotalBuildWorkMs  float64 `json:"total_build_work_ms"`
	TotalSubstituteMs float64 `json:"total_substitute_ms"`
	TotalTransferMs   float64 `json:"total_transfer_ms"`
	TotalWaitMs       float64 `json:"total_wait_ms"`
	DownloadBytes     int64   `json:"download_bytes"`

	// Derivation counts & cache efficiency
	TotalDrvs        int     `json:"total_drvs"`
	LocalBuildCount  int     `json:"local_build_count"`
	CacheHitCount    int     `json:"cache_hit_count"`
	FailedBuildCount int     `json:"failed_build_count"`
	CacheHitRatePct  float64 `json:"cache_hit_rate_pct"`

	// Parallelism & slot utilization
	AvgParallelism    float64 `json:"avg_parallelism"`
	MaxParallelism    int     `json:"max_parallelism"`
	CoreEfficiencyPct float64 `json:"core_efficiency_pct"`
	IdleSlotFraction  float64 `json:"idle_slot_fraction"`

	// Weighted critical path
	CriticalPathMs     float64        `json:"critical_path_ms"`
	CriticalPathSource string         `json:"critical_path_source"` // "dag" or "timeline"
	CriticalPath       []CriticalNode `json:"critical_path,omitempty"`

	// Detailed breakdowns
	Derivations         []DrvExecution      `json:"derivations,omitempty"`
	PhaseBreakdown      []PhaseSummary      `json:"phase_breakdown,omitempty"`
	ConcurrencyTimeline []ConcurrencySample `json:"concurrency_timeline,omitempty"`
	Errors              []BuildError        `json:"errors,omitempty"`
	Anomalies           []BuildAnomaly      `json:"anomalies,omitempty"`

	// Diagnostics & graph metadata
	RealiseWaves   int      `json:"realise_waves"`
	IFDDetected    bool     `json:"ifd_detected,omitempty"`
	IFDWaveDetails []string `json:"ifd_wave_details,omitempty"`
	EventCount     int      `json:"event_count"`
	DAGLoaded      bool     `json:"dag_loaded,omitempty"`
	DAGNodeCount   int      `json:"dag_node_count,omitempty"`
	DAGEdgeCount   int      `json:"dag_edge_count,omitempty"`
}

// Run executes `nix build --log-format internal-json --no-link` (or analyzes `opts.FromLog`),
// streams live non-blocking ANSI progress updates to `opts.LiveWriter`, loads `.drv` DAG edges
// via `closure.LoadClosure` when `.drv` paths exist on disk, and returns a complete BuildProfile.
func Run(ctx context.Context, opts Options) (*BuildProfile, error) {
	if opts.FromLog != "" {
		raw, err := os.ReadFile(opts.FromLog)
		if err != nil {
			return nil, fmt.Errorf("read build log %q: %w", opts.FromLog, err)
		}
		trace, err := ParseLog(raw)
		if err != nil {
			return nil, err
		}
		g := loadExistingDrvGraph(collectTraceDrvPaths(trace))
		prof := buildProfileFromTrace(trace, g, opts, "log")
		prof.Target = opts.FromLog
		return prof, nil
	}

	if opts.Installable == "" && opts.Expr == "" && opts.File == "" && len(opts.ExtraArgs) == 0 {
		return nil, fmt.Errorf("no build target specified (provide Installable, Expr, File, or FromLog)")
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	args := buildNixArgs(opts)
	cmd := exec.CommandContext(runCtx, "nix", args...)
	if opts.WorkDir != "" {
		cmd.Dir = opts.WorkDir
	}

	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}

	startWall := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start nix build: %w", err)
	}

	parser := NewEventStreamParser()
	live := startLiveBuildMonitor(opts.LiveWriter, 100*time.Millisecond)

	var parserMu sync.Mutex
	var wg sync.WaitGroup

	readStream := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			now := time.Now()
			line := sc.Text()
			parserMu.Lock()
			_, _ = parser.FeedLine(line, now)
			var snap LiveSnapshot
			if live != nil {
				snap = parser.Snapshot(now)
			}
			parserMu.Unlock()
			if live != nil {
				live.Publish(snap)
			}
		}
	}

	wg.Add(2)
	go readStream(stderrPipe)
	go readStream(stdoutPipe)

	wg.Wait()
	waitErr := cmd.Wait()
	endWall := time.Now()

	if live != nil {
		live.Stop()
	}

	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	trace := parser.Finalize(endWall)
	wallMs := float64(endWall.Sub(startWall)) / float64(time.Millisecond)
	if wallMs > trace.WallTimeMs {
		trace.WallTimeMs = wallMs
	}

	g := loadExistingDrvGraph(collectTraceDrvPaths(trace))
	prof := buildProfileFromTrace(trace, g, opts, "live")
	prof.ExitCode = exitCode
	prof.Command = append([]string{"nix"}, args...)
	prof.NixVersion = detectNixVersion(ctx)
	prof.Target = resolveTargetLabel(opts)

	return prof, nil
}

// AnalyzeLog parses a raw Nix `internal-json` log byte buffer and produces a full BuildProfile
// using an optional pre-loaded closure.DrvGraph (may be nil). Pure offline analyzer suitable for
// unit tests and CI `-from-log` workflows.
func AnalyzeLog(logBytes []byte, g *closure.DrvGraph) (*BuildProfile, error) {
	return AnalyzeLogWithOptions(logBytes, g, Options{})
}

// AnalyzeLogWithOptions parses a raw Nix `internal-json` log byte buffer with explicit options
// (e.g. MaxJobs, Cores, Target metadata).
func AnalyzeLogWithOptions(logBytes []byte, g *closure.DrvGraph, opts Options) (*BuildProfile, error) {
	trace, err := ParseLog(logBytes)
	if err != nil {
		return nil, err
	}
	prof := buildProfileFromTrace(trace, g, opts, "log")
	if prof.Target == "" {
		prof.Target = resolveTargetLabel(opts)
	}
	return prof, nil
}

func buildNixArgs(opts Options) []string {
	args := []string{"build", "--log-format", "internal-json", "--no-link"}
	if opts.Impure {
		args = append(args, "--impure")
	}
	if opts.MaxJobs > 0 {
		args = append(args, "--max-jobs", strconv.Itoa(opts.MaxJobs))
	}
	if opts.Cores > 0 {
		args = append(args, "--cores", strconv.Itoa(opts.Cores))
	}
	if opts.Expr != "" {
		args = append(args, "--expr", opts.Expr)
	}
	if opts.File != "" {
		args = append(args, "--file", opts.File)
	}
	args = append(args, opts.ExtraArgs...)
	if opts.Attr != "" {
		args = append(args, opts.Attr)
	}
	if opts.Installable != "" {
		args = append(args, opts.Installable)
	}
	return args
}

func resolveTargetLabel(opts Options) string {
	switch {
	case opts.Installable != "":
		return opts.Installable
	case opts.File != "" && opts.Attr != "":
		return opts.File + "#" + opts.Attr
	case opts.File != "":
		return opts.File
	case opts.Expr != "":
		s := strings.TrimSpace(opts.Expr)
		if len(s) > 64 {
			return s[:61] + "..."
		}
		return s
	case opts.FromLog != "":
		return opts.FromLog
	default:
		return ""
	}
}

func detectNixVersion(ctx context.Context) string {
	vctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, "nix", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func collectTraceDrvPaths(t *ParsedTrace) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		p = closure.StripDrvOutputSuffix(p)
		if p == "" || !strings.HasSuffix(p, ".drv") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, d := range t.Derivations {
		add(d.DrvPath)
	}
	for _, p := range t.PlannedDrvs {
		add(p)
	}
	sort.Strings(out)
	return out
}

func loadExistingDrvGraph(paths []string) *closure.DrvGraph {
	var existing []string
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			existing = append(existing, p)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	g, err := closure.LoadClosure(existing)
	if err != nil || g == nil || len(g.Nodes) == 0 {
		return nil
	}
	return g
}

func buildProfileFromTrace(trace *ParsedTrace, g *closure.DrvGraph, opts Options, source string) *BuildProfile {
	prof := &BuildProfile{
		SchemaVersion:       SchemaVersion,
		Timestamp:           time.Now().UTC().Format(time.RFC3339),
		Source:              source,
		MaxJobs:             opts.MaxJobs,
		Cores:               opts.Cores,
		WallTimeMs:          round2(trace.WallTimeMs),
		EvalTimeMs:          round2(trace.EvalTimeMs),
		BuildPhaseWallMs:    round2(trace.BuildPhaseWallMs),
		SubstituteWallMs:    round2(trace.SubstituteWallMs),
		TotalBuildWorkMs:    round2(trace.TotalBuildWorkMs),
		TotalSubstituteMs:   round2(trace.TotalSubstituteMs),
		TotalTransferMs:     round2(trace.TotalTransferMs),
		TotalWaitMs:         round2(trace.TotalWaitMs),
		DownloadBytes:       trace.DownloadBytes,
		Derivations:         trace.Derivations,
		ConcurrencyTimeline: trace.ConcurrencyTimeline,
		Errors:              trace.Errors,
		RealiseWaves:        trace.RealiseWaves,
		IFDDetected:         trace.IFDDetected,
		IFDWaveDetails:      trace.IFDWaveDetails,
		EventCount:          trace.EventCount,
	}

	// Enrich substituted derivations with matching DrvPath from DrvGraph when available.
	if g != nil && len(g.Nodes) > 0 {
		prof.DAGLoaded = true
		prof.DAGNodeCount = len(g.Nodes)
		prof.DAGEdgeCount = len(g.Edges)

		outPathToDrv := make(map[string]string, len(g.Nodes))
		for drvPath, node := range g.Nodes {
			if node == nil {
				continue
			}
			for _, o := range node.Outputs {
				if o.Path != "" {
					outPathToDrv[o.Path] = drvPath
				}
			}
		}
		for i := range prof.Derivations {
			if prof.Derivations[i].DrvPath == "" && prof.Derivations[i].StorePath != "" {
				if dp, ok := outPathToDrv[prof.Derivations[i].StorePath]; ok {
					prof.Derivations[i].DrvPath = dp
					if node := g.Nodes[dp]; node != nil && node.ShortName() != "" {
						prof.Derivations[i].Name = node.ShortName()
					}
				}
			}
		}
	}

	// Counts & cache hit rate.
	for _, d := range prof.Derivations {
		switch d.Kind {
		case "build":
			prof.LocalBuildCount++
			if d.Status == "failed" {
				prof.FailedBuildCount++
			}
		case "substitute", "copy":
			prof.CacheHitCount++
		}
	}
	prof.TotalDrvs = prof.LocalBuildCount + prof.CacheHitCount
	if prof.TotalDrvs > 0 {
		prof.CacheHitRatePct = round2(100.0 * float64(prof.CacheHitCount) / float64(prof.TotalDrvs))
	}

	// Phase breakdown across all derivations.
	prof.PhaseBreakdown = computePhaseBreakdown(prof.Derivations)

	// Parallelism & slot utilization.
	avgPar, maxPar := computeParallelism(prof.Derivations, prof.ConcurrencyTimeline, prof.BuildPhaseWallMs)
	prof.AvgParallelism = round2(avgPar)
	prof.MaxParallelism = maxPar

	slots := opts.MaxJobs
	if slots <= 0 && source == "live" {
		slots = runtime.NumCPU()
	}
	if slots < maxPar {
		slots = maxPar
	}
	if slots > 0 {
		eff := clamp(100.0*avgPar/float64(slots), 0, 100)
		prof.CoreEfficiencyPct = round2(eff)
		prof.IdleSlotFraction = round4(clamp(1.0-avgPar/float64(slots), 0, 1))
	}

	// Weighted critical path.
	cpNodes, cpMs, cpSrc := ComputeCriticalPath(prof.Derivations, g, prof.WallTimeMs)
	prof.CriticalPath = cpNodes
	prof.CriticalPathMs = round2(cpMs)
	prof.CriticalPathSource = cpSrc

	// Build anomalies (BRT001–BRT008).
	prof.Anomalies = DetectAnomalies(prof)

	return prof
}

func computePhaseBreakdown(drvs []DrvExecution) []PhaseSummary {
	type agg struct {
		totalMs    float64
		count      int
		maxMs      float64
		slowestDrv string
	}
	byPhase := make(map[string]*agg)
	grandTotal := 0.0
	for _, d := range drvs {
		for _, ph := range d.Phases {
			if ph.Name == "" {
				continue
			}
			a := byPhase[ph.Name]
			if a == nil {
				a = &agg{}
				byPhase[ph.Name] = a
			}
			a.totalMs += ph.DurationMs
			a.count++
			if ph.DurationMs >= a.maxMs {
				a.maxMs = ph.DurationMs
				a.slowestDrv = d.Name
			}
			grandTotal += ph.DurationMs
		}
	}
	if len(byPhase) == 0 {
		return nil
	}
	out := make([]PhaseSummary, 0, len(byPhase))
	for name, a := range byPhase {
		share := 0.0
		if grandTotal > 0 {
			share = 100.0 * a.totalMs / grandTotal
		}
		out = append(out, PhaseSummary{
			Phase:      name,
			TotalMs:    round2(a.totalMs),
			SharePct:   round2(share),
			Count:      a.count,
			MaxMs:      round2(a.maxMs),
			SlowestDrv: a.slowestDrv,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalMs != out[j].TotalMs {
			return out[i].TotalMs > out[j].TotalMs
		}
		return out[i].Phase < out[j].Phase
	})
	return out
}

func computeParallelism(drvs []DrvExecution, timeline []ConcurrencySample, buildWallMs float64) (avgPar float64, maxPar int) {
	// Primary exact calculation: sweep-line over measured derivation intervals [StartMs, EndMs].
	type event struct {
		t     float64
		delta int
	}
	var events []event
	var totalWorkMs float64
	minT := math.Inf(1)
	maxT := math.Inf(-1)

	for _, d := range drvs {
		if d.DurationMs <= 0 && d.EndMs <= d.StartMs {
			continue
		}
		end := d.EndMs
		if end <= d.StartMs {
			end = d.StartMs + d.DurationMs
		}
		events = append(events, event{t: d.StartMs, delta: +1}, event{t: end, delta: -1})
		totalWorkMs += end - d.StartMs
		if d.StartMs < minT {
			minT = d.StartMs
		}
		if end > maxT {
			maxT = end
		}
	}

	if len(events) > 0 {
		// Process endings (-1) before starts (+1) at identical timestamps so instantaneous
		// handoffs don't inflate peak parallelism.
		sort.Slice(events, func(i, j int) bool {
			if events[i].t != events[j].t {
				return events[i].t < events[j].t
			}
			return events[i].delta < events[j].delta
		})
		cur := 0
		for _, e := range events {
			cur += e.delta
			if cur > maxPar {
				maxPar = cur
			}
		}
		span := maxT - minT
		if span <= 0 {
			span = buildWallMs
		}
		if span > 0 {
			avgPar = totalWorkMs / span
		}
		return avgPar, maxPar
	}

	// Fallback to discrete ConcurrencyTimeline step integration.
	if len(timeline) == 0 {
		return 0, 0
	}
	for _, s := range timeline {
		if s.TotalActive > maxPar {
			maxPar = s.TotalActive
		}
	}
	if len(timeline) == 1 {
		return float64(timeline[0].TotalActive), maxPar
	}
	area := 0.0
	span := timeline[len(timeline)-1].TimeMs - timeline[0].TimeMs
	for i := 0; i < len(timeline)-1; i++ {
		dt := timeline[i+1].TimeMs - timeline[i].TimeMs
		if dt > 0 {
			area += float64(timeline[i].TotalActive) * dt
		}
	}
	if span > 0 {
		avgPar = area / span
	}
	return avgPar, maxPar
}

// ComputeCriticalPath computes the exact longest-duration dependency chain across `g` weighted
// by measured derivation durations, including exact what-if savings (`WhatIfHalfSavedMs`,
// `WhatIfCachedSavedMs`) that account for parallel sibling branches becoming critical.
// Falls back cleanly to an interval-precedence timeline DAG when `g` is nil or disjoint.
func ComputeCriticalPath(drvs []DrvExecution, g *closure.DrvGraph, wallTimeMs float64) (nodes []CriticalNode, totalMs float64, source string) {
	if len(drvs) == 0 {
		return nil, 0, "timeline"
	}

	// Build lookup from DrvPath (and output StorePath) to measured DrvExecution.
	execByKey := make(map[string]*DrvExecution, len(drvs))
	for i := range drvs {
		d := &drvs[i]
		key := drvKey(*d, i)
		if existing, ok := execByKey[key]; !ok || d.DurationMs > existing.DurationMs {
			execByKey[key] = d
		}
	}

	// Attempt exact DAG critical path when DrvGraph overlaps with executed derivations.
	if g != nil && len(g.Nodes) > 0 {
		weightByDrv := make(map[string]float64, len(g.Nodes))
		execByDrv := make(map[string]*DrvExecution, len(drvs))

		outToDrv := make(map[string]string, len(g.Nodes))
		for dp, node := range g.Nodes {
			if node == nil {
				continue
			}
			for _, o := range node.Outputs {
				if o.Path != "" {
					outToDrv[o.Path] = dp
				}
			}
		}

		matched := 0
		for i := range drvs {
			d := &drvs[i]
			dp := d.DrvPath
			if dp == "" && d.StorePath != "" {
				dp = outToDrv[d.StorePath]
			}
			if dp != "" {
				if _, exists := g.Nodes[dp]; exists {
					matched++
					if d.DurationMs > weightByDrv[dp] {
						weightByDrv[dp] = d.DurationMs
						execByDrv[dp] = d
					}
				}
			}
		}

		if matched > 0 {
			adj := buildDAGAdj(g)
			// Collect all nodes (including any executed drvs not in g as isolated nodes).
			allNodes := make([]string, 0, len(g.Nodes)+len(drvs))
			inSet := make(map[string]bool, len(g.Nodes)+len(drvs))
			for dp := range g.Nodes {
				allNodes = append(allNodes, dp)
				inSet[dp] = true
			}
			for i := range drvs {
				d := &drvs[i]
				dp := d.DrvPath
				if dp == "" && d.StorePath != "" {
					dp = outToDrv[d.StorePath]
				}
				if dp == "" {
					dp = drvKey(*d, i)
				}
				if !inSet[dp] {
					inSet[dp] = true
					allNodes = append(allNodes, dp)
					weightByDrv[dp] = d.DurationMs
					execByDrv[dp] = d
				}
			}
			sort.Strings(allNodes)

			origLen, chain := dagLongestPath(allNodes, adj, weightByDrv)
			// Filter to nodes with measured execution (>0 weight or present in execByDrv),
			// ordered chronologically from earliest dependency (leaf) to final target (root).
			var filtered []string
			for _, dp := range chain {
				if weightByDrv[dp] > 0 || execByDrv[dp] != nil {
					filtered = append(filtered, dp)
				}
			}

			cum := 0.0
			nodes = make([]CriticalNode, 0, len(filtered))
			for _, dp := range filtered {
				dur := weightByDrv[dp]
				cum += dur

				// Exact what-if recomputation over the entire DAG!
				halfSaved := 0.0
				cachedSaved := 0.0
				if dur > 0 {
					weightByDrv[dp] = dur * 0.5
					newHalf, _ := dagLongestPath(allNodes, adj, weightByDrv)
					halfSaved = math.Max(0, origLen-newHalf)

					weightByDrv[dp] = 0
					newCached, _ := dagLongestPath(allNodes, adj, weightByDrv)
					cachedSaved = math.Max(0, origLen-newCached)

					weightByDrv[dp] = dur
				}

				name := closure.StoreBasename(dp)
				kind := "build"
				domPhase := ""
				if ex := execByDrv[dp]; ex != nil {
					if ex.Name != "" {
						name = ex.Name
					}
					if ex.Kind != "" {
						kind = ex.Kind
					}
					domPhase = dominantPhaseName(ex.Phases)
				} else if node := g.Nodes[dp]; node != nil {
					name = node.ShortName()
				}

				shareCrit := 0.0
				if origLen > 0 {
					shareCrit = 100.0 * dur / origLen
				}
				shareWall := 0.0
				if wallTimeMs > 0 {
					shareWall = 100.0 * dur / wallTimeMs
				}

				nodes = append(nodes, CriticalNode{
					DrvPath:             dp,
					Name:                name,
					Kind:                kind,
					DurationMs:          round2(dur),
					CumulativeMs:        round2(cum),
					ShareOfCriticalPct:  round2(shareCrit),
					ShareOfWallPct:      round2(shareWall),
					WhatIfHalfSavedMs:   round2(halfSaved),
					WhatIfCachedSavedMs: round2(cachedSaved),
					DominantPhase:       domPhase,
				})
			}
			return nodes, origLen, "dag"
		}
	}

	// Fallback: timeline interval-precedence DAG (no .drv graph available on disk).
	// Edge u -> v exists when v finished before or at u's start (v.EndMs <= u.StartMs + eps).
	// Cap pairwise edges if huge log to stay O(N^2) fast (typical builds have <2000 drvs).
	n := len(drvs)
	keys := make([]string, n)
	weight := make(map[string]float64, n)
	byKey := make(map[string]*DrvExecution, n)
	adj := make(map[string][]string, n)

	for i := range drvs {
		k := drvKey(drvs[i], i)
		keys[i] = k
		weight[k] = drvs[i].DurationMs
		byKey[k] = &drvs[i]
	}

	if n <= 2000 {
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				if i == j {
					continue
				}
				// j strictly precedes i chronologically.
				if drvs[j].EndMs <= drvs[i].StartMs+1e-6 && drvs[j].StartMs < drvs[i].StartMs {
					adj[keys[i]] = append(adj[keys[i]], keys[j])
				}
			}
		}
	}

	origLen, chain := dagLongestPath(keys, adj, weight)
	cum := 0.0
	nodes = make([]CriticalNode, 0, len(chain))
	for _, k := range chain {
		ex := byKey[k]
		dur := weight[k]
		cum += dur

		halfSaved := 0.0
		cachedSaved := 0.0
		if dur > 0 {
			weight[k] = dur * 0.5
			newHalf, _ := dagLongestPath(keys, adj, weight)
			halfSaved = math.Max(0, origLen-newHalf)

			weight[k] = 0
			newCached, _ := dagLongestPath(keys, adj, weight)
			cachedSaved = math.Max(0, origLen-newCached)

			weight[k] = dur
		}

		shareCrit := 0.0
		if origLen > 0 {
			shareCrit = 100.0 * dur / origLen
		}
		shareWall := 0.0
		if wallTimeMs > 0 {
			shareWall = 100.0 * dur / wallTimeMs
		}

		dp := ex.DrvPath
		if dp == "" {
			dp = ex.StorePath
		}
		nodes = append(nodes, CriticalNode{
			DrvPath:             dp,
			Name:                ex.Name,
			Kind:                ex.Kind,
			DurationMs:          round2(dur),
			CumulativeMs:        round2(cum),
			ShareOfCriticalPct:  round2(shareCrit),
			ShareOfWallPct:      round2(shareWall),
			WhatIfHalfSavedMs:   round2(halfSaved),
			WhatIfCachedSavedMs: round2(cachedSaved),
			DominantPhase:       dominantPhaseName(ex.Phases),
		})
	}
	return nodes, origLen, "timeline"
}

func buildDAGAdj(g *closure.DrvGraph) map[string][]string {
	adj := make(map[string][]string, len(g.Nodes))
	seenEdge := make(map[string]map[string]bool, len(g.Nodes))
	addEdge := func(from, to string) {
		if from == "" || to == "" || from == to {
			return
		}
		if _, ok := g.Nodes[to]; !ok {
			return
		}
		if seenEdge[from] == nil {
			seenEdge[from] = make(map[string]bool)
		}
		if !seenEdge[from][to] {
			seenEdge[from][to] = true
			adj[from] = append(adj[from], to)
		}
	}
	for _, e := range g.Edges {
		addEdge(e.From, e.To)
	}
	for dp, node := range g.Nodes {
		if node == nil {
			continue
		}
		for dep := range node.InputDrvs {
			addEdge(dp, dep)
		}
	}
	for k := range adj {
		sort.Strings(adj[k])
	}
	return adj
}

// dagLongestPath returns the maximum total weight across all directed paths in the DAG
// (where edges point from dependent -> dependency) and the path ordered from leaf dependency
// to final dependent (chronological build order). Safe against cycles.
func dagLongestPath(allNodes []string, adj map[string][]string, weight map[string]float64) (float64, []string) {
	memo := make(map[string]float64, len(allNodes))
	nextChoice := make(map[string]string, len(allNodes))
	state := make(map[string]uint8, len(allNodes)) // 0=unvisited, 1=visiting, 2=done

	var dfs func(u string) float64
	dfs = func(u string) float64 {
		if state[u] == 2 {
			return memo[u]
		}
		if state[u] == 1 {
			// Cycle guard: break cycle cleanly.
			return 0
		}
		state[u] = 1
		bestChild := 0.0
		bestNext := ""
		for _, v := range adj[u] {
			if state[v] == 1 {
				continue
			}
			cand := dfs(v)
			if cand > bestChild || (cand == bestChild && bestNext == "" && cand > 0) {
				bestChild = cand
				bestNext = v
			}
		}
		val := weight[u] + bestChild
		memo[u] = val
		nextChoice[u] = bestNext
		state[u] = 2
		return val
	}

	bestTotal := -1.0
	bestStart := ""
	for _, u := range allNodes {
		v := dfs(u)
		if v > bestTotal {
			bestTotal = v
			bestStart = u
		}
	}
	if bestTotal < 0 || bestStart == "" {
		return 0, nil
	}

	// Reconstruct root -> leaf, then reverse to chronological leaf -> root order.
	var rev []string
	seen := make(map[string]bool)
	for cur := bestStart; cur != "" && !seen[cur]; cur = nextChoice[cur] {
		seen[cur] = true
		rev = append(rev, cur)
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return bestTotal, rev
}

func drvKey(d DrvExecution, idx int) string {
	if d.DrvPath != "" {
		return d.DrvPath
	}
	if d.StorePath != "" {
		return d.StorePath
	}
	return fmt.Sprintf("drv#%d:%s", idx, d.Name)
}

func dominantPhaseName(phases []PhaseSpan) string {
	best := ""
	bestDur := 0.0
	for _, ph := range phases {
		if ph.DurationMs > bestDur {
			bestDur = ph.DurationMs
			best = ph.Name
		}
	}
	return best
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// liveBuildMonitor asynchronously renders non-blocking ~10 Hz ANSI build status lines
// to an io.Writer so slow terminals never stall nix build stderr draining.
type liveBuildMonitor struct {
	w        io.Writer
	interval time.Duration

	mu     sync.Mutex
	closed bool
	latest *LiveSnapshot
	dirty  bool

	notify     chan struct{}
	stopCh     chan struct{}
	writerDone chan struct{}
	stopOnce   sync.Once
}

func startLiveBuildMonitor(w io.Writer, interval time.Duration) *liveBuildMonitor {
	if w == nil {
		return nil
	}
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	m := &liveBuildMonitor{
		w:          w,
		interval:   interval,
		notify:     make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		writerDone: make(chan struct{}),
	}
	go m.loop()
	return m
}

func (m *liveBuildMonitor) Publish(snap LiveSnapshot) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	s := snap
	m.latest = &s
	m.dirty = true
	m.mu.Unlock()

	select {
	case m.notify <- struct{}{}:
	default:
	}
}

func (m *liveBuildMonitor) Stop() {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.stopCh)
	})
	<-m.writerDone
}

func (m *liveBuildMonitor) loop() {
	defer close(m.writerDone)

	var lastEmit time.Time
	emitted := false

	emitLatest := func(force bool) {
		if !force && !lastEmit.IsZero() && time.Since(lastEmit) < m.interval {
			return
		}
		m.mu.Lock()
		if !m.dirty || m.latest == nil {
			m.mu.Unlock()
			return
		}
		snap := *m.latest
		m.dirty = false
		m.mu.Unlock()

		_, _ = io.WriteString(m.w, formatLiveBuildLine(snap))
		lastEmit = time.Now()
		emitted = true
	}

	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			if emitted {
				_, _ = io.WriteString(m.w, "\r\033[2K")
			}
			return
		case <-m.notify:
			emitLatest(!emitted)
		case <-ticker.C:
			emitLatest(false)
		}
	}
}

func formatLiveBuildLine(s LiveSnapshot) string {
	elapsed := s.Elapsed.Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	cur := s.CurrentDrv
	if len(cur) > 32 {
		cur = cur[:29] + "..."
	}
	phase := ""
	if s.CurrentPhase != "" {
		phase = " [" + s.CurrentPhase + "]"
	}
	curPart := ""
	if cur != "" {
		curPart = fmt.Sprintf(" | %s%s", cur, phase)
	}
	return fmt.Sprintf("\r[nixperf build] %.1fs | builds=%d/%d (active=%d, wait=%d) | subs=%d/%d | dl=%s%s\033[K",
		elapsed, s.BuildsDone, s.BuildsExpected, s.ActiveBuilds, s.WaitingBuilds,
		s.SubsDone, s.SubsExpected, formatBytes(s.DownloadBytes), curPart)
}
