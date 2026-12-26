package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// DualFrameCorrelation joins a single evaluation frame across `iets` eval (time)
// and alloc (bump-arena bytes) profiles to reveal allocation vs CPU hotspots.
type DualFrameCorrelation struct {
	Display             string  `json:"display"`
	File                string  `json:"file,omitempty"`
	NormFile            string  `json:"norm_file,omitempty"`
	Line                int     `json:"line,omitempty"`
	Name                string  `json:"name,omitempty"`
	Scope               string  `json:"scope"`
	TimeSamples         int64   `json:"time_samples"`
	TimePct             float64 `json:"time_pct"`
	TimeSelfPct         float64 `json:"time_self_pct"`
	AllocSamples        int64   `json:"alloc_samples"`
	AllocPct            float64 `json:"alloc_pct"`
	AllocSelfPct        float64 `json:"alloc_self_pct"`
	AllocIntensityRatio float64 `json:"alloc_intensity_ratio"`
	Classification      string  `json:"classification"` // "alloc-heavy-bloat", "cpu-tight-loop", "delegated-cpu", "balanced-hot", "low-impact"
	Snippet             string  `json:"snippet,omitempty"`
}

// DualProfileResult holds the joined Time x Alloc correlation matrix produced by RunIetsDual.
type DualProfileResult struct {
	SchemaVersion     string                 `json:"schema_version"`
	Timestamp         string                 `json:"timestamp"`
	IetsVersion       string                 `json:"iets_version"`
	Target            string                 `json:"target,omitempty"`
	EvalProfile       *ProfileResult         `json:"eval_profile,omitempty"`
	AllocProfile      *ProfileResult         `json:"alloc_profile,omitempty"`
	NixOSModules      *NixOSModuleSummary    `json:"nixos_modules,omitempty"`
	TotalTimeSamples  int64                  `json:"total_time_samples"`
	TotalAllocSamples int64                  `json:"total_alloc_samples"`
	ArenaBytes        int64                  `json:"arena_bytes"`
	EvalWallMs        float64                `json:"eval_wall_ms"`
	AllocWallMs       float64                `json:"alloc_wall_ms"`
	Frames            []DualFrameCorrelation `json:"frames"`
	AllocHeavyBloat   []DualFrameCorrelation `json:"alloc_heavy_bloat,omitempty"`
	CPUTightLoops     []DualFrameCorrelation `json:"cpu_tight_loops,omitempty"`
	BalancedHot       []DualFrameCorrelation `json:"balanced_hot,omitempty"`
}

// RunIetsDual executes `iets` twice — once with ProfileMode="eval" (time) and once with
// ProfileMode="alloc" (arena bytes) — and joins every frame across both profiles into a
// Time x Alloc correlation matrix.
func RunIetsDual(ctx context.Context, opts Options) (*DualProfileResult, error) {
	if opts.TopN <= 0 {
		opts.TopN = 15
	}

	evalOpts := opts
	evalOpts.Evaluator = "iets"
	evalOpts.ProfileMode = "eval"
	evalRes, err := Run(ctx, evalOpts)
	if err != nil {
		return nil, fmt.Errorf("iets eval profile failed: %w", err)
	}

	allocOpts := opts
	allocOpts.Evaluator = "iets"
	allocOpts.ProfileMode = "alloc"
	allocRes, err := Run(ctx, allocOpts)
	if err != nil {
		return nil, fmt.Errorf("iets alloc profile failed: %w", err)
	}

	res := CorrelateIetsDual(evalRes, allocRes, opts.TopN)
	res.Target = describeDualTarget(opts)
	return res, nil
}

