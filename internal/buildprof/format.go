package buildprof

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// FormatLLM renders a crisp, LLM-digestible Markdown summary of a BuildProfile.
func FormatLLM(p *BuildProfile) string {
	if p == nil {
		return "# Nix Build Profile\n\nNo build profile data available.\n"
	}

	var b strings.Builder
	b.WriteString("# Nix Build Execution Profile\n\n")
	if p.Target != "" {
		fmt.Fprintf(&b, "- **Target:** `%s`\n", p.Target)
	}
	fmt.Fprintf(&b, "- **Source:** `%s` | **Exit Code:** `%d` | **DAG:** `%s`\n",
		p.Source, p.ExitCode, p.CriticalPathSource)
	if p.NixVersion != "" {
		fmt.Fprintf(&b, "- **Nix:** `%s`\n", p.NixVersion)
	}
	b.WriteString("\n## Key Performance Indicators\n\n")
	b.WriteString("| Metric | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Wall Time | %s |\n", formatDurationMs(p.WallTimeMs))
	fmt.Fprintf(&b, "| Evaluation Time | %s |\n", formatDurationMs(p.EvalTimeMs))
	fmt.Fprintf(&b, "| Build Phase Wall | %s |\n", formatDurationMs(p.BuildPhaseWallMs))
	fmt.Fprintf(&b, "| Critical Path (%s) | %s |\n", p.CriticalPathSource, formatDurationMs(p.CriticalPathMs))
	fmt.Fprintf(&b, "| Derivations | %d total (%d local builds, %d cache hits, %d failed) |\n",
		p.TotalDrvs, p.LocalBuildCount, p.CacheHitCount, p.FailedBuildCount)
	fmt.Fprintf(&b, "| Cache Hit Rate | %.1f%% |\n", p.CacheHitRatePct)
	fmt.Fprintf(&b, "| Parallelism | avg %.2f / peak %d (efficiency %.1f%%, idle %.0f%%) |\n",
		p.AvgParallelism, p.MaxParallelism, p.CoreEfficiencyPct, p.IdleSlotFraction*100)
	fmt.Fprintf(&b, "| Downloaded | %s (sub wall %s) |\n", formatBytes(p.DownloadBytes), formatDurationMs(p.SubstituteWallMs))
	if p.TotalWaitMs > 0 {
		fmt.Fprintf(&b, "| Slot Wait Time | %s |\n", formatDurationMs(p.TotalWaitMs))
	}

	if len(p.CriticalPath) > 0 {
		b.WriteString("\n## Weighted Critical Path\n\n")
		b.WriteString("| # | Derivation | Kind | Duration | Cumulative | % Crit | What-If -50% | What-If Cached | Dominant Phase |\n")
		b.WriteString("|---:|---|---|---:|---:|---:|---:|---:|---|\n")
		for i, cn := range p.CriticalPath {
			ph := cn.DominantPhase
			if ph == "" {
				ph = "-"
			}
			fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | %.1f%% | -%s | -%s | %s |\n",
				i+1, cn.Name, cn.Kind, formatDurationMs(cn.DurationMs), formatDurationMs(cn.CumulativeMs),
				cn.ShareOfCriticalPct, formatDurationMs(cn.WhatIfHalfSavedMs), formatDurationMs(cn.WhatIfCachedSavedMs), ph)
		}
	}

	if len(p.Derivations) > 0 {
		top := topSlowDerivations(p.Derivations, 15)
		b.WriteString("\n## Top Slowest Derivations\n\n")
		b.WriteString("| # | Derivation | Kind | Status | Duration | Wait | Download | Dominant Phase |\n")
		b.WriteString("|---:|---|---|---|---:|---:|---:|---|\n")
		for i, d := range top {
			dom := dominantPhaseName(d.Phases)
			if dom == "" {
				dom = "-"
			}
			dl := "-"
			if d.DownloadBytes > 0 {
				dl = formatBytes(d.DownloadBytes)
			}
			wait := "-"
			if d.WaitMs > 0 {
				wait = formatDurationMs(d.WaitMs)
			}
			fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s | %s | %s | %s |\n",
				i+1, d.Name, d.Kind, d.Status, formatDurationMs(d.DurationMs), wait, dl, dom)
		}
	}

	if len(p.PhaseBreakdown) > 0 {
		b.WriteString("\n## stdenv Phase Breakdown\n\n")
		b.WriteString("| Phase | Total Time | Share | Runs | Max | Slowest Derivation |\n")
		b.WriteString("|---|---:|---:|---:|---:|---|\n")
		for _, ph := range p.PhaseBreakdown {
			fmt.Fprintf(&b, "| `%s` | %s | %.1f%% | %d | %s | `%s` |\n",
				ph.Phase, formatDurationMs(ph.TotalMs), ph.SharePct, ph.Count, formatDurationMs(ph.MaxMs), ph.SlowestDrv)
		}
	}

	if len(p.Anomalies) > 0 {
		b.WriteString("\n## Build Runtime Anomalies\n\n")
		for _, a := range p.Anomalies {
			fmt.Fprintf(&b, "- **[%s] (%s) %s**\n", a.Code, strings.ToUpper(a.Severity), a.Title)
			fmt.Fprintf(&b, "  - **Evidence:** %s\n", a.Evidence)
			fmt.Fprintf(&b, "  - **Fix:** %s\n", a.Suggestion)
			if a.DocsURL != "" {
				fmt.Fprintf(&b, "  - **Docs:** %s\n", a.DocsURL)
			}
		}
	} else {
		b.WriteString("\n## Build Runtime Anomalies\n\nNo build runtime anomalies detected.\n")
	}

	if len(p.Errors) > 0 {
		b.WriteString("\n## Build Errors\n\n")
		for _, e := range p.Errors {
			if e.DrvName != "" {
				fmt.Fprintf(&b, "- `%s` (at %s): %s\n", e.DrvName, formatDurationMs(e.TimeMs), e.Message)
			} else {
				fmt.Fprintf(&b, "- (at %s): %s\n", formatDurationMs(e.TimeMs), e.Message)
			}
		}
	}

	return b.String()
}

