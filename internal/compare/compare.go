package compare

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/profile"
)

// MetricDelta captures before/after values and percentage change for one metric.
type MetricDelta struct {
	Name      string  `json:"name"`
	Unit      string  `json:"unit"`
	Before    float64 `json:"before"`
	After     float64 `json:"after"`
	Delta     float64 `json:"delta"`
	DeltaPct  float64 `json:"delta_pct"`
	LowerGood bool    `json:"lower_good"`
}

// HotspotDelta captures how a frame's sample share changed between baseline and candidate.
type HotspotDelta struct {
	Display     string  `json:"display"`
	BeforePct   float64 `json:"before_pct"`
	AfterPct    float64 `json:"after_pct"`
	DeltaPctPts float64 `json:"delta_pct_pts"`
}

// Thresholds defines optional CI regression gates. Zero or negative disables that gate.
type Thresholds struct {
	MaxTimeRegressionPct  float64
	MaxRSSRegressionPct   float64
	MaxAllocRegressionPct float64
}

// Result holds the complete comparison between two profiles.
type Result struct {
	Verdict           string         `json:"verdict"` // "IMPROVED", "REGRESSED", "NEUTRAL"
	GateFailed        bool           `json:"gate_failed"`
	GateFailures      []string       `json:"gate_failures,omitempty"`
	Metrics           []MetricDelta  `json:"metrics"`
	HotspotChanges    []HotspotDelta `json:"hotspot_changes,omitempty"`
	ResolvedAnomalies []string       `json:"resolved_anomalies,omitempty"`
	NewAnomalies      []string       `json:"new_anomalies,omitempty"`
}

// Compare diffs candidate against baseline.
func Compare(base, cand *profile.ProfileResult, th Thresholds) *Result {
	res := &Result{}

	addMetric := func(name, unit string, before, after float64) MetricDelta {
		delta := after - before
		pct := 0.0
		if before != 0 {
			pct = (delta / before) * 100.0
		} else if after != 0 {
			pct = 100.0
		}
		m := MetricDelta{
			Name:      name,
			Unit:      unit,
			Before:    before,
			After:     after,
			Delta:     delta,
			DeltaPct:  pct,
			LowerGood: true,
		}
		res.Metrics = append(res.Metrics, m)
		return m
	}

	wallM := addMetric("Wall Time", "ms", base.WallMs, cand.WallMs)
	cpuM := addMetric("Eval CPU Time", "ms", base.Derived.EvalCPUMs, cand.Derived.EvalCPUMs)
	addMetric("GC Time", "ms", base.Derived.GCTimeMs, cand.Derived.GCTimeMs)
	rssM := addMetric("Peak RSS", "MiB", float64(base.Process.PeakRSSBytes)/(1024*1024), float64(cand.Process.PeakRSSBytes)/(1024*1024))
	allocM := addMetric("GC Total Allocated", "MiB", float64(base.Derived.GCTotalBytes)/(1024*1024), float64(cand.Derived.GCTotalBytes)/(1024*1024))

	if base.NixStats != nil && cand.NixStats != nil {
		addMetric("Thunks Created", "count", float64(base.NixStats.NrThunks), float64(cand.NixStats.NrThunks))
		addMetric("Function Calls", "count", float64(base.NixStats.NrFunctionCalls), float64(cand.NixStats.NrFunctionCalls))
		addMetric("PrimOp Calls", "count", float64(base.NixStats.NrPrimOpCalls), float64(cand.NixStats.NrPrimOpCalls))
		addMetric("AttrSet // Copies", "count", float64(base.NixStats.NrOpUpdateValuesCopied), float64(cand.NixStats.NrOpUpdateValuesCopied))
		addMetric("List ++ Concats", "count", float64(base.NixStats.List.Concats), float64(cand.NixStats.List.Concats))
	}

	// Regression gates
	if th.MaxTimeRegressionPct > 0 && wallM.DeltaPct > th.MaxTimeRegressionPct {
		res.GateFailed = true
		res.GateFailures = append(res.GateFailures,
			fmt.Sprintf("Wall time regressed by +%.1f%% (limit +%.1f%%)", wallM.DeltaPct, th.MaxTimeRegressionPct))
	}
	if th.MaxRSSRegressionPct > 0 && rssM.DeltaPct > th.MaxRSSRegressionPct {
		res.GateFailed = true
		res.GateFailures = append(res.GateFailures,
			fmt.Sprintf("Peak RSS regressed by +%.1f%% (limit +%.1f%%)", rssM.DeltaPct, th.MaxRSSRegressionPct))
	}
	if th.MaxAllocRegressionPct > 0 && allocM.DeltaPct > th.MaxAllocRegressionPct {
		res.GateFailed = true
		res.GateFailures = append(res.GateFailures,
			fmt.Sprintf("GC total allocated regressed by +%.1f%% (limit +%.1f%%)", allocM.DeltaPct, th.MaxAllocRegressionPct))
	}

	// Overall verdict
	improvedScore := 0
	regressedScore := 0
	for _, m := range []MetricDelta{wallM, cpuM, rssM, allocM} {
		if m.DeltaPct <= -5.0 {
			improvedScore++
		} else if m.DeltaPct >= 5.0 {
			regressedScore++
		}
	}
	switch {
	case res.GateFailed || (regressedScore > improvedScore && regressedScore > 0):
		res.Verdict = "REGRESSED"
	case improvedScore > regressedScore && improvedScore > 0:
		res.Verdict = "IMPROVED"
	default:
		res.Verdict = "NEUTRAL"
	}

	// Compare anomalies
	baseAnom := make(map[string]string)
	for _, a := range base.Anomalies {
		baseAnom[a.Code+": "+a.Title] = a.Evidence
	}
	candAnom := make(map[string]string)
	for _, a := range cand.Anomalies {
		candAnom[a.Code+": "+a.Title] = a.Evidence
	}
	for k := range baseAnom {
		if _, ok := candAnom[k]; !ok {
			res.ResolvedAnomalies = append(res.ResolvedAnomalies, k)
		}
	}
	for k := range candAnom {
		if _, ok := baseAnom[k]; !ok {
			res.NewAnomalies = append(res.NewAnomalies, k)
		}
	}
	sort.Strings(res.ResolvedAnomalies)
	sort.Strings(res.NewAnomalies)

	// Compare flamegraph hotspots (inclusive %)
	if base.Flamegraph != nil && cand.Flamegraph != nil {
		bMap := make(map[string]float64)
		cMap := make(map[string]float64)
		for _, h := range base.Flamegraph.TopInclusive {
			bMap[h.Display] = h.InclPct
		}
		for _, h := range cand.Flamegraph.TopInclusive {
			cMap[h.Display] = h.InclPct
		}
		seen := make(map[string]bool)
		var changes []HotspotDelta
		for k, bv := range bMap {
			seen[k] = true
			cv := cMap[k]
			if math.Abs(cv-bv) >= 2.0 {
				changes = append(changes, HotspotDelta{Display: k, BeforePct: bv, AfterPct: cv, DeltaPctPts: cv - bv})
			}
		}
		for k, cv := range cMap {
			if seen[k] {
				continue
			}
			if cv >= 2.0 {
				changes = append(changes, HotspotDelta{Display: k, BeforePct: 0, AfterPct: cv, DeltaPctPts: cv})
			}
		}
		sort.Slice(changes, func(i, j int) bool {
			return math.Abs(changes[i].DeltaPctPts) > math.Abs(changes[j].DeltaPctPts)
		})
		if len(changes) > 10 {
			changes = changes[:10]
		}
		res.HotspotChanges = changes
	}

	return res
}