// CorrelateIetsDual builds a Time x Alloc correlation matrix from an eval ProfileResult
// and an alloc ProfileResult.
func CorrelateIetsDual(evalRes, allocRes *ProfileResult, topN int) *DualProfileResult {
	if topN <= 0 {
		topN = 15
	}

	res := &DualProfileResult{
		SchemaVersion: "1",
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		EvalProfile:   evalRes,
		AllocProfile:  allocRes,
	}

	if evalRes != nil {
		res.IetsVersion = evalRes.NixVersion
		res.EvalWallMs = evalRes.WallMs
		if evalRes.IetsStats != nil && evalRes.IetsStats.ArenaBytes > res.ArenaBytes {
			res.ArenaBytes = evalRes.IetsStats.ArenaBytes
		}
	}
	if allocRes != nil {
		if res.IetsVersion == "" {
			res.IetsVersion = allocRes.NixVersion
		}
		res.AllocWallMs = allocRes.WallMs
		if allocRes.IetsStats != nil && allocRes.IetsStats.ArenaBytes > res.ArenaBytes {
			res.ArenaBytes = allocRes.IetsStats.ArenaBytes
		}
	}

	type frameMetrics struct {
		display  string
		file     string
		normFile string
		line     int
		name     string
		scope    string
		snippet  string
		incl     int64
		self     int64
	}

	collectFrames := func(r *ProfileResult) (map[string]*frameMetrics, int64) {
		m := make(map[string]*frameMetrics)
		if r == nil || r.Flamegraph == nil {
			return m, 0
		}
		fg := r.Flamegraph
		metaByDisplay := make(map[string]HotspotEntry)
		for _, list := range [][]HotspotEntry{fg.TopInclusive, fg.TopSelf, fg.UserHotspots} {
			for _, h := range list {
				if _, ok := metaByDisplay[h.Display]; !ok {
					metaByDisplay[h.Display] = h
				}
			}
		}

		ensure := func(display string) *frameMetrics {
			if fm, ok := m[display]; ok {
				return fm
			}
			nf, ln, _, fnName := parseDisplayParts(display)
			sc := inferFrameScope(display)
			fm := &frameMetrics{
				display:  display,
				normFile: nf,
				line:     ln,
				name:     fnName,
				scope:    sc,
			}
			if h, ok := metaByDisplay[display]; ok {
				if h.File != "" {
					fm.file = h.File
				}
				if h.NormFile != "" {
					fm.normFile = h.NormFile
				}
				if h.Line > 0 {
					fm.line = h.Line
				}
				if h.Name != "" {
					fm.name = h.Name
				}
				if h.Scope != "" {
					fm.scope = h.Scope
				}
				if h.Snippet != "" {
					fm.snippet = h.Snippet
				}
			}
			m[display] = fm
			return fm
		}

		stacks := extractExportStacks(fg)
		if len(stacks) > 0 {
			var total int64
			for _, st := range stacks {
				if len(st.Frames) == 0 || st.Samples <= 0 {
					continue
				}
				total += st.Samples
				seen := make(map[string]bool, len(st.Frames))
				for _, fr := range st.Frames {
					if !seen[fr] {
						seen[fr] = true
						ensure(fr).incl += st.Samples
					}
				}
				leaf := st.Frames[len(st.Frames)-1]
				ensure(leaf).self += st.Samples
			}
			if fg.TotalSamples > total {
				total = fg.TotalSamples
			}
			return m, total
		}

		// Fallback if only TopInclusive/TopSelf exist.
		for _, h := range fg.TopInclusive {
			fm := ensure(h.Display)
			fm.incl = h.InclSamples
			fm.self = h.SelfSamples
		}
		for _, h := range fg.TopSelf {
			fm := ensure(h.Display)
			if h.InclSamples > fm.incl {
				fm.incl = h.InclSamples
			}
			if h.SelfSamples > fm.self {
				fm.self = h.SelfSamples
			}
		}
		return m, fg.TotalSamples
	}

	evalFrames, totalTime := collectFrames(evalRes)
	allocFrames, totalAlloc := collectFrames(allocRes)
	res.TotalTimeSamples = totalTime
	res.TotalAllocSamples = totalAlloc

	// Union all frame keys across both profiles.
	allKeys := make(map[string]struct{}, len(evalFrames)+len(allocFrames))
	for k := range evalFrames {
		allKeys[k] = struct{}{}
	}
	for k := range allocFrames {
		allKeys[k] = struct{}{}
	}

	fileCache := make(map[string][]string)
	frames := make([]DualFrameCorrelation, 0, len(allKeys))
	for key := range allKeys {
		ef := evalFrames[key]
		af := allocFrames[key]

		var meta *frameMetrics
		if ef != nil {
			meta = ef
		} else {
			meta = af
		}
		filePath := meta.file
		snippet := meta.snippet
		if filePath == "" && af != nil && af.file != "" {
			filePath = af.file
		}
		if snippet == "" && af != nil && af.snippet != "" {
			snippet = af.snippet
		}
		if snippet == "" && filePath != "" && meta.line > 0 {
			snippet = lookupLineSnippet(filePath, meta.line, fileCache)
		}

		var timeSamples, timeSelfSamples int64
		var allocSamples, allocSelfSamples int64
		if ef != nil {
			timeSamples = ef.incl
			timeSelfSamples = ef.self
		}
		if af != nil {
			allocSamples = af.incl
			allocSelfSamples = af.self
		}

		var timePct, timeSelfPct, allocPct, allocSelfPct float64
		if totalTime > 0 {
			timePct = 100.0 * float64(timeSamples) / float64(totalTime)
			timeSelfPct = 100.0 * float64(timeSelfSamples) / float64(totalTime)
		}
		if totalAlloc > 0 {
			allocPct = 100.0 * float64(allocSamples) / float64(totalAlloc)
			allocSelfPct = 100.0 * float64(allocSelfSamples) / float64(totalAlloc)
		}

		ratio := allocPct / math.Max(0.1, timePct)
		cls := classifyDualFrame(timePct, timeSelfPct, allocPct, allocSelfPct, ratio)

		frames = append(frames, DualFrameCorrelation{
			Display:             key,
			File:                filePath,
			NormFile:            meta.normFile,
			Line:                meta.line,
			Name:                meta.name,
			Scope:               meta.scope,
			TimeSamples:         timeSamples,
			TimePct:             timePct,
			TimeSelfPct:         timeSelfPct,
			AllocSamples:        allocSamples,
			AllocPct:            allocPct,
			AllocSelfPct:        allocSelfPct,
			AllocIntensityRatio: ratio,
			Classification:      cls,
			Snippet:             snippet,
		})
	}

	// Sort all frames by peak share max(TimePct, AllocPct) descending.
	sort.Slice(frames, func(i, j int) bool {
		pi := math.Max(frames[i].TimePct, frames[i].AllocPct)
		pj := math.Max(frames[j].TimePct, frames[j].AllocPct)
		if pi != pj {
			return pi > pj
		}
		si := frames[i].TimePct + frames[i].AllocPct
		sj := frames[j].TimePct + frames[j].AllocPct
		if si != sj {
			return si > sj
		}
		return frames[i].Display < frames[j].Display
	})

	var bloat, cpuLoops, balanced []DualFrameCorrelation
	for _, f := range frames {
		switch f.Classification {
		case "alloc-heavy-bloat":
			bloat = append(bloat, f)
		case "cpu-tight-loop":
			cpuLoops = append(cpuLoops, f)
		case "balanced-hot":
			balanced = append(balanced, f)
		}
	}

	sort.Slice(bloat, func(i, j int) bool {
		if bloat[i].AllocPct != bloat[j].AllocPct {
			return bloat[i].AllocPct > bloat[j].AllocPct
		}
		if bloat[i].AllocIntensityRatio != bloat[j].AllocIntensityRatio {
			return bloat[i].AllocIntensityRatio > bloat[j].AllocIntensityRatio
		}
		return bloat[i].Display < bloat[j].Display
	})
	sort.Slice(cpuLoops, func(i, j int) bool {
		if cpuLoops[i].TimeSelfPct != cpuLoops[j].TimeSelfPct {
			return cpuLoops[i].TimeSelfPct > cpuLoops[j].TimeSelfPct
		}
		if cpuLoops[i].TimePct != cpuLoops[j].TimePct {
			return cpuLoops[i].TimePct > cpuLoops[j].TimePct
		}
		return cpuLoops[i].Display < cpuLoops[j].Display
	})
	sort.Slice(balanced, func(i, j int) bool {
		si := balanced[i].TimePct + balanced[i].AllocPct
		sj := balanced[j].TimePct + balanced[j].AllocPct
		if si != sj {
			return si > sj
		}
		return balanced[i].Display < balanced[j].Display
	})

	maxAll := max(topN*2, 30)
	if len(frames) > maxAll {
		frames = frames[:maxAll]
	}
	if len(bloat) > topN {
		bloat = bloat[:topN]
	}
	if len(cpuLoops) > topN {
		cpuLoops = cpuLoops[:topN]
	}
	if len(balanced) > topN {
		balanced = balanced[:topN]
	}

	res.Frames = frames
	res.AllocHeavyBloat = bloat
	res.CPUTightLoops = cpuLoops
	res.BalancedHot = balanced
	if evalRes != nil {
		if evalRes.NixOSModules != nil && evalRes.NixOSModules.Detected {
			res.NixOSModules = evalRes.NixOSModules
		} else if nm := DetectNixOSModules(evalRes, topN); nm != nil && nm.Detected {
			res.NixOSModules = nm
		}
	}
	if res.NixOSModules == nil && allocRes != nil {
		if allocRes.NixOSModules != nil && allocRes.NixOSModules.Detected {
			res.NixOSModules = allocRes.NixOSModules
		} else if nm := DetectNixOSModules(allocRes, topN); nm != nil && nm.Detected {
			res.NixOSModules = nm
		}
	}
	return res
}