// FormatJSON marshals a BuildProfile as indented JSON via internal/report.MarshalJSON.
func FormatJSON(p *BuildProfile) (string, error) {
	return report.MarshalJSON(p)
}

type chromeTraceDoc struct {
	TraceEvents     []chromeTraceEvent `json:"traceEvents"`
	DisplayTimeUnit string             `json:"displayTimeUnit"`
	Metadata        map[string]any     `json:"metadata,omitempty"`
}

type chromeTraceEvent struct {
	Name string         `json:"name"`
	Cat  string         `json:"cat,omitempty"`
	Ph   string         `json:"ph"`
	Ts   int64          `json:"ts"`
	Dur  int64          `json:"dur,omitempty"`
	Pid  int            `json:"pid"`
	Tid  int            `json:"tid"`
	Args map[string]any `json:"args,omitempty"`
}

// FormatChromeTrace exports a BuildProfile in Chrome Trace Event Format (`{"traceEvents":[...]}`)
// with parallel worker lanes, nested stdenv phase slices, and active concurrency counters,
// directly loadable by Perfetto (ui.perfetto.dev) and Speedscope.
func FormatChromeTrace(p *BuildProfile) (string, error) {
	if p == nil {
		doc := chromeTraceDoc{
			TraceEvents:     []chromeTraceEvent{},
			DisplayTimeUnit: "ms",
		}
		return report.MarshalJSON(doc)
	}

	const (
		pidBuild = 1
		pidSub   = 2
		pidMeta  = 3
	)

	events := []chromeTraceEvent{
		{Name: "process_name", Ph: "M", Pid: pidBuild, Tid: 0, Args: map[string]any{"name": "Nix Build Workers"}},
		{Name: "process_name", Ph: "M", Pid: pidSub, Tid: 0, Args: map[string]any{"name": "Nix Substituters"}},
		{Name: "process_name", Ph: "M", Pid: pidMeta, Tid: 0, Args: map[string]any{"name": "Nix Evaluation & Metrics"}},
		{Name: "thread_name", Ph: "M", Pid: pidMeta, Tid: 1, Args: map[string]any{"name": "Evaluation"}},
		{Name: "thread_name", Ph: "M", Pid: pidMeta, Tid: 2, Args: map[string]any{"name": "Concurrency"}},
	}

	critSet := make(map[string]bool, len(p.CriticalPath))
	for _, cn := range p.CriticalPath {
		if cn.DrvPath != "" {
			critSet[cn.DrvPath] = true
		}
		if cn.Name != "" {
			critSet["name:"+cn.Name] = true
		}
	}

	// Emit evaluation span when measured.
	if p.EvalTimeMs > 0 {
		events = append(events, chromeTraceEvent{
			Name: "nix-eval",
			Cat:  "eval",
			Ph:   "X",
			Ts:   0,
			Dur:  msToUs(p.EvalTimeMs),
			Pid:  pidMeta,
			Tid:  1,
			Args: map[string]any{
				"eval_time_ms": p.EvalTimeMs,
				"ifd_detected": p.IFDDetected,
			},
		})
	}

	declaredBuildLanes := make(map[int]bool)
	declaredSubLanes := make(map[int]bool)

	for _, d := range p.Derivations {
		pid := pidBuild
		tid := d.Lane + 1
		if d.Kind == "substitute" || d.Kind == "copy" {
			pid = pidSub
			if !declaredSubLanes[tid] {
				declaredSubLanes[tid] = true
				events = append(events, chromeTraceEvent{
					Name: "thread_name",
					Ph:   "M",
					Pid:  pidSub,
					Tid:  tid,
					Args: map[string]any{"name": fmt.Sprintf("Substituter Lane %d", d.Lane)},
				})
			}
		} else {
			if !declaredBuildLanes[tid] {
				declaredBuildLanes[tid] = true
				events = append(events, chromeTraceEvent{
					Name: "thread_name",
					Ph:   "M",
					Pid:  pidBuild,
					Tid:  tid,
					Args: map[string]any{"name": fmt.Sprintf("Build Worker %d", d.Lane)},
				})
			}
		}

		onCrit := critSet[d.DrvPath] || critSet["name:"+d.Name]
		cat := d.Kind
		if cat == "" {
			cat = "build"
		}
		if onCrit {
			cat += ",critical"
		}

		tsUs := msToUs(d.StartMs)
		durUs := msToUs(d.DurationMs)
		if durUs <= 0 {
			durUs = 1
		}

		events = append(events, chromeTraceEvent{
			Name: d.Name,
			Cat:  cat,
			Ph:   "X",
			Ts:   tsUs,
			Dur:  durUs,
			Pid:  pid,
			Tid:  tid,
			Args: map[string]any{
				"drv_path":         d.DrvPath,
				"store_path":       d.StorePath,
				"status":           d.Status,
				"duration_ms":      d.DurationMs,
				"wait_ms":          d.WaitMs,
				"download_bytes":   d.DownloadBytes,
				"on_critical_path": onCrit,
			},
		})

		// Nested stdenv phase slices on the exact same pid/tid so Perfetto & Speedscope stack them.
		for _, ph := range d.Phases {
			phTs := msToUs(ph.StartMs)
			if phTs < tsUs {
				phTs = tsUs
			}
			phDur := msToUs(ph.DurationMs)
			if phDur <= 0 {
				phDur = 1
			}
			if phTs+phDur > tsUs+durUs {
				phDur = max(int64(1), tsUs+durUs-phTs)
			}
			events = append(events, chromeTraceEvent{
				Name: ph.Name,
				Cat:  "stdenv.phase",
				Ph:   "X",
				Ts:   phTs,
				Dur:  phDur,
				Pid:  pid,
				Tid:  tid,
				Args: map[string]any{
					"drv_name":    d.Name,
					"phase":       ph.Name,
					"duration_ms": ph.DurationMs,
				},
			})
		}
	}

	// Counter events for concurrency timeline.
	for _, s := range p.ConcurrencyTimeline {
		events = append(events, chromeTraceEvent{
			Name: "Active Concurrency",
			Cat:  "counter",
			Ph:   "C",
			Ts:   msToUs(s.TimeMs),
			Pid:  pidMeta,
			Tid:  2,
			Args: map[string]any{
				"builds":      s.ActiveBuilds,
				"substitutes": s.ActiveSubstitutes,
				"waiting":     s.WaitingBuilds,
			},
		})
	}

	doc := chromeTraceDoc{
		TraceEvents:     events,
		DisplayTimeUnit: "ms",
		Metadata: map[string]any{
			"generator":        "nixperf-buildprof",
			"target":           p.Target,
			"wall_time_ms":     p.WallTimeMs,
			"critical_path_ms": p.CriticalPathMs,
			"avg_parallelism":  p.AvgParallelism,
		},
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// FormatHTML renders a standalone, zero-dependency, XSS-safe interactive HTML build report
// with an interactive Gantt timeline, weighted critical path, stdenv phase breakdown, and BRT* anomalies.
func FormatHTML(p *BuildProfile) string {
	if p == nil {
		return report.RenderPage(report.HTMLPage{
			Title:    "nixperf Build Profile",
			NoScript: true,
			Sections: []report.HTMLSection{
				{Title: "No build data", BodyHTML: "<p class=\"muted\">No build execution profile data was provided.</p>"},
			},
		})
	}

	badges := []report.HTMLBadge{
		{Text: p.Source, Tone: "accent"},
		{Text: "CP:" + p.CriticalPathSource, Tone: "info"},
	}
	if p.ExitCode != 0 {
		badges = append(badges, report.HTMLBadge{Text: fmt.Sprintf("Exit %d", p.ExitCode), Tone: "bad"})
	}
	if p.IFDDetected {
		badges = append(badges, report.HTMLBadge{Text: "IFD Detected", Tone: "warn"})
	}
	if len(p.Anomalies) > 0 {
		badges = append(badges, report.HTMLBadge{Text: fmt.Sprintf("%d Anomalies", len(p.Anomalies)), Tone: "warn"})
	}

	var meta strings.Builder
	meta.WriteString("<div class=\"meta\">")
	if p.NixVersion != "" {
		fmt.Fprintf(&meta, "<span><strong>Nix:</strong> <code>%s</code></span>", report.EscapeHTML(p.NixVersion))
	}
	if p.Timestamp != "" {
		fmt.Fprintf(&meta, "<span><strong>Timestamp:</strong> %s</span>", report.EscapeHTML(p.Timestamp))
	}
	if p.DAGLoaded {
		fmt.Fprintf(&meta, "<span><strong>DAG:</strong> %d nodes, %d edges</span>", p.DAGNodeCount, p.DAGEdgeCount)
	}
	meta.WriteString("</div>\n")
	if len(p.Command) > 0 {
		fmt.Fprintf(&meta, "<div class=\"cmd\"><code>%s</code></div>\n", report.EscapeHTML(strings.Join(p.Command, " ")))
	}

	// KPI strip
	cacheTone := "good"
	if p.CacheHitRatePct < 50 && p.TotalDrvs > 0 {
		cacheTone = "warn"
	}
	parTone := "good"
	if p.AvgParallelism < 1.5 && p.TotalDrvs >= 2 {
		parTone = "warn"
	}
	anomTone := "good"
	if len(p.Anomalies) > 0 {
		anomTone = "warn"
		for _, a := range p.Anomalies {
			if a.Severity == "high" {
				anomTone = "bad"
				break
			}
		}
	}

	kpis := []report.HTMLKPI{
		{
			Label: "Wall Time",
			Value: formatDurationMs(p.WallTimeMs),
			Sub:   fmt.Sprintf("Eval %s · Build %s", formatDurationMs(p.EvalTimeMs), formatDurationMs(p.BuildPhaseWallMs)),
		},
		{
			Label: "Critical Path",
			Value: formatDurationMs(p.CriticalPathMs),
			Sub:   fmt.Sprintf("%d node(s) (%s)", len(p.CriticalPath), p.CriticalPathSource),
			Tone:  "accent",
		},
		{
			Label: "Cache Hit Rate",
			Value: fmt.Sprintf("%.1f%%", p.CacheHitRatePct),
			Sub:   fmt.Sprintf("%d cached · %d local builds", p.CacheHitCount, p.LocalBuildCount),
			Tone:  cacheTone,
		},
		{
			Label: "Parallelism",
			Value: fmt.Sprintf("%.2fx", p.AvgParallelism),
			Sub:   fmt.Sprintf("Peak %d · %.0f%% efficiency", p.MaxParallelism, p.CoreEfficiencyPct),
			Tone:  parTone,
		},
		{
			Label: "Downloaded",
			Value: formatBytes(p.DownloadBytes),
			Sub:   fmt.Sprintf("Sub wall %s", formatDurationMs(p.SubstituteWallMs)),
		},
		{
			Label: "Anomalies",
			Value: fmt.Sprintf("%d", len(p.Anomalies)),
			Sub:   "BRT001–BRT008 checks",
			Tone:  anomTone,
		},
	}

	var sections []report.HTMLSection

	// 1. Interactive Gantt Timeline section
	ganttBody := buildGanttSectionHTML(p)
	sections = append(sections, report.HTMLSection{
		ID:       "gantt",
		Title:    "Build Execution Gantt Timeline",
		NavLabel: "Timeline",
		Subtitle: fmt.Sprintf("%d derivations · %s total wall", len(p.Derivations), formatDurationMs(p.WallTimeMs)),
		BodyHTML: ganttBody,
	})

	// 2. Weighted Critical Path section
	if len(p.CriticalPath) > 0 {
		headers := []string{"#", "Derivation", "Kind", "Duration", "Cumulative", "% Crit", "What-If -50%", "What-If Cached", "Dominant Phase"}
		rows := make([][]string, 0, len(p.CriticalPath))
		for i, cn := range p.CriticalPath {
			ph := cn.DominantPhase
			if ph == "" {
				ph = "-"
			}
			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				cn.Name,
				cn.Kind,
				formatDurationMs(cn.DurationMs),
				formatDurationMs(cn.CumulativeMs),
				fmt.Sprintf("%.1f%%", cn.ShareOfCriticalPct),
				"-" + formatDurationMs(cn.WhatIfHalfSavedMs),
				"-" + formatDurationMs(cn.WhatIfCachedSavedMs),
				ph,
			})
		}
		sections = append(sections, report.HTMLSection{
			ID:        "critical-path",
			Title:     "Weighted Critical Path",
			NavLabel:  "Critical Path",
			Badge:     formatDurationMs(p.CriticalPathMs),
			BadgeTone: "accent",
			BodyHTML:  report.RenderTable(headers, rows),
		})
	}

	// 3. stdenv Phase Breakdown section
	if len(p.PhaseBreakdown) > 0 {
		headers := []string{"Phase", "Total Time", "Share", "Runs", "Max", "Slowest Derivation"}
		rows := make([][]string, 0, len(p.PhaseBreakdown))
		for _, ph := range p.PhaseBreakdown {
			rows = append(rows, []string{
				ph.Phase,
				formatDurationMs(ph.TotalMs),
				fmt.Sprintf("%.1f%%", ph.SharePct),
				fmt.Sprintf("%d", ph.Count),
				formatDurationMs(ph.MaxMs),
				ph.SlowestDrv,
			})
		}
		sections = append(sections, report.HTMLSection{
			ID:       "phases",
			Title:    "stdenv Phase Breakdown",
			NavLabel: "Phases",
			BodyHTML: report.RenderTable(headers, rows),
		})
	}

	// 4. Top Slowest Derivations
	if len(p.Derivations) > 0 {
		top := topSlowDerivations(p.Derivations, 25)
		headers := []string{"#", "Derivation", "Kind", "Status", "Duration", "Wait", "Download", "Phases"}
		rows := make([][]string, 0, len(top))
		for i, d := range top {
			phText := "-"
			if len(d.Phases) > 0 {
				names := make([]string, 0, len(d.Phases))
				for _, ph := range d.Phases {
					names = append(names, fmt.Sprintf("%s (%s)", ph.Name, formatDurationMs(ph.DurationMs)))
				}
				phText = strings.Join(names, ", ")
			}
			rows = append(rows, []string{
				fmt.Sprintf("%d", i+1),
				d.Name,
				d.Kind,
				d.Status,
				formatDurationMs(d.DurationMs),
				formatDurationMs(d.WaitMs),
				formatBytes(d.DownloadBytes),
				phText,
			})
		}
		sections = append(sections, report.HTMLSection{
			ID:       "derivations",
			Title:    "Slowest Derivations",
			NavLabel: "Derivations",
			Subtitle: fmt.Sprintf("Top %d of %d", len(top), len(p.Derivations)),
			BodyHTML: report.RenderTable(headers, rows),
		})
	}

	// 5. Build Runtime Anomalies (BRT001–BRT008)
	var anomHTML strings.Builder
	if len(p.Anomalies) == 0 {
		anomHTML.WriteString("<p class=\"muted\">No build runtime anomalies detected.</p>\n")
	} else {
		anomHTML.WriteString("<div class=\"bp-anomalies\">\n")
		for _, a := range p.Anomalies {
			tone := "warn"
			if a.Severity == "high" {
				tone = "bad"
			} else if a.Severity == "low" {
				tone = "info"
			}
			fmt.Fprintf(&anomHTML, "<div class=\"bp-anom bp-anom-%s\">", tone)
			fmt.Fprintf(&anomHTML, "<div class=\"bp-anom-head\">%s <strong>%s</strong>",
				report.RenderBadge(report.HTMLBadge{Text: a.Code + " · " + strings.ToUpper(a.Severity), Tone: tone}),
				report.EscapeHTML(a.Title))
			if href := report.SafeHref(a.DocsURL); href != "" {
				fmt.Fprintf(&anomHTML, " <a class=\"bp-doc-link\" href=\"%s\" target=\"_blank\" rel=\"noopener noreferrer\">Docs</a>",
					report.EscapeHTML(href))
			}
			anomHTML.WriteString("</div>\n")
			fmt.Fprintf(&anomHTML, "<div class=\"bp-anom-ev\"><strong>Evidence:</strong> %s</div>\n", report.EscapeHTML(a.Evidence))
			fmt.Fprintf(&anomHTML, "<div class=\"bp-anom-fix\"><strong>Fix:</strong> %s</div>\n", report.EscapeHTML(a.Suggestion))
			anomHTML.WriteString("</div>\n")
		}
		anomHTML.WriteString("</div>\n")
	}
	sections = append(sections, report.HTMLSection{
		ID:        "anomalies",
		Title:     "Build Runtime Anomalies",
		NavLabel:  "Anomalies",
		Badge:     fmt.Sprintf("%d", len(p.Anomalies)),
		BadgeTone: anomTone,
		BodyHTML:  anomHTML.String(),
	})

	// 6. Errors (if any)
	if len(p.Errors) > 0 {
		headers := []string{"Time", "Derivation", "Error"}
		rows := make([][]string, 0, len(p.Errors))
		for _, e := range p.Errors {
			rows = append(rows, []string{formatDurationMs(e.TimeMs), e.DrvName, e.Message})
		}
		sections = append(sections, report.HTMLSection{
			ID:        "errors",
			Title:     "Build Errors",
			NavLabel:  "Errors",
			Badge:     fmt.Sprintf("%d", len(p.Errors)),
			BadgeTone: "bad",
			Tone:      "bad",
			BodyHTML:  report.RenderTable(headers, rows),
		})
	}

	// Embed structured Gantt JSON safely via report.SafeJSONForScript.
	ganttPayload := buildHTMLGanttPayload(p)
	safeJSON, err := report.SafeJSONForScript(ganttPayload)
	if err != nil {
		safeJSON = "{}"
	}

	extraJS := fmt.Sprintf("const BUILDPROF_DATA = %s;\n%s", safeJSON, ganttInteractiveJS)

	subtitle := p.Target
	if subtitle == "" {
		subtitle = "Nix Build Execution Profile"
	}

	return report.RenderPage(report.HTMLPage{
		Title:    "nixperf Build Profile",
		Subtitle: subtitle,
		MetaHTML: meta.String(),
		Badges:   badges,
		KPIs:     kpis,
		Sections: sections,
		ShowNav:  true,
		ExtraCSS: buildProfExtraCSS,
		ExtraJS:  extraJS,
		Footer:   "Generated by nixperf build profiler (BRT001–BRT008)",
	})
}

