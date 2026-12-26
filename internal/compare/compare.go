package compare

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/report"
	"github.com/ryantm/nixperf/internal/stats"
)

var (
	reVirtualFlakePrefix       = regexp.MustCompile(`^«(?:github|gitlab|git\+[^»]*|path|flake|tarball|mercurial|sourcehut):[^»]+»/`)
	reNixStorePrefix           = regexp.MustCompile(`^/nix/store/[0-9a-z]{32}-[^/]+/`)
	reSourceTagPrefix          = regexp.MustCompile(`^<source>/`)
	reAnyStoreTagPrefix        = regexp.MustCompile(`^<([^>/]+)>/`)
	reDerivationInternalStrict = regexp.MustCompile(`^«derivation-internal»(?::\d+:\d+)?:(?:primop derivationStrict(?::.*)?|«derivationStrict»)$`)
	reFrameLocWithName         = regexp.MustCompile(`^(.+:\d+:\d+):(.+)$`)
)

// CanonicalizeFrame strips evaluator-specific flake/store path prefixes and normalizes
// internal derivation frames so cross-evaluator diffs match identical source locations.
func CanonicalizeFrame(display string, stripStoreTag bool) string {
	s := strings.TrimSpace(display)
	if s == "" {
		return s
	}
	s = reVirtualFlakePrefix.ReplaceAllString(s, "")
	s = reNixStorePrefix.ReplaceAllString(s, "")
	s = reSourceTagPrefix.ReplaceAllString(s, "")
	if stripStoreTag {
		if m := reAnyStoreTagPrefix.FindStringSubmatch(s); m != nil && m[1] != "expr" && m[1] != "root" {
			s = s[len(m[0]):]
		}
	}
	if strings.HasPrefix(s, "«nix-internal»/derivation-internal.nix") {
		s = "«derivation-internal»" + strings.TrimPrefix(s, "«nix-internal»/derivation-internal.nix")
	}
	if strings.HasSuffix(s, ":«derivationStrict»") {
		s = strings.TrimSuffix(s, ":«derivationStrict»") + ":primop derivationStrict"
	}
	if reDerivationInternalStrict.MatchString(s) {
		return "«derivation-internal»:primop derivationStrict"
	}
	if s == "«none»:0" || s == "«none»:0:0" || s == "«none»" {
		return "«none»"
	}
	return s
}

func isCrossEvaluator(base, cand *profile.ProfileResult) bool {
	evalOf := func(p *profile.ProfileResult) string {
		if p == nil {
			return "nix"
		}
		if p.Evaluator == "iets" || p.IetsStats != nil {
			return "iets"
		}
		if p.Evaluator != "" {
			return p.Evaluator
		}
		return "nix"
	}
	return evalOf(base) != evalOf(cand)
}

// hasPrimopStats reports whether a profile comes from an evaluator that emits C++ Nix's
// per-primop, lookup, attr-update copy, and SymbolTable counters.
func hasPrimopStats(p *profile.ProfileResult) bool {
	if p == nil {
		return false
	}
	if p.Evaluator == "iets" || p.IetsStats != nil {
		return p.NixStats != nil && len(p.NixStats.PrimOps) > 0
	}
	return true
}

var primopCounterAnomalyCodes = map[string]bool{
	"RT001": true, // NrOpUpdateValuesCopied
	"RT005": true, // PrimOps["import"] / TopFunctions
	"RT006": true, // PrimOps["readDir"/"readFile"/...]
	"RT008": true, // NrLookups / NrExprs
	"RT011": true, // PrimOps["match"/"split"/"replaceStrings"]
	"RT012": true, // PrimOps["tryEval"]
	"RT013": true, // PrimOps["deepSeq"]
	"RT014": true, // PrimOps["elem"/"listToAttrs"/"attrNames"]
	"RT015": true, // SymbolTable
	"RT016": true, // fnRatio depends on NrPrimOpCalls
	"RT018": true, // TopAttributes (nrLookups per site)
	"RT021": true, // PrimOps["derivationStrict"]
	"RT022": true, // PrimOps["sort"/"compareVersions"/"genericClosure"]
	"RT023": true, // PrimOps["toJSON"/"concatStringsSep"/"toString"]
	"RT024": true, // PrimOps["path"/"filterSource"/"hashFile"/"hashString"]
	"RT025": true, // PrimOps["scopedImport"/"getFlake"/"exec"]
	"RT026": true, // PrimOps["zipAttrsWith"/"addErrorContext"]
	"RT027": true, // PrimOps["elemAt"/"head"/"tail"/"length"]
	"RT028": true, // PrimOps["removeAttrs"/"functionArgs"/"intersectAttrs"]
}

