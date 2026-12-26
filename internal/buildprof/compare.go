package buildprof

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// DrvDiffEntry captures duration and cache-state changes for one derivation across two builds.
type DrvDiffEntry struct {
	Name       string  `json:"name"`
	BeforeKind string  `json:"before_kind,omitempty"`
	AfterKind  string  `json:"after_kind,omitempty"`
	BeforeMs   float64 `json:"before_ms"`
	AfterMs    float64 `json:"after_ms"`
	DeltaMs    float64 `json:"delta_ms"`
	DeltaPct   float64 `json:"delta_pct"`
}

// PhaseDelta captures before/after total duration changes for one stdenv build phase.
type PhaseDelta struct {
	Phase    string  `json:"phase"`
	BeforeMs float64 `json:"before_ms"`
	AfterMs  float64 `json:"after_ms"`
	DeltaMs  float64 `json:"delta_ms"`
	DeltaPct float64 `json:"delta_pct"`
}

// BuildDiff summarizes execution time, critical path, cache-hit, derivation, phase,
// and anomaly regressions/improvements between two BuildProfile snapshots.
type BuildDiff struct {
	SchemaVersion string `json:"schema_version"`
	BeforeTarget  string `json:"before_target,omitempty"`
	AfterTarget   string `json:"after_target,omitempty"`
	Verdict       string `json:"verdict"` // "improved", "regressed", "mixed", "unchanged"

	BeforeWallTimeMs float64 `json:"before_wall_time_ms"`
	AfterWallTimeMs  float64 `json:"after_wall_time_ms"`
	WallTimeDeltaMs  float64 `json:"wall_time_delta_ms"`
	WallTimeDeltaPct float64 `json:"wall_time_delta_pct"`

	BeforeEvalTimeMs float64 `json:"before_eval_time_ms"`
	AfterEvalTimeMs  float64 `json:"after_eval_time_ms"`
	EvalTimeDeltaMs  float64 `json:"eval_time_delta_ms"`
	EvalTimeDeltaPct float64 `json:"eval_time_delta_pct"`

	BeforeCriticalPathMs float64 `json:"before_critical_path_ms"`
	AfterCriticalPathMs  float64 `json:"after_critical_path_ms"`
	CriticalPathDeltaMs  float64 `json:"critical_path_delta_ms"`
	CriticalPathDeltaPct float64 `json:"critical_path_delta_pct"`

	BeforeCacheHitRatePct   float64 `json:"before_cache_hit_rate_pct"`
	AfterCacheHitRatePct    float64 `json:"after_cache_hit_rate_pct"`
	CacheHitRateDeltaPctPts float64 `json:"cache_hit_rate_delta_pct_pts"`
	CacheHitCountDelta      int     `json:"cache_hit_count_delta"`
	LocalBuildCountDelta    int     `json:"local_build_count_delta"`
	DownloadBytesDelta      int64   `json:"download_bytes_delta"`
	AvgParallelismDelta     float64 `json:"avg_parallelism_delta"`

	NewlyRebuilt        []DrvDiffEntry `json:"newly_rebuilt,omitempty"`
	NewlyCached         []DrvDiffEntry `json:"newly_cached,omitempty"`
	SlowestRegressions  []DrvDiffEntry `json:"slowest_regressions,omitempty"`
	FastestImprovements []DrvDiffEntry `json:"fastest_improvements,omitempty"`
	PhaseDeltas         []PhaseDelta   `json:"phase_deltas,omitempty"`
	NewAnomalies        []BuildAnomaly `json:"new_anomalies,omitempty"`
	ResolvedAnomalies   []BuildAnomaly `json:"resolved_anomalies,omitempty"`
}