type htmlGanttItem struct {
	Name       string      `json:"name"`
	DrvPath    string      `json:"drv_path"`
	Kind       string      `json:"kind"`
	Status     string      `json:"status"`
	StartMs    float64     `json:"start_ms"`
	EndMs      float64     `json:"end_ms"`
	DurationMs float64     `json:"duration_ms"`
	Lane       int         `json:"lane"`
	Critical   bool        `json:"critical"`
	Phases     []PhaseSpan `json:"phases,omitempty"`
}

type htmlGanttPayload struct {
	WallTimeMs float64         `json:"wall_time_ms"`
	EvalTimeMs float64         `json:"eval_time_ms"`
	Items      []htmlGanttItem `json:"items"`
}

func buildHTMLGanttPayload(p *BuildProfile) htmlGanttPayload {
	critSet := make(map[string]bool, len(p.CriticalPath))
	for _, cn := range p.CriticalPath {
		if cn.DrvPath != "" {
			critSet[cn.DrvPath] = true
		}
		if cn.Name != "" {
			critSet["name:"+cn.Name] = true
		}
	}
	items := make([]htmlGanttItem, 0, len(p.Derivations))
	for _, d := range p.Derivations {
		items = append(items, htmlGanttItem{
			Name:       d.Name,
			DrvPath:    d.DrvPath,
			Kind:       d.Kind,
			Status:     d.Status,
			StartMs:    d.StartMs,
			EndMs:      d.EndMs,
			DurationMs: d.DurationMs,
			Lane:       d.Lane,
			Critical:   critSet[d.DrvPath] || critSet["name:"+d.Name],
			Phases:     d.Phases,
		})
	}
	return htmlGanttPayload{
		WallTimeMs: p.WallTimeMs,
		EvalTimeMs: p.EvalTimeMs,
		Items:      items,
	}
}