func isPrimopCounterAnomaly(a profile.Anomaly) bool {
	if primopCounterAnomalyCodes[a.Code] {
		return true
	}
	if a.Code == "RT017" && strings.Contains(a.Evidence, "fetchPrimOps=") && !strings.Contains(a.Evidence, "fetchPrimOps=0") {
		return true
	}
	return false
}

// MetricDelta captures before/after values and percentage change for one metric.
type MetricDelta struct {
	Name          string          `json:"name"`
	Unit          string          `json:"unit"`
	Before        float64         `json:"before"`
	After         float64         `json:"after"`
	Delta         float64         `json:"delta"`
	DeltaPct      float64         `json:"delta_pct"`
	LowerGood     bool            `json:"lower_good"`
	Deterministic bool            `json:"deterministic"`
	Stats         *stats.StatDiff `json:"stats,omitempty"`
}

// HotspotDelta captures how a frame's sample share changed between baseline and candidate.
type HotspotDelta struct {
	Display     string  `json:"display"`
	BeforePct   float64 `json:"before_pct"`
	AfterPct    float64 `json:"after_pct"`
	DeltaPctPts float64 `json:"delta_pct_pts"`
}

// CountDelta captures exact deterministic call-count changes for a function or primop.
type CountDelta struct {
	Name     string  `json:"name"`
	Before   int64   `json:"before"`
	After    int64   `json:"after"`
	Delta    int64   `json:"delta"`
	DeltaPct float64 `json:"delta_pct"`
}

// Thresholds defines optional CI regression gates. Zero or negative disables that gate.
type Thresholds struct {
	MaxTimeRegressionPct  float64
	MaxRSSRegressionPct   float64
	MaxAllocRegressionPct float64
}

// Result holds the complete comparison between two profiles.
type Result struct {
	Verdict                      string         `json:"verdict"` // "IMPROVED", "REGRESSED", "NEUTRAL"
	HasMultiRunStats             bool           `json:"has_multi_run_stats,omitempty"`
	GateFailed                   bool           `json:"gate_failed"`
	GateFailures                 []string       `json:"gate_failures,omitempty"`
	Metrics                      []MetricDelta  `json:"metrics"`
	HotspotChanges               []HotspotDelta `json:"hotspot_changes,omitempty"`
	DominatorChanges             []HotspotDelta `json:"dominator_changes,omitempty"`
	FunctionDeltas               []CountDelta   `json:"function_deltas,omitempty"`
	PrimOpDeltas                 []CountDelta   `json:"primop_deltas,omitempty"`
	ResolvedAnomalies            []string       `json:"resolved_anomalies,omitempty"`
	NewAnomalies                 []string       `json:"new_anomalies,omitempty"`
	SkippedIncomparableAnomalies int            `json:"skipped_incomparable_anomalies,omitempty"`
}