// CompareBuilds computes a structured performance diff between a baseline (`before`)
// and candidate (`after`) BuildProfile.
func CompareBuilds(before, after *BuildProfile) *BuildDiff {
	if before == nil {
		before = &BuildProfile{}
	}
	if after == nil {
		after = &BuildProfile{}
	}

	diff := &BuildDiff{
		SchemaVersion:           SchemaVersion,
		BeforeTarget:            before.Target,
		AfterTarget:             after.Target,
		BeforeWallTimeMs:        before.WallTimeMs,
		AfterWallTimeMs:         after.WallTimeMs,
		WallTimeDeltaMs:         round2(after.WallTimeMs - before.WallTimeMs),
		WallTimeDeltaPct:        round2(pctDelta(before.WallTimeMs, after.WallTimeMs)),
		BeforeEvalTimeMs:        before.EvalTimeMs,
		AfterEvalTimeMs:         after.EvalTimeMs,
		EvalTimeDeltaMs:         round2(after.EvalTimeMs - before.EvalTimeMs),
		EvalTimeDeltaPct:        round2(pctDelta(before.EvalTimeMs, after.EvalTimeMs)),
		BeforeCriticalPathMs:    before.CriticalPathMs,
		AfterCriticalPathMs:     after.CriticalPathMs,
		CriticalPathDeltaMs:     round2(after.CriticalPathMs - before.CriticalPathMs),
		CriticalPathDeltaPct:    round2(pctDelta(before.CriticalPathMs, after.CriticalPathMs)),
		BeforeCacheHitRatePct:   before.CacheHitRatePct,
		AfterCacheHitRatePct:    after.CacheHitRatePct,
		CacheHitRateDeltaPctPts: round2(after.CacheHitRatePct - before.CacheHitRatePct),
		CacheHitCountDelta:      after.CacheHitCount - before.CacheHitCount,
		LocalBuildCountDelta:    after.LocalBuildCount - before.LocalBuildCount,
		DownloadBytesDelta:      after.DownloadBytes - before.DownloadBytes,
		AvgParallelismDelta:     round2(after.AvgParallelism - before.AvgParallelism),
	}

	// Compare per-derivation timing & cache status keyed by derivation Name.
	type drvAgg struct {
		kind string
		ms   float64
	}
	aggDrvs := func(list []DrvExecution) map[string]drvAgg {
		m := make(map[string]drvAgg, len(list))
		for _, d := range list {
			name := d.Name
			if name == "" {
				name = d.DrvPath
			}
			cur := m[name]
			cur.ms += d.DurationMs
			// If any execution for this name was a local build, classify as build.
			if cur.kind == "" || d.Kind == "build" {
				cur.kind = d.Kind
			}
			m[name] = cur
		}
		return m
	}

	beforeDrvs := aggDrvs(before.Derivations)
	afterDrvs := aggDrvs(after.Derivations)
	allNames := make(map[string]bool, len(beforeDrvs)+len(afterDrvs))
	for k := range beforeDrvs {
		allNames[k] = true
	}
	for k := range afterDrvs {
		allNames[k] = true
	}

	for name := range allNames {
		b, inB := beforeDrvs[name]
		a, inA := afterDrvs[name]
		entry := DrvDiffEntry{
			Name:       name,
			BeforeKind: b.kind,
			AfterKind:  a.kind,
			BeforeMs:   round2(b.ms),
			AfterMs:    round2(a.ms),
			DeltaMs:    round2(a.ms - b.ms),
			DeltaPct:   round2(pctDelta(b.ms, a.ms)),
		}

		if inA && a.kind == "build" && (!inB || b.kind != "build") {
			diff.NewlyRebuilt = append(diff.NewlyRebuilt, entry)
		}
		if inB && b.kind == "build" && inA && a.kind != "build" {
			diff.NewlyCached = append(diff.NewlyCached, entry)
		}

		if entry.DeltaMs > 0 {
			diff.SlowestRegressions = append(diff.SlowestRegressions, entry)
		} else if entry.DeltaMs < 0 {
			diff.FastestImprovements = append(diff.FastestImprovements, entry)
		}
	}

	sort.Slice(diff.NewlyRebuilt, func(i, j int) bool {
		if diff.NewlyRebuilt[i].AfterMs != diff.NewlyRebuilt[j].AfterMs {
			return diff.NewlyRebuilt[i].AfterMs > diff.NewlyRebuilt[j].AfterMs
		}
		return diff.NewlyRebuilt[i].Name < diff.NewlyRebuilt[j].Name
	})
	sort.Slice(diff.NewlyCached, func(i, j int) bool {
		if diff.NewlyCached[i].BeforeMs != diff.NewlyCached[j].BeforeMs {
			return diff.NewlyCached[i].BeforeMs > diff.NewlyCached[j].BeforeMs
		}
		return diff.NewlyCached[i].Name < diff.NewlyCached[j].Name
	})
	sort.Slice(diff.SlowestRegressions, func(i, j int) bool {
		if diff.SlowestRegressions[i].DeltaMs != diff.SlowestRegressions[j].DeltaMs {
			return diff.SlowestRegressions[i].DeltaMs > diff.SlowestRegressions[j].DeltaMs
		}
		return diff.SlowestRegressions[i].Name < diff.SlowestRegressions[j].Name
	})
	sort.Slice(diff.FastestImprovements, func(i, j int) bool {
		if diff.FastestImprovements[i].DeltaMs != diff.FastestImprovements[j].DeltaMs {
			return diff.FastestImprovements[i].DeltaMs < diff.FastestImprovements[j].DeltaMs
		}
		return diff.FastestImprovements[i].Name < diff.FastestImprovements[j].Name
	})

	// Per-phase deltas.
	beforePhases := make(map[string]float64, len(before.PhaseBreakdown))
	afterPhases := make(map[string]float64, len(after.PhaseBreakdown))
	allPhases := make(map[string]bool)
	for _, ph := range before.PhaseBreakdown {
		beforePhases[ph.Phase] = ph.TotalMs
		allPhases[ph.Phase] = true
	}
	for _, ph := range after.PhaseBreakdown {
		afterPhases[ph.Phase] = ph.TotalMs
		allPhases[ph.Phase] = true
	}
	for ph := range allPhases {
		bMs := beforePhases[ph]
		aMs := afterPhases[ph]
		diff.PhaseDeltas = append(diff.PhaseDeltas, PhaseDelta{
			Phase:    ph,
			BeforeMs: round2(bMs),
			AfterMs:  round2(aMs),
			DeltaMs:  round2(aMs - bMs),
			DeltaPct: round2(pctDelta(bMs, aMs)),
		})
	}
	sort.Slice(diff.PhaseDeltas, func(i, j int) bool {
		ai, aj := math.Abs(diff.PhaseDeltas[i].DeltaMs), math.Abs(diff.PhaseDeltas[j].DeltaMs)
		if ai != aj {
			return ai > aj
		}
		return diff.PhaseDeltas[i].Phase < diff.PhaseDeltas[j].Phase
	})

	// Anomaly deltas.
	beforeAnom := make(map[string]BuildAnomaly, len(before.Anomalies))
	afterAnom := make(map[string]BuildAnomaly, len(after.Anomalies))
	for _, a := range before.Anomalies {
		beforeAnom[a.Code] = a
	}
	for _, a := range after.Anomalies {
		afterAnom[a.Code] = a
		if _, ok := beforeAnom[a.Code]; !ok {
			diff.NewAnomalies = append(diff.NewAnomalies, a)
		}
	}
	for _, a := range before.Anomalies {
		if _, ok := afterAnom[a.Code]; !ok {
			diff.ResolvedAnomalies = append(diff.ResolvedAnomalies, a)
		}
	}

	diff.Verdict = classifyBuildDiffVerdict(diff)
	return diff
}