func buildGanttSectionHTML(p *BuildProfile) string {
	if len(p.Derivations) == 0 {
		return "<p class=\"muted\">No derivation execution spans recorded.</p>\n"
	}
	return `<div class="bp-controls">
  <input id="bpFilter" class="bp-input" type="search" placeholder="Filter derivations by name...">
  <select id="bpKind" class="bp-select">
    <option value="all">All activities</option>
    <option value="build">Local builds only</option>
    <option value="substitute">Substitutes only</option>
    <option value="critical">Critical path only</option>
  </select>
  <span class="bp-legend">
    <span class="bp-swatch bp-sw-build"></span>Build
    <span class="bp-swatch bp-sw-sub"></span>Substitute
    <span class="bp-swatch bp-sw-crit"></span>Critical Path
  </span>
</div>
<div id="bpGanttWrap" class="bp-gantt-wrap"></div>
<div id="bpTooltip" class="bp-tooltip" hidden></div>
`
}

const buildProfExtraCSS = `
.bp-controls { display:flex; flex-wrap:wrap; gap:10px; align-items:center; margin-bottom:12px; }
.bp-input, .bp-select { padding:6px 10px; border-radius:6px; border:1px solid var(--border); background:var(--bg); color:var(--fg); font-size:13px; }
.bp-input { min-width:220px; }
.bp-legend { display:inline-flex; gap:10px; align-items:center; font-size:12px; color:var(--muted); margin-left:auto; }
.bp-swatch { display:inline-block; width:12px; height:12px; border-radius:3px; margin-right:4px; vertical-align:middle; }
.bp-sw-build { background:#3b82f6; }
.bp-sw-sub { background:#10b981; }
.bp-sw-crit { background:#f59e0b; border:2px solid #ef4444; }
.bp-gantt-wrap { position:relative; border:1px solid var(--border); border-radius:8px; padding:10px; overflow-x:auto; background:var(--bg); }
.bp-lane { display:flex; align-items:center; margin-bottom:6px; min-height:26px; }
.bp-lane-label { width:100px; flex:0 0 100px; font-size:11px; color:var(--muted); font-family:monospace; }
.bp-lane-track { position:relative; flex:1; height:24px; background:rgba(127,127,127,0.08); border-radius:4px; overflow:hidden; }
.bp-bar { position:absolute; top:2px; height:20px; border-radius:4px; font-size:11px; color:#fff; padding:0 5px; line-height:20px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; cursor:pointer; box-sizing:border-box; }
.bp-bar-build { background:#3b82f6; }
.bp-bar-sub { background:#10b981; }
.bp-bar-failed { background:#ef4444; }
.bp-bar-crit { box-shadow:0 0 0 2px #f59e0b inset; font-weight:600; }
.bp-tooltip { position:fixed; z-index:999; pointer-events:none; max-width:360px; padding:8px 10px; border-radius:6px; background:var(--card, #111827); color:var(--fg, #f9fafb); border:1px solid var(--border); font-size:12px; box-shadow:0 4px 16px rgba(0,0,0,0.35); }
.bp-anomalies { display:flex; flex-direction:column; gap:10px; }
.bp-anom { padding:12px; border-radius:8px; border:1px solid var(--border); background:var(--bg); }
.bp-anom-head { display:flex; align-items:center; gap:8px; margin-bottom:6px; flex-wrap:wrap; }
.bp-anom-ev, .bp-anom-fix { font-size:13px; margin-top:4px; }
.bp-doc-link { margin-left:auto; font-size:12px; }
`