func classifyDualFrame(timePct, timeSelfPct, allocPct, allocSelfPct, ratio float64) string {
	_ = allocSelfPct
	if allocPct >= 1.0 && ratio >= 2.0 {
		return "alloc-heavy-bloat"
	}
	if timePct >= 1.0 && ratio <= 0.5 {
		// Distinguish genuine self-time CPU tight loops from entry-point wrappers
		// (e.g. a module line that merely forces `pkgs.openssh` with ~0% self time).
		if timeSelfPct >= 0.5 || (timeSelfPct > 0 && timeSelfPct/timePct >= 0.10) {
			return "cpu-tight-loop"
		}
		return "delegated-cpu"
	}
	if timePct >= 1.0 || allocPct >= 1.0 {
		return "balanced-hot"
	}
	return "low-impact"
}

func describeDualTarget(opts Options) string {
	if opts.Installable != "" {
		return opts.Installable
	}
	if opts.File != "" {
		return opts.File
	}
	if opts.Expr != "" {
		return truncatePreview(opts.Expr, 80)
	}
	return ""
}

// FormatDualJSON returns pretty-printed JSON for a DualProfileResult.
func FormatDualJSON(r *DualProfileResult) (string, error) {
	if r == nil {
		return "", fmt.Errorf("dual profile result is nil")
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// FormatDualLLM renders a structured Markdown Time x Alloc correlation report.
func FormatDualLLM(r *DualProfileResult) string {
	if r == nil {
		return "# `iets` Dual Time × Alloc Correlation Matrix\n\nNo data.\n"
	}
	var b strings.Builder
	b.WriteString("# `iets` Dual Time × Alloc Correlation Matrix\n\n")
	if r.IetsVersion != "" {
		fmt.Fprintf(&b, "- **Evaluator**: `%s`\n", r.IetsVersion)
	}
	if r.Target != "" {
		fmt.Fprintf(&b, "- **Target**: `%s`\n", r.Target)
	}
	fmt.Fprintf(&b, "- **Eval pass**: %.1f ms (%s time samples) | **Alloc pass**: %.1f ms (%s alloc samples, %.2f MiB arena)\n\n",
		r.EvalWallMs, fmtInt(r.TotalTimeSamples), r.AllocWallMs, fmtInt(r.TotalAllocSamples), bytesToMiB(r.ArenaBytes))

	if len(r.Frames) == 0 {
		b.WriteString("No correlated frames captured across eval and alloc runs.\n")
		return b.String()
	}

	b.WriteString("## 1. Unified Time × Alloc Matrix\n\n")
	b.WriteString("| Frame | Scope | Time % (Self %) | Alloc % (Self %) | Alloc/Time Ratio | Classification |\n")
	b.WriteString("| --- | --- | ---: | ---: | ---: | --- |\n")
	for _, f := range r.Frames[:min(20, len(r.Frames))] {
		fmt.Fprintf(&b, "| `%s` | %s | %.1f%% (%.1f%%) | %.1f%% (%.1f%%) | %.2fx | `%s` |\n",
			f.Display, f.Scope, f.TimePct, f.TimeSelfPct, f.AllocPct, f.AllocSelfPct, f.AllocIntensityRatio, f.Classification)
	}
	b.WriteString("\n")

	if len(r.AllocHeavyBloat) > 0 {
		b.WriteString("## 2. Allocation-Heavy Bloat (`alloc-heavy-bloat`)\n")
		b.WriteString("*High arena allocation share with relatively low CPU share — prime targets for reducing `//`/`++` copies, temporary attrsets, or un-hoisted thunks.*\n\n")
		for i, f := range r.AllocHeavyBloat[:min(10, len(r.AllocHeavyBloat))] {
			fmt.Fprintf(&b, "%d. **`%s`** — Alloc **%.1f%%** (self %.1f%%), Time %.1f%% (self %.1f%%, ratio **%.2fx**)\n",
				i+1, f.Display, f.AllocPct, f.AllocSelfPct, f.TimePct, f.TimeSelfPct, f.AllocIntensityRatio)
			if f.Snippet != "" {
				fmt.Fprintf(&b, "   - Code: `%s`\n", f.Snippet)
			}
		}
		b.WriteString("\n")
	}

	if len(r.CPUTightLoops) > 0 {
		b.WriteString("## 3. CPU-Tight Loops (`cpu-tight-loop`)\n")
		b.WriteString("*High self CPU time share with relatively low arena allocation — optimize algorithmic complexity, lookup hot loops, or regex/string scans.*\n\n")
		for i, f := range r.CPUTightLoops[:min(10, len(r.CPUTightLoops))] {
			fmt.Fprintf(&b, "%d. **`%s`** — Time **%.1f%%** (self **%.1f%%**), Alloc %.1f%% (self %.1f%%, ratio %.2fx)\n",
				i+1, f.Display, f.TimePct, f.TimeSelfPct, f.AllocPct, f.AllocSelfPct, f.AllocIntensityRatio)
			if f.Snippet != "" {
				fmt.Fprintf(&b, "   - Code: `%s`\n", f.Snippet)
			}
		}
		b.WriteString("\n")
	}

	if len(r.BalancedHot) > 0 {
		b.WriteString("## 4. Balanced Hotspots (`balanced-hot`)\n")
		b.WriteString("*Significant in both CPU time and bump-arena allocations.*\n\n")
		for i, f := range r.BalancedHot[:min(10, len(r.BalancedHot))] {
			fmt.Fprintf(&b, "%d. **`%s`** — Time **%.1f%%** (self %.1f%%), Alloc **%.1f%%** (self %.1f%%, ratio %.2fx)\n",
				i+1, f.Display, f.TimePct, f.TimeSelfPct, f.AllocPct, f.AllocSelfPct, f.AllocIntensityRatio)
			if f.Snippet != "" {
				fmt.Fprintf(&b, "   - Code: `%s`\n", f.Snippet)
			}
		}
		b.WriteString("\n")
	}

	nm := r.NixOSModules
	if nm == nil && r.EvalProfile != nil && r.EvalProfile.NixOSModules != nil && r.EvalProfile.NixOSModules.Detected {
		nm = r.EvalProfile.NixOSModules
	}
	if nm != nil && nm.Detected {
		writeNixOSModulesMarkdown(&b, "## 5. NixOS / `evalModules` Module & Phase Attribution", nm)
	}

	return b.String()
}