// FormatLLM renders a compact Markdown comparison report.
func FormatLLM(res *Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Nix Evaluation Performance Comparison — **%s**\n\n", res.Verdict)

	if res.GateFailed {
		b.WriteString("## Regression Gate Failures\n\n")
		for _, f := range res.GateFailures {
			fmt.Fprintf(&b, "- **FAIL**: %s\n", f)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Metric Deltas\n\n")
	b.WriteString("| Metric | Baseline | Candidate | Delta | Change |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
	for _, m := range res.Metrics {
		fmtVal := func(v float64) string {
			if m.Unit == "count" {
				return fmt.Sprintf("%.0f", v)
			}
			return fmt.Sprintf("%.2f %s", v, m.Unit)
		}
		sign := ""
		if m.Delta > 0 {
			sign = "+"
		}
		tag := ""
		if m.DeltaPct <= -5.0 {
			tag = " (better)"
		} else if m.DeltaPct >= 5.0 {
			tag = " (worse)"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s%s | %s%.1f%%%s |\n",
			m.Name, fmtVal(m.Before), fmtVal(m.After), sign, fmtVal(m.Delta), sign, m.DeltaPct, tag)
	}
	b.WriteString("\n")

	if len(res.ResolvedAnomalies) > 0 || len(res.NewAnomalies) > 0 {
		b.WriteString("## Anomaly Changes\n\n")
		for _, a := range res.ResolvedAnomalies {
			fmt.Fprintf(&b, "- **Resolved**: %s\n", a)
		}
		for _, a := range res.NewAnomalies {
			fmt.Fprintf(&b, "- **New**: %s\n", a)
		}
		b.WriteString("\n")
	}

	if len(res.HotspotChanges) > 0 {
		b.WriteString("## Hotspot Shifts (Inclusive Sample Share)\n\n")
		b.WriteString("| Function | Before | After | Shift |\n")
		b.WriteString("| --- | ---: | ---: | ---: |\n")
		for _, h := range res.HotspotChanges {
			fmt.Fprintf(&b, "| `%s` | %.1f%% | %.1f%% | %+.1f pp |\n",
				h.Display, h.BeforePct, h.AfterPct, h.DeltaPctPts)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// FormatJSON formats Result as pretty JSON.
func FormatJSON(res *Result) (string, error) {
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