const ganttInteractiveJS = `
(function() {
  const wrap = document.getElementById('bpGanttWrap');
  const filterEl = document.getElementById('bpFilter');
  const kindEl = document.getElementById('bpKind');
  const tip = document.getElementById('bpTooltip');
  if (!wrap || typeof BUILDPROF_DATA === 'undefined') return;

  function fmtMs(ms) {
    if (ms >= 60000) return (ms / 60000).toFixed(2) + 'm';
    if (ms >= 1000) return (ms / 1000).toFixed(2) + 's';
    return ms.toFixed(1) + 'ms';
  }

  function render() {
    const q = (filterEl ? filterEl.value : '').trim().toLowerCase();
    const kind = kindEl ? kindEl.value : 'all';
    const wall = Math.max(BUILDPROF_DATA.wall_time_ms || 0, 1);
    const items = (BUILDPROF_DATA.items || []).filter(function(it) {
      if (q && (it.name || '').toLowerCase().indexOf(q) === -1) return false;
      if (kind === 'build' && it.kind !== 'build') return false;
      if (kind === 'substitute' && it.kind !== 'substitute') return false;
      if (kind === 'critical' && !it.critical) return false;
      return true;
    });

    wrap.textContent = '';
    if (!items.length) {
      const p = document.createElement('p');
      p.className = 'muted';
      p.textContent = 'No derivations match the current filter.';
      wrap.appendChild(p);
      return;
    }

    const groups = new Map();
    items.forEach(function(it) {
      const gk = (it.kind === 'substitute' ? 'Sub ' : 'Worker ') + (it.lane || 0);
      if (!groups.has(gk)) groups.set(gk, []);
      groups.get(gk).push(it);
    });

    groups.forEach(function(list, label) {
      const row = document.createElement('div');
      row.className = 'bp-lane';
      const lbl = document.createElement('div');
      lbl.className = 'bp-lane-label';
      lbl.textContent = label;
      const track = document.createElement('div');
      track.className = 'bp-lane-track';

      list.forEach(function(it) {
        const bar = document.createElement('div');
        let cls = 'bp-bar ' + (it.kind === 'substitute' ? 'bp-bar-sub' : 'bp-bar-build');
        if (it.status === 'failed') cls = 'bp-bar bp-bar-failed';
        if (it.critical) cls += ' bp-bar-crit';
        bar.className = cls;

        const leftPct = Math.max(0, Math.min(99.5, (it.start_ms / wall) * 100));
        const widthPct = Math.max(0.6, Math.min(100 - leftPct, (it.duration_ms / wall) * 100));
        bar.style.left = leftPct.toFixed(3) + '%';
        bar.style.width = widthPct.toFixed(3) + '%';
        bar.textContent = it.name;

        bar.addEventListener('mousemove', function(ev) {
          if (!tip) return;
          tip.textContent = '';
          const title = document.createElement('div');
          title.style.fontWeight = '600';
          title.textContent = it.name + (it.critical ? ' [CRITICAL]' : '');
          tip.appendChild(title);

          const meta = document.createElement('div');
          meta.textContent = it.kind + ' · ' + it.status + ' · ' + fmtMs(it.duration_ms) + ' (' + fmtMs(it.start_ms) + ' → ' + fmtMs(it.end_ms) + ')';
          tip.appendChild(meta);

          if (it.phases && it.phases.length) {
            const ph = document.createElement('div');
            ph.textContent = 'Phases: ' + it.phases.map(function(x) { return x.name + '=' + fmtMs(x.duration_ms); }).join(', ');
            tip.appendChild(ph);
          }

          tip.hidden = false;
          tip.style.left = Math.min(window.innerWidth - 380, ev.clientX + 12) + 'px';
          tip.style.top = Math.min(window.innerHeight - 120, ev.clientY + 12) + 'px';
        });
        bar.addEventListener('mouseleave', function() {
          if (tip) tip.hidden = true;
        });

        track.appendChild(bar);
      });

      row.appendChild(lbl);
      row.appendChild(track);
      wrap.appendChild(row);
    });
  }

  if (filterEl) filterEl.addEventListener('input', render);
  if (kindEl) kindEl.addEventListener('change', render);
  render();
})();
`

func topSlowDerivations(drvs []DrvExecution, limit int) []DrvExecution {
	cp := make([]DrvExecution, len(drvs))
	copy(cp, drvs)
	sort.Slice(cp, func(i, j int) bool {
		if cp[i].DurationMs != cp[j].DurationMs {
			return cp[i].DurationMs > cp[j].DurationMs
		}
		return cp[i].Name < cp[j].Name
	})
	if limit > 0 && len(cp) > limit {
		cp = cp[:limit]
	}
	return cp
}

func msToUs(ms float64) int64 {
	if ms <= 0 {
		return 0
	}
	return int64(ms * 1000.0)
}

func formatDurationMs(ms float64) string {
	abs := ms
	sign := ""
	if abs < 0 {
		sign = "-"
		abs = -abs
	}
	switch {
	case abs >= 60000:
		return fmt.Sprintf("%s%.2fm", sign, abs/60000.0)
	case abs >= 1000:
		return fmt.Sprintf("%s%.2fs", sign, abs/1000.0)
	default:
		return fmt.Sprintf("%s%.1fms", sign, abs)
	}
}