func classifyBuildDiffVerdict(d *BuildDiff) string {
	wallImp := d.WallTimeDeltaPct <= -5.0 || d.WallTimeDeltaMs <= -100.0
	wallReg := d.WallTimeDeltaPct >= 5.0 || d.WallTimeDeltaMs >= 100.0
	critImp := d.CriticalPathDeltaPct <= -5.0 || d.CriticalPathDeltaMs <= -100.0
	critReg := d.CriticalPathDeltaPct >= 5.0 || d.CriticalPathDeltaMs >= 100.0

	switch {
	case (wallImp || critImp) && !(wallReg || critReg):
		return "improved"
	case (wallReg || critReg) && !(wallImp || critImp):
		return "regressed"
	case (wallImp || critImp) && (wallReg || critReg):
		return "mixed"
	default:
		return "unchanged"
	}
}

func pctDelta(before, after float64) float64 {
	if before == 0 {
		if after == 0 {
			return 0
		}
		return 100.0
	}
	return 100.0 * (after - before) / before
}

// FormatDiffLLM renders a crisp Markdown summary comparing two build profiles.
func FormatDiffLLM(d *BuildDiff) string {
	if d == nil {
		return "# Nix Build Comparison\n\nNo diff data available.\n"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Nix Build Comparison (%s)\n\n", strings.ToUpper(d.Verdict))
	if d.BeforeTarget != "" || d.AfterTarget != "" {
		fmt.Fprintf(&b, "- **Before:** `%s`\n- **After:** `%s`\n\n", d.BeforeTarget, d.AfterTarget)
	}

	b.WriteString("## Headline Deltas\n\n")
	b.WriteString("| Metric | Before | After | Delta |\n|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| Wall Time | %s | %s | %s (%+.1f%%) |\n",
		formatDurationMs(d.BeforeWallTimeMs), formatDurationMs(d.AfterWallTimeMs),
		formatSignedDurationMs(d.WallTimeDeltaMs), d.WallTimeDeltaPct)
	fmt.Fprintf(&b, "| Critical Path | %s | %s | %s (%+.1f%%) |\n",
		formatDurationMs(d.BeforeCriticalPathMs), formatDurationMs(d.AfterCriticalPathMs),
		formatSignedDurationMs(d.CriticalPathDeltaMs), d.CriticalPathDeltaPct)
	fmt.Fprintf(&b, "| Eval Time | %s | %s | %s (%+.1f%%) |\n",
		formatDurationMs(d.BeforeEvalTimeMs), formatDurationMs(d.AfterEvalTimeMs),
		formatSignedDurationMs(d.EvalTimeDeltaMs), d.EvalTimeDeltaPct)
	fmt.Fprintf(&b, "| Cache Hit Rate | %.1f%% | %.1f%% | %+.1f pp |\n",
		d.BeforeCacheHitRatePct, d.AfterCacheHitRatePct, d.CacheHitRateDeltaPctPts)
	fmt.Fprintf(&b, "| Local Builds / Cache Hits | - | - | %+d local / %+d cached |\n",
		d.LocalBuildCountDelta, d.CacheHitCountDelta)
	fmt.Fprintf(&b, "| Avg Parallelism Delta | - | - | %+.2fx |\n", d.AvgParallelismDelta)

	if len(d.NewlyRebuilt) > 0 {
		b.WriteString("\n## Newly Rebuilt Derivations (Cache Misses)\n\n")
		b.WriteString("| Derivation | Before | After | Delta |\n|---|---:|---:|---:|\n")
		for i, e := range d.NewlyRebuilt {
			if i >= 15 {
				break
			}
			fmt.Fprintf(&b, "| `%s` | %s (%s) | %s (%s) | %s |\n",
				e.Name, formatDurationMs(e.BeforeMs), nonEmpty(e.BeforeKind, "none"),
				formatDurationMs(e.AfterMs), e.AfterKind, formatSignedDurationMs(e.DeltaMs))
		}
	}

	if len(d.SlowestRegressions) > 0 {
		b.WriteString("\n## Slowest Regressions\n\n")
		b.WriteString("| Derivation | Before | After | Delta |\n|---|---:|---:|---:|\n")
		for i, e := range d.SlowestRegressions {
			if i >= 10 {
				break
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s (%+.1f%%) |\n",
				e.Name, formatDurationMs(e.BeforeMs), formatDurationMs(e.AfterMs),
				formatSignedDurationMs(e.DeltaMs), e.DeltaPct)
		}
	}

	if len(d.FastestImprovements) > 0 {
		b.WriteString("\n## Fastest Improvements\n\n")
		b.WriteString("| Derivation | Before | After | Delta |\n|---|---:|---:|---:|\n")
		for i, e := range d.FastestImprovements {
			if i >= 10 {
				break
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s (%+.1f%%) |\n",
				e.Name, formatDurationMs(e.BeforeMs), formatDurationMs(e.AfterMs),
				formatSignedDurationMs(e.DeltaMs), e.DeltaPct)
		}
	}

	if len(d.PhaseDeltas) > 0 {
		b.WriteString("\n## stdenv Phase Deltas\n\n")
		b.WriteString("| Phase | Before | After | Delta |\n|---|---:|---:|---:|\n")
		for _, ph := range d.PhaseDeltas {
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s (%+.1f%%) |\n",
				ph.Phase, formatDurationMs(ph.BeforeMs), formatDurationMs(ph.AfterMs),
				formatSignedDurationMs(ph.DeltaMs), ph.DeltaPct)
		}
	}

	if len(d.NewAnomalies) > 0 {
		b.WriteString("\n## New Anomalies\n\n")
		for _, a := range d.NewAnomalies {
			fmt.Fprintf(&b, "- **[%s] %s**: %s\n", a.Code, a.Title, a.Evidence)
		}
	}
	if len(d.ResolvedAnomalies) > 0 {
		b.WriteString("\n## Resolved Anomalies\n\n")
		for _, a := range d.ResolvedAnomalies {
			fmt.Fprintf(&b, "- ~~[%s] %s~~\n", a.Code, a.Title)
		}
	}

	return b.String()
}

// FormatDiffJSON marshals a BuildDiff as indented JSON via internal/report.MarshalJSON.
func FormatDiffJSON(d *BuildDiff) (string, error) {
	return report.MarshalJSON(d)
}

func formatSignedDurationMs(ms float64) string {
	if ms > 0 {
		return "+" + formatDurationMs(ms)
	}
	return formatDurationMs(ms)
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