// Compare diffs candidate against baseline.
func Compare(base, cand *profile.ProfileResult, th Thresholds) *Result {
	res := &Result{}

	hasMultiRun := base.MultiRun != nil && cand.MultiRun != nil &&
		len(base.MultiRun.IndividualRuns) >= 2 && len(cand.MultiRun.IndividualRuns) >= 2
	res.HasMultiRunStats = hasMultiRun

	var wallStats, cpuStats, rssStats, allocStats *stats.StatDiff
	if hasMultiRun {
		bRuns := base.MultiRun.IndividualRuns
		cRuns := cand.MultiRun.IndividualRuns

		extract := func(runs []profile.RunSummary, fn func(profile.RunSummary) float64) []float64 {
			out := make([]float64, len(runs))
			for i, r := range runs {
				out[i] = fn(r)
			}
			return out
		}
		maybeCompare := func(bv, cv []float64, topBefore, topAfter float64) *stats.StatDiff {
			nonZero := false
			for _, v := range bv {
				if v != 0 {
					nonZero = true
					break
				}
			}
			if !nonZero {
				for _, v := range cv {
					if v != 0 {
						nonZero = true
						break
					}
				}
			}
			if !nonZero && (topBefore != 0 || topAfter != 0) {
				return nil
			}
			sd := stats.CompareSamples(bv, cv)
			return &sd
		}

		wallStats = maybeCompare(
			extract(bRuns, func(r profile.RunSummary) float64 { return r.WallMs }),
			extract(cRuns, func(r profile.RunSummary) float64 { return r.WallMs }),
			base.WallMs, cand.WallMs,
		)
		cpuStats = maybeCompare(
			extract(bRuns, func(r profile.RunSummary) float64 { return r.EvalCPUMs }),
			extract(cRuns, func(r profile.RunSummary) float64 { return r.EvalCPUMs }),
			base.Derived.EvalCPUMs, cand.Derived.EvalCPUMs,
		)
		rssStats = maybeCompare(
			extract(bRuns, func(r profile.RunSummary) float64 { return float64(r.PeakRSSBytes) / (1024 * 1024) }),
			extract(cRuns, func(r profile.RunSummary) float64 { return float64(r.PeakRSSBytes) / (1024 * 1024) }),
			float64(base.Process.PeakRSSBytes)/(1024*1024), float64(cand.Process.PeakRSSBytes)/(1024*1024),
		)
		allocStats = maybeCompare(
			extract(bRuns, func(r profile.RunSummary) float64 { return float64(r.GCTotalBytes) / (1024 * 1024) }),
			extract(cRuns, func(r profile.RunSummary) float64 { return float64(r.GCTotalBytes) / (1024 * 1024) }),
			float64(base.Derived.GCTotalBytes)/(1024*1024), float64(cand.Derived.GCTotalBytes)/(1024*1024),
		)
	}

	addMetric := func(name, unit string, before, after float64, deterministic bool, st *stats.StatDiff) MetricDelta {
		delta := after - before
		m := MetricDelta{
			Name:          name,
			Unit:          unit,
			Before:        before,
			After:         after,
			Delta:         delta,
			DeltaPct:      report.PctDelta(before, after),
			LowerGood:     true,
			Deterministic: deterministic,
			Stats:         st,
		}
		res.Metrics = append(res.Metrics, m)
		return m
	}

	wallM := addMetric("Wall Time", "ms", base.WallMs, cand.WallMs, false, wallStats)
	cpuM := addMetric("Eval CPU Time", "ms", base.Derived.EvalCPUMs, cand.Derived.EvalCPUMs, false, cpuStats)
	addMetric("GC Time", "ms", base.Derived.GCTimeMs, cand.Derived.GCTimeMs, false, nil)
	rssM := addMetric("Peak RSS", "MiB", float64(base.Process.PeakRSSBytes)/(1024*1024), float64(cand.Process.PeakRSSBytes)/(1024*1024), false, rssStats)
	allocM := addMetric("GC Total Allocated", "MiB", float64(base.Derived.GCTotalBytes)/(1024*1024), float64(cand.Derived.GCTotalBytes)/(1024*1024), true, allocStats)

	if base.NixStats != nil && cand.NixStats != nil {
		addMetric("Thunks Created", "count", float64(base.NixStats.NrThunks), float64(cand.NixStats.NrThunks), true, nil)
		addMetric("Function Calls", "count", float64(base.NixStats.NrFunctionCalls), float64(cand.NixStats.NrFunctionCalls), true, nil)
		addMetric("PrimOp Calls", "count", float64(base.NixStats.NrPrimOpCalls), float64(cand.NixStats.NrPrimOpCalls), true, nil)
		addMetric("AttrSet // Copies", "count", float64(base.NixStats.NrOpUpdateValuesCopied), float64(cand.NixStats.NrOpUpdateValuesCopied), true, nil)
		addMetric("List ++ Concats", "count", float64(base.NixStats.List.Concats), float64(cand.NixStats.List.Concats), true, nil)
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
	if hasMultiRun {
		// Require statistical significance (p < 0.05 & 95% CI excludes 0) on noisy metrics,
		// or any >= 5% change on deterministic 0%-noise counters.
		for _, m := range res.Metrics {
			if m.Deterministic {
				if m.DeltaPct <= -5.0 {
					improvedScore++
				} else if m.DeltaPct >= 5.0 {
					regressedScore++
				}
				continue
			}
			if m.Stats != nil && m.Stats.Significant && m.Stats.PValue < 0.05 {
				if m.DeltaPct <= -1.0 {
					improvedScore++
				} else if m.DeltaPct >= 1.0 {
					regressedScore++
				}
			}
		}
	} else {
		for _, m := range []MetricDelta{wallM, cpuM, rssM, allocM} {
			if m.DeltaPct <= -5.0 {
				improvedScore++
			} else if m.DeltaPct >= 5.0 {
				regressedScore++
			}
		}
		if improvedScore == 0 && regressedScore == 0 {
			for _, m := range res.Metrics {
				if !m.Deterministic {
					continue
				}
				if m.DeltaPct <= -5.0 {
					improvedScore++
				} else if m.DeltaPct >= 5.0 {
					regressedScore++
				}
			}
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

	// Compare anomalies (gate primop-counter anomalies when either evaluator lacks per-primop counters, e.g. iets).
	crossEval := isCrossEvaluator(base, cand)
	bothPrimopStats := hasPrimopStats(base) && hasPrimopStats(cand)
	baseAnom := make(map[string]string)
	for _, a := range base.Anomalies {
		if !bothPrimopStats && isPrimopCounterAnomaly(a) {
			res.SkippedIncomparableAnomalies++
			continue
		}
		baseAnom[a.Code+": "+a.Title] = a.Evidence
	}
	candAnom := make(map[string]string)
	for _, a := range cand.Anomalies {
		if !bothPrimopStats && isPrimopCounterAnomaly(a) {
			res.SkippedIncomparableAnomalies++
			continue
		}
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

	// Compare flamegraph hotspots (inclusive %) with canonicalized flake/store prefixes.
	if base.Flamegraph != nil && cand.Flamegraph != nil {
		bMap := make(map[string]float64)
		cMap := make(map[string]float64)
		for _, h := range base.Flamegraph.TopInclusive {
			k := CanonicalizeFrame(h.Display, crossEval)
			if h.InclPct > bMap[k] {
				bMap[k] = h.InclPct
			}
		}
		for _, h := range cand.Flamegraph.TopInclusive {
			k := CanonicalizeFrame(h.Display, crossEval)
			if h.InclPct > cMap[k] {
				cMap[k] = h.InclPct
			}
		}
		res.HotspotChanges = diffFramePctMaps(bMap, cMap, crossEval, 10)

		// Compare call-graph dominator choke-points (Retained %)
		bdMap := make(map[string]float64)
		cdMap := make(map[string]float64)
		for _, d := range base.Flamegraph.Dominators {
			k := CanonicalizeFrame(d.Display, crossEval)
			if d.RetainedPct > bdMap[k] {
				bdMap[k] = d.RetainedPct
			}
		}
		for _, d := range cand.Flamegraph.Dominators {
			k := CanonicalizeFrame(d.Display, crossEval)
			if d.RetainedPct > cdMap[k] {
				cdMap[k] = d.RetainedPct
			}
		}
		res.DominatorChanges = diffFramePctMaps(bdMap, cdMap, crossEval, 8)
	}

	// Exact deterministic per-function & per-primop call-count deltas (only when both profiles report them,
	// avoiding misleading -100% diffs when comparing Nix against evaluators like iets that omit per-primop maps).
	if base.NixStats != nil && cand.NixStats != nil {
		if len(base.NixStats.PrimOps) > 0 && len(cand.NixStats.PrimOps) > 0 {
			res.PrimOpDeltas = diffCounts(base.NixStats.PrimOps, cand.NixStats.PrimOps, 10)
		}
		if len(base.Derived.TopFunctions) > 0 && len(cand.Derived.TopFunctions) > 0 {
			bFn := make(map[string]int64, len(base.Derived.TopFunctions))
			for _, fn := range base.Derived.TopFunctions {
				bFn[fn.Display] = fn.Count
			}
			cFn := make(map[string]int64, len(cand.Derived.TopFunctions))
			for _, fn := range cand.Derived.TopFunctions {
				cFn[fn.Display] = fn.Count
			}
			res.FunctionDeltas = diffCounts(bFn, cFn, 10)
		}
	}

	return res
}

func diffFramePctMaps(bMap, cMap map[string]float64, crossEval bool, limit int) []HotspotDelta {
	// For cross-evaluator comparisons, match a named frame (`file:line:col:name`) with an unnamed
	// frame at the exact same location (`file:line:col`) when one evaluator omits the symbol name.
	cMatched := make(map[string]bool)
	seenB := make(map[string]bool)

	cByLoc := make(map[string]string)
	if crossEval {
		for ck := range cMap {
			if m := reFrameLocWithName.FindStringSubmatch(ck); m != nil {
				loc := m[1]
				if _, exists := cByLoc[loc]; !exists {
					cByLoc[loc] = ck
				}
			}
		}
	}

	var changes []HotspotDelta
	bKeys := make([]string, 0, len(bMap))
	for k := range bMap {
		bKeys = append(bKeys, k)
	}
	sort.Strings(bKeys)

	for _, bk := range bKeys {
		bv := bMap[bk]
		seenB[bk] = true
		disp := bk
		var cv float64
		if val, ok := cMap[bk]; ok {
			cv = val
			cMatched[bk] = true
		} else if crossEval {
			if m := reFrameLocWithName.FindStringSubmatch(bk); m != nil {
				loc := m[1]
				if val, ok := cMap[loc]; ok && !cMatched[loc] {
					cv = val
					cMatched[loc] = true
				}
			} else if ck, ok := cByLoc[bk]; ok && !cMatched[ck] {
				cv = cMap[ck]
				cMatched[ck] = true
				disp = ck
			}
		}
		if math.Abs(cv-bv) >= 2.0 {
			changes = append(changes, HotspotDelta{Display: disp, BeforePct: bv, AfterPct: cv, DeltaPctPts: cv - bv})
		}
	}
	cKeys := make([]string, 0, len(cMap))
	for k := range cMap {
		cKeys = append(cKeys, k)
	}
	sort.Strings(cKeys)
	for _, ck := range cKeys {
		if seenB[ck] || cMatched[ck] {
			continue
		}
		cv := cMap[ck]
		if cv >= 2.0 {
			changes = append(changes, HotspotDelta{Display: ck, BeforePct: 0, AfterPct: cv, DeltaPctPts: cv})
		}
	}
	sort.Slice(changes, func(i, j int) bool {
		di, dj := math.Abs(changes[i].DeltaPctPts), math.Abs(changes[j].DeltaPctPts)
		if di != dj {
			return di > dj
		}
		return changes[i].Display < changes[j].Display
	})
	if len(changes) > limit {
		changes = changes[:limit]
	}
	return changes
}

func diffCounts(beforeMap, afterMap map[string]int64, topN int) []CountDelta {
	seen := make(map[string]bool, len(beforeMap)+len(afterMap))
	var out []CountDelta
	emit := func(name string, bv, av int64) {
		delta := av - bv
		if delta == 0 {
			return
		}
		out = append(out, CountDelta{
			Name:     name,
			Before:   bv,
			After:    av,
			Delta:    delta,
			DeltaPct: report.PctDelta(float64(bv), float64(av)),
		})
	}
	for k, bv := range beforeMap {
		seen[k] = true
		emit(k, bv, afterMap[k])
	}
	for k, av := range afterMap {
		if !seen[k] {
			emit(k, 0, av)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ai, aj := out[i].Delta, out[j].Delta
		if ai < 0 {
			ai = -ai
		}
		if aj < 0 {
			aj = -aj
		}
		if ai != aj {
			return ai > aj
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > topN {
		out = out[:topN]
	}
	return out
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
	b.WriteString("| Metric | Kind | Baseline | Candidate | Delta | Change | Confidence |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: | ---: | --- |\n")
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
		kind := "noisy"
		if m.Deterministic {
			kind = "deterministic"
		}
		tag := ""
		if m.Stats != nil && !m.Deterministic {
			if m.Stats.Significant && m.DeltaPct <= -1.0 {
				tag = " (better)"
			} else if m.Stats.Significant && m.DeltaPct >= 1.0 {
				tag = " (worse)"
			} else if math.Abs(m.DeltaPct) >= 5.0 {
				tag = " (noise)"
			}
		} else {
			if m.DeltaPct <= -5.0 {
				tag = " (better)"
			} else if m.DeltaPct >= 5.0 {
				tag = " (worse)"
			}
		}
		conf := formatMetricConfidence(m)
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s%s | %s%.1f%%%s | %s |\n",
			m.Name, kind, fmtVal(m.Before), fmtVal(m.After), sign, fmtVal(m.Delta), sign, m.DeltaPct, tag, conf)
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

	if len(res.DominatorChanges) > 0 {
		b.WriteString("## Call-Graph Dominator Shifts (Retained Subtree Share)\n\n")
		b.WriteString("| Choke-Point Frame | Before | After | Shift |\n")
		b.WriteString("| --- | ---: | ---: | ---: |\n")
		for _, h := range res.DominatorChanges {
			fmt.Fprintf(&b, "| `%s` | %.1f%% | %.1f%% | %+.1f pp |\n",
				h.Display, h.BeforePct, h.AfterPct, h.DeltaPctPts)
		}
		b.WriteString("\n")
	}

	if len(res.FunctionDeltas) > 0 {
		b.WriteString("## Exact Function Call-Count Deltas\n\n")
		b.WriteString("| Function | Before | After | Delta | Change |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		for _, d := range res.FunctionDeltas {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %+d | %+.1f%% |\n",
				d.Name, d.Before, d.After, d.Delta, d.DeltaPct)
		}
		b.WriteString("\n")
	}

	if len(res.PrimOpDeltas) > 0 {
		b.WriteString("## Exact PrimOp Call-Count Deltas\n\n")
		b.WriteString("| PrimOp | Before | After | Delta | Change |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		for _, d := range res.PrimOpDeltas {
			fmt.Fprintf(&b, "| `builtins.%s` | %d | %d | %+d | %+.1f%% |\n",
				d.Name, d.Before, d.After, d.Delta, d.DeltaPct)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// FormatJSON formats Result as pretty JSON.
func FormatJSON(res *Result) (string, error) {
	return report.MarshalJSON(res)
}

func formatMetricConfidence(m MetricDelta) string {
	if m.Stats == nil {
		if m.Deterministic {
			return "0% noise"
		}
		return "single run"
	}
	s := m.Stats
	var pStr string
	if s.PValue < 0.001 {
		pStr = "p<0.001"
	} else {
		pStr = fmt.Sprintf("p=%.3f", s.PValue)
	}
	var nStr string
	if s.BaseN == s.CandN {
		nStr = fmt.Sprintf("n=%d", s.BaseN)
	} else {
		nStr = fmt.Sprintf("n=%d+%d", s.BaseN, s.CandN)
	}
	sigTag := "not sig"
	if s.Significant {
		sigTag = "sig"
	}
	prefix := ""
	if m.Deterministic {
		prefix = "0% noise · "
	}
	out := fmt.Sprintf("%s95%% CI [%+.1f%%, %+.1f%%], %s, %s (%s)",
		prefix, s.CILowPct, s.CIHighPct, pStr, nStr, sigTag)
	outliers := len(s.OutliersBase) + len(s.OutliersCand)
	if outliers > 0 {
		out += fmt.Sprintf(" · %d outlier(s)", outliers)
	}
	return out
}
