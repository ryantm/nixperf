package profile

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// htmlFlameNode represents one node in the interactive SVG icicle & collapsible flamegraph tree.
type htmlFlameNode struct {
	Name     string           `json:"name"`
	Scope    string           `json:"scope"`
	Samples  int64            `json:"samples"`
	Self     int64            `json:"self,omitempty"`
	Pct      float64          `json:"pct"`
	Children []*htmlFlameNode `json:"children,omitempty"`
}

// htmlSandwichLink represents one caller or callee edge in the inverted bottom-up Sandwich view.
type htmlSandwichLink struct {
	Name    string  `json:"name"`
	Scope   string  `json:"scope"`
	Samples int64   `json:"samples"`
	Pct     float64 `json:"pct"`
}

// htmlSandwichEntry represents one inspectable hot function in the Sandwich callers/callees view.
type htmlSandwichEntry struct {
	Name    string             `json:"name"`
	Scope   string             `json:"scope"`
	Self    int64              `json:"self"`
	SelfPct float64            `json:"self_pct"`
	Incl    int64              `json:"incl"`
	InclPct float64            `json:"incl_pct"`
	Callers []htmlSandwichLink `json:"callers"`
	Callees []htmlSandwichLink `json:"callees"`
}

// storeBlastDir aggregates IetsStats.StoreAdds by top-level source directory.
type storeBlastDir struct {
	Dir        string
	Count      int
	TotalBytes int64
	SharePct   float64
	CallSites  []string
}

// FormatHTML renders a zero-dependency, standalone single-file interactive HTML report
// containing headline metrics, live SVG RSS timeline sparkline, NixOS module/phase attribution,
// an interactive zoomable SVG icicle flamegraph, bottom-up Sandwich callers/callees view,
// Call-Graph Dominator Choke-Points, IFD & store-copy blast-radius summary, `iets` arena
// breakdown, and runtime anomalies.
func FormatHTML(r *ProfileResult) string {
	if r == nil {
		return report.RenderPage(report.HTMLPage{
			Title:    "nixperf Report",
			NoScript: true,
			Sections: []report.HTMLSection{
				{Title: "No profile data", BodyHTML: "<p class=\"muted\">No evaluation profile data was provided.</p>"},
			},
		})
	}

	evalLabel := r.Evaluator
	if evalLabel == "" {
		evalLabel = "nix"
	}

	badges := []report.HTMLBadge{{Text: evalLabel, Tone: "accent"}}
	if r.OOMKilled {
		badges = append(badges, report.HTMLBadge{Text: "OOM KILLED", Tone: "bad"})
	}
	if r.NixOSModules != nil && r.NixOSModules.Detected {
		badges = append(badges, report.HTMLBadge{Text: "evalModules", Tone: "info"})
	}
	if r.ExitCode != 0 {
		badges = append(badges, report.HTMLBadge{Text: fmt.Sprintf("Exit %d", r.ExitCode), Tone: "bad"})
	}

	var meta strings.Builder
	fmt.Fprintf(&meta, "<div class=\"meta\"><span><strong>Version:</strong> <code>%s</code></span>", report.EscapeHTML(r.NixVersion))
	if r.Timestamp != "" {
		fmt.Fprintf(&meta, "<span><strong>Timestamp:</strong> %s</span>", report.EscapeHTML(r.Timestamp))
	}
	meta.WriteString("</div>\n")
	if len(r.Command) > 0 {
		fmt.Fprintf(&meta, "<div class=\"cmd\"><code>%s</code></div>\n", report.EscapeHTML(strings.Join(r.Command, " ")))
	}

	// 1. Headline KPI Cards
	wallSub := fmt.Sprintf("User %.1f ms · Sys %.1f ms", r.Process.UserCPUMs, r.Process.SysCPUMs)
	if r.MultiRun != nil {
		wallSub = fmt.Sprintf("Median of %d runs (%.1f–%.1f ms)", r.MultiRun.Runs, r.MultiRun.MinWallMs, r.MultiRun.MaxWallMs)
	}
	rssTone := ""
	rssSub := "OS resident high-water mark"
	if r.OOMKilled {
		rssTone = "bad"
		rssSub = "OOM killed · live peak"
	} else if len(r.MemoryTimeline) >= 2 {
		rssSub = fmt.Sprintf("%d live samples · %+.1f MiB/s", len(r.MemoryTimeline), memoryGrowthRateMiBPerSec(r.MemoryTimeline))
	}

	kpis := []report.HTMLKPI{
		{Label: "Wall Time", Value: fmt.Sprintf("%.1f ms", r.WallMs), Sub: wallSub},
		{Label: "Peak RSS", Value: fmt.Sprintf("%.1f MiB", bytesToMiB(r.Process.PeakRSSBytes)), Sub: rssSub, Tone: rssTone},
	}
	if r.IetsStats != nil {
		is := r.IetsStats
		kpis = append(kpis,
			report.HTMLKPI{
				Label: "Bump Arena",
				Value: fmt.Sprintf("%.2f MiB", bytesToMiB(is.ArenaBytes)),
				Sub:   fmt.Sprintf("Mapped %.1f MiB · No mid-eval GC", bytesToMiB(is.ArenaMappedBytes)),
			},
			report.HTMLKPI{
				Label: "IR Compile",
				Value: fmt.Sprintf("%.2f ms", is.CompileMs),
				Sub:   fmt.Sprintf("%d files · IR %s bytes", is.Files, fmtInt(is.IRSize)),
			},
		)
	} else if r.NixStats != nil {
		d := r.Derived
		churn := ""
		if r.Process.PeakRSSBytes > 0 {
			churn = fmt.Sprintf("%.2fx Peak RSS churn", float64(d.GCTotalBytes)/float64(r.Process.PeakRSSBytes))
		}
		kpis = append(kpis,
			report.HTMLKPI{
				Label: "Eval CPU / GC",
				Value: fmt.Sprintf("%.1f ms", d.EvalCPUMs),
				Sub:   fmt.Sprintf("GC %.1f ms (%.1f%% · %d cycles)", d.GCTimeMs, d.GCFraction*100, d.GCCycles),
			},
			report.HTMLKPI{
				Label: "GC Total Allocated",
				Value: fmt.Sprintf("%.1f MiB", bytesToMiB(d.GCTotalBytes)),
				Sub:   churn,
			},
		)
	}
	if r.NixStats != nil {
		s := r.NixStats
		kpis = append(kpis, report.HTMLKPI{
			Label: "Calls / Thunks",
			Value: fmtInt(s.NrFunctionCalls),
			Sub:   fmt.Sprintf("%s thunks · %s primops", fmtInt(s.NrThunks), fmtInt(s.NrPrimOpCalls)),
		})
	}
	anomTone := ""
	if len(r.Anomalies) > 0 {
		anomTone = "warn"
		for _, a := range r.Anomalies {
			if strings.EqualFold(a.Severity, "high") {
				anomTone = "bad"
				break
			}
		}
	}
	kpis = append(kpis, report.HTMLKPI{
		Label: "Anomalies",
		Value: fmt.Sprintf("%d", len(r.Anomalies)),
		Sub:   "Automatic runtime checks",
		Tone:  anomTone,
	})

	// 2. Sections
	var sections []report.HTMLSection

	if rssHTML := RenderRSSSparklineFragment(r); rssHTML != "" {
		maxRSS := r.Process.PeakRSSBytes
		for _, pt := range r.MemoryTimeline {
			if pt.RSSBytes > maxRSS {
				maxRSS = pt.RSSBytes
			}
		}
		sections = append(sections, report.HTMLSection{
			ID:       "rss-timeline",
			Title:    "Live RSS Memory Timeline",
			Subtitle: fmt.Sprintf("%d samples · Peak %.1f MiB · Start %.1f MiB → End %.1f MiB (%+.1f MiB/s)", len(r.MemoryTimeline), bytesToMiB(maxRSS), bytesToMiB(r.MemoryTimeline[0].RSSBytes), bytesToMiB(r.MemoryTimeline[len(r.MemoryTimeline)-1].RSSBytes), memoryGrowthRateMiBPerSec(r.MemoryTimeline)),
			BodyHTML: rssHTML,
		})
	}

	sections = append(sections, report.HTMLSection{
		ID:       "anomalies",
		Title:    "Runtime Anomalies",
		BodyHTML: RenderAnomaliesFragment(r),
	})

	if fgHTML := RenderFlamegraphFragment(r); fgHTML != "" {
		fg := r.Flamegraph
		sections = append(sections, report.HTMLSection{
			ID:       "flamegraph",
			Title:    "Interactive Flamegraph & Hotspots",
			Subtitle: fmt.Sprintf("%s samples · %d unique stacks · %d Hz", fmtInt(fg.TotalSamples), fg.UniqueStacks, fg.Frequency),
			BodyHTML: fgHTML,
		})
	}

	if domHTML := RenderDominatorsFragment(r); domHTML != "" {
		sections = append(sections, report.HTMLSection{
			ID:       "dominators",
			Title:    "Call-Graph Dominator Choke-Points",
			Subtitle: "Optimizing or caching a choke-point eliminates its entire Retained % subtree",
			BodyHTML: domHTML,
		})
	}

	if nixosHTML := RenderNixOSModulesFragment(r); nixosHTML != "" {
		nm := r.NixOSModules
		sections = append(sections, report.HTMLSection{
			ID:        "nixos-modules",
			Title:     "NixOS / evalModules Attribution",
			TitleHTML: "NixOS / <code>evalModules</code> Attribution",
			Subtitle:  fmt.Sprintf("%.1f%% of eval (%s samples) · %s", nm.ModuleSharePct, fmtInt(nm.TotalModuleSamples), nm.DetectionReason),
			BodyHTML:  nixosHTML,
		})
	}

	if ifdHTML := RenderIFDAndStoreBlastFragment(r); ifdHTML != "" {
		sections = append(sections, report.HTMLSection{
			ID:       "ifd-store-blast",
			Title:    "IFD & Store-Copy Blast-Radius Summary",
			Subtitle: "Source tree NAR volume by top-level directory & Import-From-Derivation events",
			BodyHTML: ifdHTML,
		})
	}

	if memHTML, memTitle, memTitleHTML, memSub := renderMemoryBreakdownSection(r); memHTML != "" {
		sections = append(sections, report.HTMLSection{
			ID:        "memory-breakdown",
			Title:     memTitle,
			TitleHTML: memTitleHTML,
			Subtitle:  memSub,
			BodyHTML:  memHTML,
		})
	}

	if memoHTML := RenderMemoCandidatesFragment(r); memoHTML != "" {
		sections = append(sections, report.HTMLSection{
			ID:       "memoization",
			Title:    "High-ROI Memoization & Hoisting Candidates",
			BodyHTML: memoHTML,
		})
	}

	return report.RenderPage(report.HTMLPage{
		Title:      fmt.Sprintf("nixperf Evaluation Profile (%s)", evalLabel),
		Badges:     badges,
		MetaHTML:   meta.String(),
		BannerHTML: RenderOOMBannerFragment(r),
		KPIs:       kpis,
		Sections:   sections,
		ExtraCSS:   FlamegraphCSS(),
		ExtraJS:    RenderFlamegraphScript(r),
	})
}

// FlamegraphCSS returns the CSS styles required by RenderFlamegraphFragment and the
// other profile HTML fragments (sparkline, anomalies, NixOS phases, dominators, bars).
func FlamegraphCSS() string {
	return profileHTMLCSS
}

// RenderOOMBannerFragment renders the OOM kill diagnostic alert banner when r.OOMKilled is true.
func RenderOOMBannerFragment(r *ProfileResult) string {
	if r == nil || !r.OOMKilled {
		return ""
	}
	var b strings.Builder
	b.WriteString("<section class=\"oom-banner\">\n")
	fmt.Fprintf(&b, "<strong>OOM Kill Detected (Exit %d):</strong> Evaluation reached <strong>%.1f MiB</strong> Peak RSS over %.1f ms before termination.",
		r.ExitCode, bytesToMiB(r.Process.PeakRSSBytes), r.WallMs)
	if len(r.MemoryTimeline) >= 2 {
		fmt.Fprintf(&b, " Live <code>/proc</code> sampler captured %d points (avg growth <strong>%+.1f MiB/s</strong>).",
			len(r.MemoryTimeline), memoryGrowthRateMiBPerSec(r.MemoryTimeline))
	}
	b.WriteString(" Partial telemetry is preserved below.\n</section>\n")
	return b.String()
}

// RenderFlamegraphFragment returns the interactive HTML fragment for the zoomable SVG icicle
// flamegraph, bottom-up Sandwich callers/callees view, collapsible flamegraph tree, and
// hotspot bar tabs. Pair with FlamegraphCSS() and RenderFlamegraphScript(r) inside a report.HTMLPage.
func RenderFlamegraphFragment(r *ProfileResult) string {
	if r == nil || r.Flamegraph == nil || r.Flamegraph.TotalSamples <= 0 {
		return ""
	}
	fg := r.Flamegraph
	var b strings.Builder
	b.WriteString("<div class=\"controls\">\n")
	b.WriteString("<div class=\"tabs\" role=\"tablist\">\n")
	b.WriteString("<button class=\"tab active\" data-tab=\"icicle\" type=\"button\">Icicle Flamegraph</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"sandwich\" type=\"button\">Sandwich (Callers/Callees)</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"flame\" type=\"button\">Flamegraph Tree</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"paths\" type=\"button\">Top Call Paths</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"user\" type=\"button\">User Hotspots</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"incl\" type=\"button\">Top Inclusive</button>\n")
	b.WriteString("<button class=\"tab\" data-tab=\"self\" type=\"button\">Top Self</button>\n")
	b.WriteString("</div>\n")
	b.WriteString("<div class=\"search-wrap\"><input id=\"frameSearch\" type=\"search\" placeholder=\"Filter / highlight frames...\" aria-label=\"Filter frames\"><span id=\"matchStats\" class=\"muted\"></span><button id=\"resetZoomBtn\" class=\"btn btn-sm\" type=\"button\">Reset Zoom</button><button id=\"expandAllBtn\" class=\"btn btn-sm\" type=\"button\">Expand All</button><button id=\"collapseAllBtn\" class=\"btn btn-sm\" type=\"button\">Collapse</button></div>\n")
	b.WriteString("</div>\n")
	b.WriteString("<div class=\"legend\"><span class=\"swatch swatch-user\"></span>user <span class=\"swatch swatch-store\"></span>store/nixpkgs <span class=\"swatch swatch-expr\"></span>expr <span class=\"swatch swatch-internal\"></span>internal/primop</div>\n")

	// Interactive Zoomable SVG Icicle Flamegraph
	b.WriteString("<div id=\"tab-icicle\" class=\"tab-pane active\">\n")
	b.WriteString("<div id=\"zoomBreadcrumb\" class=\"zoom-bar muted\">Click any frame to zoom · Hover for details · Showing 100.0% (&lt;root&gt;)</div>\n")
	b.WriteString("<div id=\"icicleWrap\" class=\"icicle-wrap\"><svg id=\"icicleSvg\" class=\"icicle-svg\" role=\"img\" aria-label=\"Interactive zoomable SVG icicle flamegraph\"></svg></div>\n")
	b.WriteString("<div id=\"icicleTooltip\" class=\"icicle-tooltip\" hidden></div>\n")
	b.WriteString("</div>\n")

	// Inverted Bottom-Up Sandwich Callers/Callees View
	b.WriteString("<div id=\"tab-sandwich\" class=\"tab-pane\">\n")
	b.WriteString("<div class=\"sandwich-layout\">\n")
	b.WriteString("<div class=\"sandwich-list-pane\"><h3>Hot Functions (click to inspect)</h3><div id=\"sandwichList\" class=\"sandwich-list\"></div></div>\n")
	b.WriteString("<div class=\"sandwich-detail-pane\">\n")
	b.WriteString("<div id=\"sandwichHeader\" class=\"sandwich-head muted\">Select a function to inspect its callers &amp; callees.</div>\n")
	b.WriteString("<div class=\"sandwich-grid\">\n")
	b.WriteString("<div><h3>Callers (Who calls this)</h3><div id=\"sandwichCallers\" class=\"table-wrap\"></div></div>\n")
	b.WriteString("<div><h3>Callees (What this calls)</h3><div id=\"sandwichCallees\" class=\"table-wrap\"></div></div>\n")
	b.WriteString("</div>\n</div>\n</div>\n</div>\n")

	// Collapsible Flamegraph Tree
	b.WriteString("<div id=\"tab-flame\" class=\"tab-pane\"><div id=\"flameTree\" class=\"flame-tree\"></div></div>\n")

	// Top Call Paths bars
	b.WriteString("<div id=\"tab-paths\" class=\"tab-pane\">\n")
	if len(fg.TopCallPaths) == 0 {
		b.WriteString("<p class=\"muted\">No call paths recorded.</p>\n")
	} else {
		b.WriteString("<div class=\"bars\">\n")
		for _, cp := range fg.TopCallPaths {
			writeBarRow(&b, cp.Path, inferPathScope(cp.Path), cp.Pct, fmt.Sprintf("%.1f%% (%s)", cp.Pct, fmtInt(cp.Samples)), "")
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</div>\n")

	// User Hotspots
	b.WriteString("<div id=\"tab-user\" class=\"tab-pane\">\n")
	writeHotspotBars(&b, fg.UserHotspots, true)
	b.WriteString("</div>\n")

	// Top Inclusive
	b.WriteString("<div id=\"tab-incl\" class=\"tab-pane\">\n")
	writeHotspotBars(&b, fg.TopInclusive, false)
	b.WriteString("</div>\n")

	// Top Self
	b.WriteString("<div id=\"tab-self\" class=\"tab-pane\">\n")
	writeSelfBars(&b, fg.TopSelf)
	b.WriteString("</div>\n")
	return b.String()
}

// RenderFlamegraphScript returns the XSS-safe inline JavaScript payload and controller
// powering RenderFlamegraphFragment. Suitable for report.HTMLPage.ExtraJS.
func RenderFlamegraphScript(r *ProfileResult) string {
	var fg *FlamegraphSummary
	if r != nil {
		fg = r.Flamegraph
	}
	tree := buildHTMLFlameTree(fg)
	treeJSON, err := report.SafeJSONForScript(tree)
	if err != nil {
		treeJSON = "{}"
	}
	sandwich := buildHTMLSandwichData(fg, 60)
	sandwichJSON, err := report.SafeJSONForScript(sandwich)
	if err != nil {
		sandwichJSON = "[]"
	}
	var b strings.Builder
	b.WriteString("const FLAME_DATA = ")
	b.WriteString(treeJSON)
	b.WriteString(";\nconst SANDWICH_DATA = ")
	b.WriteString(sandwichJSON)
	b.WriteString(";\n")
	b.WriteString(profileFlameJS)
	return b.String()
}

// RenderAnomaliesFragment returns the HTML fragment listing runtime anomalies.
func RenderAnomaliesFragment(r *ProfileResult) string {
	if r == nil || len(r.Anomalies) == 0 {
		return "<p class=\"muted\">No runtime performance anomalies triggered automatic thresholds.</p>\n"
	}
	var b strings.Builder
	b.WriteString("<div class=\"anomaly-list\">\n")
	for _, an := range r.Anomalies {
		sev := strings.ToLower(an.Severity)
		tone := "accent"
		switch sev {
		case "high":
			tone = "bad"
		case "medium":
			tone = "warn"
		default:
			sev = "low"
		}
		docsURL := an.DocsURL
		if docsURL == "" && an.Code != "" {
			docsURL = AnomalyDocURL(an.Code)
		}
		safeURL := report.SafeHref(docsURL)
		fmt.Fprintf(&b, "<div class=\"anomaly anomaly-%s\">\n", sev)
		fmt.Fprintf(&b, "<div class=\"anomaly-head\">%s ", report.RenderBadge(report.HTMLBadge{Text: strings.ToUpper(sev), Tone: tone}))
		if safeURL != "" {
			fmt.Fprintf(&b, "<a class=\"code-link\" href=\"%s\" target=\"_blank\" rel=\"noopener noreferrer\"><code>%s</code></a> ", report.EscapeHTML(safeURL), report.EscapeHTML(an.Code))
		} else {
			fmt.Fprintf(&b, "<code>%s</code> ", report.EscapeHTML(an.Code))
		}
		fmt.Fprintf(&b, "<strong>%s</strong></div>\n", report.EscapeHTML(an.Title))
		fmt.Fprintf(&b, "<div class=\"anomaly-body\"><div><strong>Evidence:</strong> %s</div><div><strong>Action:</strong> %s</div></div>\n",
			report.EscapeHTML(an.Evidence), report.EscapeHTML(an.Suggestion))
		b.WriteString("</div>\n")
	}
	b.WriteString("</div>\n")
	return b.String()
}

// RenderDominatorsFragment returns the Call-Graph Dominator Choke-Points HTML table fragment.
func RenderDominatorsFragment(r *ProfileResult) string {
	if r == nil || r.Flamegraph == nil || len(r.Flamegraph.Dominators) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\" id=\"domTable\">\n<thead><tr>")
	b.WriteString("<th>Frame</th><th>Scope</th><th class=\"num\">Retained %</th><th class=\"num\">Incl %</th><th class=\"num\">Self %</th><th class=\"num\">Dominated Frames</th><th>Immediate Dominator</th>")
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, dom := range r.Flamegraph.Dominators {
		imm := dom.ImmediateDom
		if imm == "" {
			imm = "<root>"
		}
		fmt.Fprintf(&b, "<tr data-frame=\"%s\">", report.EscapeHTML(strings.ToLower(dom.Display)))
		fmt.Fprintf(&b, "<td><code>%s</code>", report.EscapeHTML(dom.Display))
		if dom.Snippet != "" {
			fmt.Fprintf(&b, "<div class=\"snippet\">%s</div>", report.EscapeHTML(dom.Snippet))
		}
		b.WriteString("</td>")
		sc := safeScope(dom.Scope)
		fmt.Fprintf(&b, "<td><span class=\"scope scope-%s\">%s</span></td>", sc, report.EscapeHTML(dom.Scope))
		fmt.Fprintf(&b, "<td class=\"num\"><div class=\"mini-bar-wrap\"><span><strong>%.1f%%</strong></span><div class=\"mini-bar\"><div class=\"mini-fill scope-%s\" style=\"width:%.1f%%\"></div></div></div></td>",
			dom.RetainedPct, sc, clampPct(dom.RetainedPct))
		fmt.Fprintf(&b, "<td class=\"num\">%.1f%%</td>", dom.InclPct)
		fmt.Fprintf(&b, "<td class=\"num\">%.1f%%</td>", dom.SelfPct)
		fmt.Fprintf(&b, "<td class=\"num\">%d</td>", dom.DominatedSubs)
		fmt.Fprintf(&b, "<td><code>%s</code></td></tr>\n", report.EscapeHTML(imm))
	}
	b.WriteString("</tbody>\n</table></div>\n")
	return b.String()
}

// RenderMemoCandidatesFragment returns the High-ROI Memoization & Hoisting Candidates table fragment.
func RenderMemoCandidatesFragment(r *ProfileResult) string {
	if r == nil || len(r.MemoCandidates) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Function</th><th>Scope</th><th class=\"num\">Calls</th><th class=\"num\">Incl %</th><th class=\"num\">ROI</th><th>Action</th></tr></thead>\n<tbody>\n")
	for _, mc := range r.MemoCandidates[:min(10, len(r.MemoCandidates))] {
		fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><span class=\"scope scope-%s\">%s</span></td><td class=\"num\">%s</td><td class=\"num\">%.1f%%</td><td class=\"num\">%.1f</td><td>%s</td></tr>\n",
			report.EscapeHTML(mc.Display), safeScope(mc.Scope), report.EscapeHTML(mc.Scope),
			fmtInt(mc.Calls), mc.InclPct, mc.ROIScore, report.EscapeHTML(mc.Suggestion))
	}
	b.WriteString("</tbody>\n</table></div>\n")
	return b.String()
}

// RenderRSSSparklineFragment returns the live SVG RSS memory sparkline fragment when >= 2 samples exist.
func RenderRSSSparklineFragment(r *ProfileResult) string {
	if r == nil || len(r.MemoryTimeline) < 2 {
		return ""
	}
	timeline := r.MemoryTimeline
	reportedPeak := r.Process.PeakRSSBytes
	oomKilled := r.OOMKilled

	const (
		svgW = 760.0
		svgH = 150.0
		padL = 58.0
		padR = 20.0
		padT = 18.0
		padB = 26.0
	)
	plotW := svgW - padL - padR
	plotH := svgH - padT - padB

	maxT := timeline[len(timeline)-1].ElapsedMs
	if maxT <= 0 {
		maxT = float64(len(timeline) - 1)
	}
	maxRSS := reportedPeak
	peakIdx := 0
	for i, pt := range timeline {
		if pt.RSSBytes > timeline[peakIdx].RSSBytes {
			peakIdx = i
		}
		if pt.RSSBytes > maxRSS {
			maxRSS = pt.RSSBytes
		}
	}
	if maxRSS <= 0 {
		maxRSS = 1
	}

	var linePts, areaPts strings.Builder
	fmt.Fprintf(&areaPts, "%.1f,%.1f ", padL, padT+plotH)
	var peakX, peakY float64
	for i, pt := range timeline {
		x := padL + (pt.ElapsedMs/maxT)*plotW
		if timeline[len(timeline)-1].ElapsedMs <= 0 {
			x = padL + (float64(i)/float64(len(timeline)-1))*plotW
		}
		y := padT + plotH - (float64(pt.RSSBytes)/float64(maxRSS))*plotH
		fmt.Fprintf(&linePts, "%.1f,%.1f ", x, y)
		fmt.Fprintf(&areaPts, "%.1f,%.1f ", x, y)
		if i == peakIdx {
			peakX, peakY = x, y
		}
	}
	fmt.Fprintf(&areaPts, "%.1f,%.1f", padL+plotW, padT+plotH)

	strokeColor := "#58a6ff"
	fillColor := "rgba(88,166,255,0.20)"
	if oomKilled {
		strokeColor = "#f85149"
		fillColor = "rgba(248,81,73,0.22)"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "<svg class=\"rss-sparkline\" viewBox=\"0 0 %.0f %.0f\" role=\"img\" aria-label=\"Live RSS memory sparkline\">\n", svgW, svgH)
	for _, frac := range []float64{0, 0.5, 1.0} {
		y := padT + plotH*(1.0-frac)
		valMiB := bytesToMiB(int64(float64(maxRSS) * frac))
		fmt.Fprintf(&b, "<line x1=\"%.1f\" y1=\"%.1f\" x2=\"%.1f\" y2=\"%.1f\" stroke=\"var(--border)\" stroke-dasharray=\"3,3\" />\n", padL, y, padL+plotW, y)
		fmt.Fprintf(&b, "<text x=\"%.1f\" y=\"%.1f\" text-anchor=\"end\" fill=\"var(--muted)\" font-size=\"10\">%.0f MiB</text>\n", padL-6, y+3, valMiB)
	}
	fmt.Fprintf(&b, "<polygon points=\"%s\" fill=\"%s\" />\n", strings.TrimSpace(areaPts.String()), fillColor)
	fmt.Fprintf(&b, "<polyline points=\"%s\" fill=\"none\" stroke=\"%s\" stroke-width=\"2.2\" stroke-linejoin=\"round\" />\n", strings.TrimSpace(linePts.String()), strokeColor)
	fmt.Fprintf(&b, "<circle cx=\"%.1f\" cy=\"%.1f\" r=\"4\" fill=\"%s\" />\n", peakX, peakY, strokeColor)
	fmt.Fprintf(&b, "<text x=\"%.1f\" y=\"%.1f\" fill=\"var(--muted)\" font-size=\"10\">0 ms</text>\n", padL, svgH-6)
	fmt.Fprintf(&b, "<text x=\"%.1f\" y=\"%.1f\" text-anchor=\"end\" fill=\"var(--muted)\" font-size=\"10\">%.1f ms</text>\n", padL+plotW, svgH-6, maxT)
	b.WriteString("</svg>\n")
	return b.String()
}

// RenderNixOSModulesFragment returns the NixOS / evalModules attribution fragment
// (phase breakdown, top modules, top option paths, and merge hotspots).
func RenderNixOSModulesFragment(r *ProfileResult) string {
	if r == nil || r.NixOSModules == nil || !r.NixOSModules.Detected {
		return ""
	}
	nm := r.NixOSModules
	var b strings.Builder

	if len(nm.PhaseBreakdown) > 0 {
		b.WriteString("<h3>Evaluation Phase Breakdown</h3>\n")
		b.WriteString("<div class=\"phase-stack\" role=\"img\" aria-label=\"evalModules phase stacked bar\">\n")
		for _, ph := range nm.PhaseBreakdown {
			if ph.ModulePct < 0.5 {
				continue
			}
			fmt.Fprintf(&b, "<div class=\"phase-seg phase-%s\" style=\"width:%.2f%%\" title=\"%s: %.1f%% of module eval (%.1f%% total)\"></div>",
				safePhaseSlug(ph.Phase), clampPct(ph.ModulePct),
				report.EscapeHTML(ph.Label), ph.ModulePct, ph.Pct)
		}
		b.WriteString("</div>\n")

		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Phase</th><th>Description</th><th class=\"num\">Samples</th><th class=\"num\">Eval %</th><th class=\"num\">Module %</th></tr></thead>\n<tbody>\n")
		for _, ph := range nm.PhaseBreakdown {
			fmt.Fprintf(&b, "<tr><td><span class=\"phase-dot phase-%s\"></span><code>%s</code></td><td>%s</td><td class=\"num\">%s</td><td class=\"num\">%.1f%%</td><td class=\"num\"><strong>%.1f%%</strong></td></tr>\n",
				safePhaseSlug(ph.Phase), report.EscapeHTML(ph.Phase), report.EscapeHTML(ph.Label),
				fmtInt(ph.Samples), ph.Pct, ph.ModulePct)
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}

	if len(nm.TopModules) > 0 {
		b.WriteString("<h3>Most Expensive Modules</h3>\n")
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Module</th><th>Scope</th><th class=\"num\">Samples</th><th class=\"num\">Eval %</th><th>Dominant Phase</th></tr></thead>\n<tbody>\n")
		for _, m := range nm.TopModules[:min(15, len(nm.TopModules))] {
			sc := safeScope(m.Scope)
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><span class=\"scope scope-%s\">%s</span></td><td class=\"num\">%s</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span><strong>%.1f%%</strong></span><div class=\"mini-bar\"><div class=\"mini-fill scope-%s\" style=\"width:%.1f%%\"></div></div></div></td><td><code>%s</code></td></tr>\n",
				report.EscapeHTML(m.Module), sc, report.EscapeHTML(m.Scope),
				fmtInt(m.Samples), m.Pct, sc, clampPct(m.Pct), report.EscapeHTML(m.TopPhase))
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}

	if len(nm.TopOptions) > 0 {
		b.WriteString("<h3>Most Expensive Option Paths</h3>\n")
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Option Path</th><th>Module</th><th class=\"num\">Samples</th><th class=\"num\">Eval %</th><th>Source</th></tr></thead>\n<tbody>\n")
		for _, opt := range nm.TopOptions[:min(15, len(nm.TopOptions))] {
			snip := report.TruncateLine(opt.Snippet, 80)
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><code>%s</code></td><td class=\"num\">%s</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span><strong>%.1f%%</strong></span><div class=\"mini-bar\"><div class=\"mini-fill scope-user\" style=\"width:%.1f%%\"></div></div></div></td><td><code>%s</code></td></tr>\n",
				report.EscapeHTML(opt.OptionPath), report.EscapeHTML(opt.Module), fmtInt(opt.Samples),
				opt.Pct, clampPct(opt.Pct), report.EscapeHTML(snip))
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}

	if len(nm.MergeHotspots) > 0 {
		b.WriteString("<h3>Top Merge &amp; Module-System Hotspots</h3>\n")
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Frame</th><th class=\"num\">Incl %</th><th class=\"num\">Self %</th></tr></thead>\n<tbody>\n")
		for _, h := range nm.MergeHotspots[:min(10, len(nm.MergeHotspots))] {
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%.1f%%</td><td class=\"num\">%.1f%%</td></tr>\n",
				report.EscapeHTML(h.Display), h.InclPct, h.SelfPct)
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}
	return b.String()
}

// RenderIFDAndStoreBlastFragment returns the HTML fragment for store-copy blast radius and IFD events.
func RenderIFDAndStoreBlastFragment(r *ProfileResult) string {
	if r == nil {
		return ""
	}
	hasStoreAdds := r.IetsStats != nil && len(r.IetsStats.StoreAdds) > 0
	hasIFDEvents := r.CallTrace != nil && len(r.CallTrace.IFDEvents) > 0
	if !hasStoreAdds && !hasIFDEvents {
		return ""
	}
	var b strings.Builder

	if hasStoreAdds {
		dirs := aggregateStoreAddBlastRadius(r.IetsStats.StoreAdds, r.WorkDir)
		fmt.Fprintf(&b, "<h3>Store-Copy Blast Radius (%d directories · %.2f MiB total)</h3>\n",
			len(dirs), bytesToMiB(r.IetsStats.TotalStoreAddBytes))
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Top-Level Source Dir</th><th class=\"num\">Adds</th><th class=\"num\">Total Size</th><th class=\"num\">Share</th><th>Call Sites</th></tr></thead>\n<tbody>\n")
		for _, d := range dirs[:min(12, len(dirs))] {
			sites := strings.Join(d.CallSites[:min(3, len(d.CallSites))], ", ")
			sizeStr := fmt.Sprintf("%.2f KiB", float64(d.TotalBytes)/1024.0)
			if d.TotalBytes >= 1024*1024 {
				sizeStr = fmt.Sprintf("%.2f MiB", bytesToMiB(d.TotalBytes))
			}
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%d</td><td class=\"num\">%s</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span>%.1f%%</span><div class=\"mini-bar\"><div class=\"mini-fill scope-user\" style=\"width:%.1f%%\"></div></div></div></td><td><code>%s</code></td></tr>\n",
				report.EscapeHTML(d.Dir), d.Count, report.EscapeHTML(sizeStr), d.SharePct, clampPct(d.SharePct), report.EscapeHTML(sites))
		}
		b.WriteString("</tbody>\n</table></div>\n")
	}

	if hasIFDEvents {
		ct := r.CallTrace
		fmt.Fprintf(&b, "<h3>Import-From-Derivation (IFD) Events (%d detected)</h3>\n", len(ct.IFDEvents))
		b.WriteString("<ul class=\"ifd-list\">\n")
		for _, ev := range ct.IFDEvents {
			fmt.Fprintf(&b, "<li><code>%s</code></li>\n", report.EscapeHTML(ev))
		}
		b.WriteString("</ul>\n")
		if len(ct.TopByIncl) > 0 {
			b.WriteString("<h3>Correlated Call-Site Timings (<code>--trace-function-calls</code>)</h3>\n")
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Call Site</th><th>Scope</th><th class=\"num\">Calls</th><th class=\"num\">Incl (ms)</th><th class=\"num\">Self (ms)</th><th class=\"num\">Max Incl (ms)</th></tr></thead>\n<tbody>\n")
			for _, cs := range ct.TopByIncl[:min(8, len(ct.TopByIncl))] {
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><span class=\"scope scope-%s\">%s</span></td><td class=\"num\">%s</td><td class=\"num\">%.2f</td><td class=\"num\">%.2f</td><td class=\"num\">%.2f</td></tr>\n",
					report.EscapeHTML(cs.Display), safeScope(cs.Scope), report.EscapeHTML(cs.Scope),
					fmtInt(cs.Calls), cs.TotalInclMs, cs.TotalSelfMs, cs.MaxInclMs)
			}
			b.WriteString("</tbody>\n</table></div>\n")
		}
	}
	return b.String()
}

// RenderMemoryBreakdownFragment returns the HTML fragment for either iets bump-arena
// object buckets or C++ Nix structured memory allocations.
func RenderMemoryBreakdownFragment(r *ProfileResult) string {
	htmlOut, _, _, _ := renderMemoryBreakdownSection(r)
	return htmlOut
}

func renderMemoryBreakdownSection(r *ProfileResult) (bodyHTML, title, titleHTML, subtitle string) {
	if r == nil {
		return "", "", "", ""
	}
	var b strings.Builder
	if r.IetsStats != nil {
		is := r.IetsStats
		title = "iets Bump-Arena Breakdown"
		titleHTML = "<code>iets</code> Bump-Arena Breakdown"
		subtitle = fmt.Sprintf("%.2f MiB allocated · %.1f MiB mapped · mode: %s",
			bytesToMiB(is.ArenaBytes), bytesToMiB(is.ArenaMappedBytes), is.ProfileMode)
		if len(is.TopBuckets) > 0 {
			tot := float64(max(int64(1), is.ArenaBytes))
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Object Kind</th><th class=\"num\">Count</th><th class=\"num\">Bytes</th><th class=\"num\">Share</th></tr></thead>\n<tbody>\n")
			for _, bk := range is.TopBuckets[:min(15, len(is.TopBuckets))] {
				pct := 100.0 * float64(bk.Bytes) / tot
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%s</td><td class=\"num\">%.2f MiB</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span>%.1f%%</span><div class=\"mini-bar\"><div class=\"mini-fill scope-expr\" style=\"width:%.1f%%\"></div></div></div></td></tr>\n",
					report.EscapeHTML(bk.Kind), fmtInt(bk.Count), bytesToMiB(bk.Bytes), pct, clampPct(pct))
			}
			b.WriteString("</tbody>\n</table></div>\n")
		}
		if len(is.StoreAdds) > 0 {
			fmt.Fprintf(&b, "<h3>Store Additions (<code>IETS_EVENTS=store</code>: %d events, %.2f MiB total)</h3>\n",
				len(is.StoreAdds), bytesToMiB(is.TotalStoreAddBytes))
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Kind</th><th class=\"num\">Size</th><th>From</th><th>At</th></tr></thead>\n<tbody>\n")
			for _, sa := range is.StoreAdds[:min(15, len(is.StoreAdds))] {
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%.2f KiB</td><td><code>%s</code></td><td><code>%s</code></td></tr>\n",
					report.EscapeHTML(sa.Kind), float64(sa.Size)/1024.0, report.EscapeHTML(sa.From), report.EscapeHTML(sa.At))
			}
			b.WriteString("</tbody>\n</table></div>\n")
		}
		if b.Len() == 0 {
			b.WriteString("<p class=\"muted\">No per-bucket arena breakdown recorded.</p>\n")
		}
		return b.String(), title, titleHTML, subtitle
	}
	if r.NixStats != nil && r.Derived.StructuredBytesTotal > 0 {
		s := r.NixStats
		tot := float64(r.Derived.StructuredBytesTotal)
		title = "Memory Allocation Breakdown"
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Bucket</th><th class=\"num\">Bytes</th><th class=\"num\">Share</th><th>Details</th></tr></thead>\n<tbody>\n")
		rows := []struct {
			name   string
			bytes  int64
			detail string
		}{
			{"Values", s.Values.Bytes, fmt.Sprintf("%s values", fmtInt(s.Values.Number))},
			{"AttrSets (sets)", s.Sets.Bytes, fmt.Sprintf("%s sets, %s bindings", fmtInt(s.Sets.Number), fmtInt(s.Sets.Elements))},
			{"Lists (list)", s.List.Bytes, fmt.Sprintf("%s elements, %s concats", fmtInt(s.List.Elements), fmtInt(s.List.Concats))},
			{"Closure Envs", s.Envs.Bytes, fmt.Sprintf("%s envs, %s slots", fmtInt(s.Envs.Number), fmtInt(s.Envs.Elements))},
			{"Symbols", s.Symbols.Bytes, fmt.Sprintf("%s symbols", fmtInt(s.Symbols.Number))},
		}
		for _, row := range rows {
			pct := 100.0 * float64(row.bytes) / tot
			fmt.Fprintf(&b, "<tr><td>%s</td><td class=\"num\">%.2f MiB</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span>%.1f%%</span><div class=\"mini-bar\"><div class=\"mini-fill scope-store\" style=\"width:%.1f%%\"></div></div></div></td><td>%s</td></tr>\n",
				report.EscapeHTML(row.name), bytesToMiB(row.bytes), pct, clampPct(pct), report.EscapeHTML(row.detail))
		}
		b.WriteString("</tbody>\n</table></div>\n")
		return b.String(), title, "", ""
	}
	return "", "", "", ""
}

func aggregateStoreAddBlastRadius(adds []IetsStoreAdd, workDir string) []storeBlastDir {
	type agg struct {
		dir       string
		count     int
		bytes     int64
		sitesSeen map[string]bool
		sites     []string
	}
	byDir := make(map[string]*agg)
	var totalBytes int64
	for _, sa := range adds {
		dir := topLevelSourceDir(sa.From, workDir)
		ag, ok := byDir[dir]
		if !ok {
			ag = &agg{dir: dir, sitesSeen: make(map[string]bool)}
			byDir[dir] = ag
		}
		ag.count++
		ag.bytes += sa.Size
		totalBytes += sa.Size
		if sa.At != "" && !ag.sitesSeen[sa.At] {
			ag.sitesSeen[sa.At] = true
			ag.sites = append(ag.sites, sa.At)
		}
	}
	totF := float64(max(int64(1), totalBytes))
	out := make([]storeBlastDir, 0, len(byDir))
	for _, ag := range byDir {
		sort.Strings(ag.sites)
		out = append(out, storeBlastDir{
			Dir:        ag.dir,
			Count:      ag.count,
			TotalBytes: ag.bytes,
			SharePct:   100.0 * float64(ag.bytes) / totF,
			CallSites:  ag.sites,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalBytes != out[j].TotalBytes {
			return out[i].TotalBytes > out[j].TotalBytes
		}
		return out[i].Dir < out[j].Dir
	})
	return out
}

func topLevelSourceDir(from, workDir string) string {
	from = strings.TrimSpace(from)
	if from == "" || from == "text" {
		return "<inline text>"
	}
	cleaned := filepath.Clean(from)
	if workDir != "" {
		if rel, err := filepath.Rel(workDir, cleaned); err == nil && !strings.HasPrefix(rel, "..") {
			if rel == "." {
				return "./"
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			return parts[0] + "/"
		}
	}
	slash := filepath.ToSlash(cleaned)
	if strings.HasPrefix(slash, "/") {
		parts := strings.Split(strings.TrimPrefix(slash, "/"), "/")
		if len(parts) >= 2 {
			return "/" + parts[0] + "/" + parts[1]
		}
		return slash
	}
	parts := strings.Split(slash, "/")
	if len(parts) > 0 && parts[0] != "" {
		return parts[0]
	}
	return slash
}

func buildHTMLFlameTree(fg *FlamegraphSummary) *htmlFlameNode {
	root := &htmlFlameNode{Name: "<root>", Scope: "internal"}
	if fg == nil || fg.TotalSamples <= 0 {
		return root
	}
	root.Samples = fg.TotalSamples
	root.Pct = 100.0

	scopeByDisplay := buildScopeIndex(fg)
	stacks := extractExportStacks(fg)
	totalF := float64(fg.TotalSamples)

	if len(stacks) > 0 {
		var stackSum int64
		for _, st := range stacks {
			stackSum += st.Samples
		}
		denom := totalF
		if stackSum > fg.TotalSamples {
			root.Samples = stackSum
			denom = float64(stackSum)
		}
		for _, st := range stacks {
			cur := root
			for i, part := range st.Frames {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				sc := scopeByDisplay[part]
				if sc == "" {
					sc = inferFrameScope(part)
				}
				var child *htmlFlameNode
				for _, ch := range cur.Children {
					if ch.Name == part {
						child = ch
						break
					}
				}
				if child == nil {
					child = &htmlFlameNode{Name: part, Scope: sc}
					cur.Children = append(cur.Children, child)
				}
				child.Samples += st.Samples
				if i == len(st.Frames)-1 {
					child.Self += st.Samples
				}
				cur = child
			}
		}
		assignFlamePcts(root, denom)
	} else {
		for _, h := range fg.TopInclusive {
			root.Children = append(root.Children, &htmlFlameNode{
				Name:    h.Display,
				Scope:   safeScope(h.Scope),
				Samples: h.InclSamples,
				Self:    h.SelfSamples,
				Pct:     h.InclPct,
			})
		}
	}

	sortFlameChildren(root)
	return root
}

func assignFlamePcts(n *htmlFlameNode, totalF float64) {
	if totalF > 0 {
		n.Pct = 100.0 * float64(n.Samples) / totalF
	}
	for _, ch := range n.Children {
		assignFlamePcts(ch, totalF)
	}
}

func buildHTMLSandwichData(fg *FlamegraphSummary, maxFuncs int) []htmlSandwichEntry {
	if fg == nil || fg.TotalSamples <= 0 {
		return []htmlSandwichEntry{}
	}
	if maxFuncs <= 0 {
		maxFuncs = 60
	}
	stacks := extractExportStacks(fg)
	if len(stacks) == 0 {
		return []htmlSandwichEntry{}
	}

	scopeByDisplay := buildScopeIndex(fg)
	type fnAgg struct {
		name    string
		scope   string
		self    int64
		incl    int64
		callers map[string]int64
		callees map[string]int64
	}
	fns := make(map[string]*fnAgg)
	ensure := func(name string) *fnAgg {
		ag, ok := fns[name]
		if !ok {
			sc := scopeByDisplay[name]
			if sc == "" {
				sc = inferFrameScope(name)
			}
			ag = &fnAgg{
				name:    name,
				scope:   safeScope(sc),
				callers: make(map[string]int64),
				callees: make(map[string]int64),
			}
			fns[name] = ag
		}
		return ag
	}

	var totalSamples int64
	for _, st := range stacks {
		if len(st.Frames) == 0 || st.Samples <= 0 {
			continue
		}
		totalSamples += st.Samples
		seenIncl := make(map[string]bool, len(st.Frames))
		seenEdges := make(map[[2]string]bool, len(st.Frames))

		for i, fr := range st.Frames {
			ag := ensure(fr)
			if !seenIncl[fr] {
				seenIncl[fr] = true
				ag.incl += st.Samples
			}
			if i == len(st.Frames)-1 {
				ag.self += st.Samples
			}
			if i > 0 {
				caller := st.Frames[i-1]
				if caller != fr {
					edge := [2]string{caller, fr}
					if !seenEdges[edge] {
						seenEdges[edge] = true
						ag.callers[caller] += st.Samples
						ensure(caller).callees[fr] += st.Samples
					}
				}
			}
		}
	}
	if totalSamples == 0 {
		return []htmlSandwichEntry{}
	}
	denom := float64(max(fg.TotalSamples, totalSamples))

	entries := make([]htmlSandwichEntry, 0, len(fns))
	for _, ag := range fns {
		inclF := float64(max(int64(1), ag.incl))
		buildLinks := func(m map[string]int64) []htmlSandwichLink {
			links := make([]htmlSandwichLink, 0, len(m))
			for k, v := range m {
				sc := scopeByDisplay[k]
				if sc == "" {
					sc = inferFrameScope(k)
				}
				links = append(links, htmlSandwichLink{
					Name:    k,
					Scope:   safeScope(sc),
					Samples: v,
					Pct:     100.0 * float64(v) / inclF,
				})
			}
			sort.Slice(links, func(i, j int) bool {
				if links[i].Samples != links[j].Samples {
					return links[i].Samples > links[j].Samples
				}
				return links[i].Name < links[j].Name
			})
			if len(links) > 15 {
				links = links[:15]
			}
			return links
		}
		entries = append(entries, htmlSandwichEntry{
			Name:    ag.name,
			Scope:   ag.scope,
			Self:    ag.self,
			SelfPct: 100.0 * float64(ag.self) / denom,
			Incl:    ag.incl,
			InclPct: 100.0 * float64(ag.incl) / denom,
			Callers: buildLinks(ag.callers),
			Callees: buildLinks(ag.callees),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Incl != entries[j].Incl {
			return entries[i].Incl > entries[j].Incl
		}
		if entries[i].Self != entries[j].Self {
			return entries[i].Self > entries[j].Self
		}
		return entries[i].Name < entries[j].Name
	})
	if len(entries) > maxFuncs {
		entries = entries[:maxFuncs]
	}
	return entries
}

func sortFlameChildren(n *htmlFlameNode) {
	sort.Slice(n.Children, func(i, j int) bool {
		if n.Children[i].Samples != n.Children[j].Samples {
			return n.Children[i].Samples > n.Children[j].Samples
		}
		return n.Children[i].Name < n.Children[j].Name
	})
	for _, ch := range n.Children {
		sortFlameChildren(ch)
	}
}

func writeBarRow(b *strings.Builder, label, scope string, pct float64, metricText, snippet string) {
	sc := safeScope(scope)
	fmt.Fprintf(b, "<div class=\"bar-row\" data-frame=\"%s\">", report.EscapeHTML(strings.ToLower(label)))
	fmt.Fprintf(b, "<div class=\"bar-label\"><code>%s</code>", report.EscapeHTML(label))
	if snippet != "" {
		fmt.Fprintf(b, "<div class=\"snippet\">%s</div>", report.EscapeHTML(snippet))
	}
	b.WriteString("</div>")
	fmt.Fprintf(b, "<div class=\"bar-track\"><div class=\"bar-fill scope-%s\" style=\"width:%.1f%%\"></div><span class=\"bar-val\">%s</span></div></div>\n",
		sc, clampPct(pct), report.EscapeHTML(metricText))
}

func writeHotspotBars(b *strings.Builder, entries []HotspotEntry, boundary bool) {
	if len(entries) == 0 {
		b.WriteString("<p class=\"muted\">No frames in this category.</p>\n")
		return
	}
	b.WriteString("<div class=\"bars\">\n")
	for _, h := range entries {
		pct := h.InclPct
		metric := fmt.Sprintf("incl %.1f%% · self %.1f%%", h.InclPct, h.SelfPct)
		if boundary {
			pct = h.BoundaryPct
			metric = fmt.Sprintf("boundary %.1f%% · incl %.1f%%", h.BoundaryPct, h.InclPct)
		}
		writeBarRow(b, h.Display, h.Scope, pct, metric, h.Snippet)
	}
	b.WriteString("</div>\n")
}

func writeSelfBars(b *strings.Builder, entries []HotspotEntry) {
	if len(entries) == 0 {
		b.WriteString("<p class=\"muted\">No self-time frames recorded.</p>\n")
		return
	}
	b.WriteString("<div class=\"bars\">\n")
	for _, h := range entries {
		writeBarRow(b, h.Display, h.Scope, h.SelfPct, fmt.Sprintf("self %.1f%% · incl %.1f%%", h.SelfPct, h.InclPct), h.Snippet)
	}
	b.WriteString("</div>\n")
}

func safeScope(s string) string {
	switch s {
	case "user", "store", "expr", "internal":
		return s
	default:
		return "internal"
	}
}

func safePhaseSlug(p string) string {
	switch p {
	case "module_discovery", "option_decls", "config_merge", "type_checking", "mkif_pushdown", "fixed_point", "package_eval":
		return p
	default:
		return "config_merge"
	}
}

func inferFrameScope(name string) string {
	switch {
	case strings.HasPrefix(name, "primop"), strings.HasPrefix(name, "<root>"), strings.HasPrefix(name, "..."):
		return "internal"
	case strings.HasPrefix(name, "<expr>"):
		return "expr"
	case isRuntimePseudoPath(name):
		return "runtime"
	case strings.HasPrefix(name, "«"):
		if end := strings.Index(name, "»/"); end > 0 {
			lowInner := strings.ToLower(name[len("«"):end])
			if strings.HasPrefix(lowInner, "github:nixos/nixpkgs") ||
				strings.HasPrefix(lowInner, "gitlab:nixos/nixpkgs") ||
				strings.HasPrefix(lowInner, "flake:nixpkgs") {
				return "nixpkgs"
			}
			return "flake"
		}
		return "runtime"
	case strings.HasPrefix(name, "<") && strings.Contains(name, ">/"):
		return "store"
	default:
		return "user"
	}
}

func inferPathScope(path string) string {
	parts := strings.Split(path, " -> ")
	for i := len(parts) - 1; i >= 0; i-- {
		if inferFrameScope(strings.TrimSpace(parts[i])) == "user" {
			return "user"
		}
	}
	if len(parts) > 0 {
		return inferFrameScope(strings.TrimSpace(parts[len(parts)-1]))
	}
	return "internal"
}

func clampPct(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

const profileHTMLCSS = `
:root {
  --user: #f0883e; --store: #4b8bbe; --nixpkgs: #4b8bbe; --flake: #58a6ff; --expr: #a371f7; --internal: #6e7681; --runtime: #6e7681;
}
.oom-banner { background: var(--bad-bg); border: 1px solid var(--bad); border-left: 5px solid var(--bad); border-radius: 8px; padding: 12px 16px; margin-bottom: 18px; font-size: 0.9rem; }
.anomaly-list { display: grid; gap: 10px; }
.anomaly { border: 1px solid var(--border); border-left: 4px solid var(--accent); border-radius: 6px; padding: 10px 14px; background: var(--surface-2); }
.anomaly-high { border-left-color: var(--bad); }
.anomaly-medium { border-left-color: var(--warn); }
.anomaly-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-bottom: 6px; }
.anomaly-body { font-size: 0.86rem; display: grid; gap: 4px; color: var(--muted); }
.anomaly-body strong { color: var(--text); }
.code-link { color: var(--accent); text-decoration: none; }
.code-link:hover { text-decoration: underline; }
.controls { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 10px; margin-bottom: 10px; }
.tabs { display: flex; gap: 6px; flex-wrap: wrap; }
.tab { background: var(--surface-2); color: var(--muted); border: 1px solid var(--border); border-radius: 6px; padding: 6px 12px; cursor: pointer; font-size: 0.84rem; }
.tab.active { background: var(--accent); color: #fff; border-color: var(--accent); }
.search-wrap { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.search-wrap input { background: var(--surface-2); color: var(--text); border: 1px solid var(--border); border-radius: 6px; padding: 5px 10px; font-size: 0.84rem; min-width: 210px; }
.legend { display: flex; gap: 14px; align-items: center; font-size: 0.78rem; color: var(--muted); margin-bottom: 12px; flex-wrap: wrap; }
.swatch { display: inline-block; width: 10px; height: 10px; border-radius: 2px; margin-right: 4px; vertical-align: middle; }
.swatch-user, .scope-user { background: var(--user); color: #111; }
.swatch-store, .scope-store { background: var(--store); color: #fff; }
.swatch-expr, .scope-expr { background: var(--expr); color: #fff; }
.swatch-internal, .scope-internal { background: var(--internal); color: #fff; }
.scope { display: inline-block; padding: 1px 7px; border-radius: 4px; font-size: 0.74rem; font-weight: 600; }
.tab-pane { display: none; }
.tab-pane.active { display: block; }
.zoom-bar { margin-bottom: 8px; font-size: 0.82rem; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.icicle-wrap { width: 100%; overflow-x: auto; background: var(--bg); border: 1px solid var(--border); border-radius: 6px; padding: 8px; }
.icicle-svg { width: 100%; display: block; min-height: 80px; }
.ic-rect { cursor: pointer; stroke: var(--bg); stroke-width: 1; transition: opacity 0.12s ease; }
.ic-rect:hover { opacity: 0.85; stroke: #fff; stroke-width: 1.5; }
.ic-rect.ic-dim { opacity: 0.25; }
.ic-rect.ic-match { fill: #f7d154 !important; }
.ic-label { pointer-events: none; font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 11px; fill: #fff; }
.ic-label-dark { fill: #111; }
.icicle-tooltip { position: fixed; z-index: 9999; pointer-events: none; background: var(--surface); border: 1px solid var(--accent); border-radius: 6px; padding: 8px 10px; font-size: 0.8rem; max-width: 480px; box-shadow: var(--shadow); }
.sandwich-layout { display: grid; grid-template-columns: minmax(260px, 1fr) minmax(360px, 2fr); gap: 14px; }
.sandwich-list { max-height: 440px; overflow-y: auto; display: grid; gap: 4px; }
.sw-item { text-align: left; width: 100%; background: var(--surface-2); color: var(--text); border: 1px solid var(--border); border-radius: 5px; padding: 6px 8px; cursor: pointer; display: flex; justify-content: space-between; align-items: center; gap: 8px; font-size: 0.8rem; }
.sw-item:hover { border-color: var(--accent); }
.sw-item.active { border-color: var(--accent); background: var(--accent-bg); }
.sw-item code { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sandwich-head { padding: 8px 10px; background: var(--surface-2); border: 1px solid var(--border); border-radius: 6px; margin-bottom: 10px; font-size: 0.85rem; }
.sandwich-grid { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.rss-sparkline { width: 100%; height: auto; max-height: 170px; display: block; background: var(--bg); border: 1px solid var(--border); border-radius: 6px; }
.phase-stack { display: flex; height: 20px; border-radius: 6px; overflow: hidden; border: 1px solid var(--border); margin-bottom: 12px; }
.phase-seg { height: 100%; }
.phase-dot { display: inline-block; width: 9px; height: 9px; border-radius: 50%; margin-right: 6px; vertical-align: middle; }
.phase-module_discovery { background: #58a6ff; }
.phase-option_decls { background: #3fb950; }
.phase-config_merge { background: #f0883e; }
.phase-type_checking { background: #f85149; }
.phase-mkif_pushdown { background: #a371f7; }
.phase-fixed_point { background: #d29922; }
.phase-package_eval { background: #39c5cf; }
.ifd-list { margin: 6px 0 12px; padding-left: 18px; font-size: 0.84rem; }
.ifd-list li { margin: 4px 0; overflow-wrap: anywhere; }
.flame-tree { font-size: 0.84rem; }
.ft-node { margin: 3px 0; }
.ft-row { display: flex; align-items: center; gap: 8px; padding: 5px 8px; border-radius: 5px; background: var(--surface-2); border: 1px solid var(--border); cursor: pointer; position: relative; overflow: hidden; }
.ft-row:hover { border-color: var(--accent); }
.ft-row.match { outline: 2px solid #f7d154; }
.ft-row.dim { opacity: 0.35; }
.ft-bg { position: absolute; left: 0; top: 0; bottom: 0; opacity: 0.28; pointer-events: none; }
.ft-toggle { width: 16px; text-align: center; font-weight: 700; color: var(--muted); z-index: 1; user-select: none; }
.ft-name { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; z-index: 1; }
.ft-pct { font-variant-numeric: tabular-nums; font-weight: 600; z-index: 1; white-space: nowrap; }
.ft-children { margin-left: 18px; padding-left: 10px; border-left: 1px dashed var(--border); }
.ft-children.collapsed { display: none; }
.bars { display: grid; gap: 8px; }
.bar-row { display: grid; grid-template-columns: minmax(220px, 1.4fr) minmax(180px, 1fr); gap: 12px; align-items: center; padding: 6px 8px; border-radius: 6px; background: var(--surface-2); }
.bar-row.dim { opacity: 0.3; }
.bar-label { overflow-wrap: anywhere; font-size: 0.84rem; }
.bar-track { position: relative; height: 22px; background: var(--bg); border-radius: 4px; overflow: hidden; display: flex; align-items: center; }
.bar-fill { height: 100%; opacity: 0.8; }
.bar-val { position: absolute; right: 8px; font-size: 0.78rem; font-weight: 600; text-shadow: 0 1px 2px rgba(0,0,0,0.65); color: #fff; }
.snippet { font-family: ui-monospace, monospace; font-size: 0.76rem; color: var(--muted); margin-top: 2px; }
.mini-bar-wrap { display: inline-flex; align-items: center; gap: 8px; justify-content: flex-end; }
.mini-bar { width: 72px; height: 8px; background: var(--bg); border-radius: 4px; overflow: hidden; }
.mini-fill { height: 100%; }
@media (max-width: 860px) { .bar-row, .sandwich-layout, .sandwich-grid { grid-template-columns: 1fr; } }
`

const profileFlameJS = `
(function() {
  document.querySelectorAll('.tab').forEach(btn => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.tab').forEach(t => t.classList.remove('active'));
      document.querySelectorAll('.tab-pane').forEach(p => p.classList.remove('active'));
      btn.classList.add('active');
      const pane = document.getElementById('tab-' + btn.dataset.tab);
      if (pane) pane.classList.add('active');
    });
  });

  // --- 1. Interactive Zoomable SVG Icicle Flamegraph ---
  const icicleSvg = document.getElementById('icicleSvg');
  const zoomBar = document.getElementById('zoomBreadcrumb');
  const tooltip = document.getElementById('icicleTooltip');
  const resetZoomBtn = document.getElementById('resetZoomBtn');
  const searchInput = document.getElementById('frameSearch');
  const matchStats = document.getElementById('matchStats');

  const SCOPE_COLORS = {
    user: '#f0883e',
    store: '#4b8bbe',
    expr: '#a371f7',
    internal: '#6e7681'
  };

  let currentZoomPath = [];
  let currentQuery = '';

  function nodeAtPath(path) {
    let cur = FLAME_DATA;
    const ancestors = [];
    for (const idx of path) {
      if (!cur || !cur.children || !cur.children[idx]) break;
      ancestors.push(cur);
      cur = cur.children[idx];
    }
    return { node: cur, ancestors };
  }

  function maxDepth(node) {
    if (!node || !node.children || node.children.length === 0) return 1;
    let d = 0;
    for (const ch of node.children) {
      const cd = maxDepth(ch);
      if (cd > d) d = cd;
    }
    return 1 + d;
  }

  function renderIcicle() {
    if (!icicleSvg || !FLAME_DATA || !FLAME_DATA.samples) return;
    const svgNS = 'http://www.w3.org/2000/svg';
    while (icicleSvg.firstChild) icicleSvg.removeChild(icicleSvg.firstChild);

    const { node: zoomNode, ancestors } = nodeAtPath(currentZoomPath);
    const totalSamples = FLAME_DATA.samples || 1;
    const zoomSamples = zoomNode.samples || 1;
    const rowH = 22;
    const width = 1160;
    const depth = ancestors.length + maxDepth(zoomNode);
    const height = Math.max(80, depth * rowH + 6);

    icicleSvg.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
    icicleSvg.style.height = height + 'px';

    if (zoomBar) {
      const pct = (100 * zoomSamples / totalSamples).toFixed(1);
      zoomBar.textContent = 'Zoom: ' + zoomNode.name + ' (' + pct + '% · ' + zoomSamples + ' samples)' + (currentZoomPath.length ? ' — click an ancestor row or Reset Zoom to zoom out' : ' — click any frame to zoom');
    }

    let matchSamples = 0;
    let matchCount = 0;

    function drawBox(n, x, y, w, pathCopy, isAncestor) {
      if (w < 1.2) return;
      const g = document.createElementNS(svgNS, 'g');
      const rect = document.createElementNS(svgNS, 'rect');
      rect.setAttribute('x', x.toFixed(2));
      rect.setAttribute('y', y.toFixed(2));
      rect.setAttribute('width', Math.max(1, w - 0.5).toFixed(2));
      rect.setAttribute('height', (rowH - 1).toFixed(2));
      rect.setAttribute('rx', '2');
      rect.setAttribute('fill', SCOPE_COLORS[n.scope] || SCOPE_COLORS.internal);

      const lowerName = (n.name || '').toLowerCase();
      const matched = currentQuery && lowerName.includes(currentQuery);
      let cls = 'ic-rect';
      if (isAncestor) cls += ' ic-dim';
      if (matched) {
        cls += ' ic-match';
        matchCount++;
        matchSamples += (n.self || 0);
      } else if (currentQuery) {
        cls += ' ic-dim';
      }
      rect.setAttribute('class', cls);

      rect.addEventListener('click', () => {
        currentZoomPath = pathCopy;
        renderIcicle();
      });
      rect.addEventListener('mousemove', (ev) => {
        if (!tooltip) return;
        const totPct = (100 * (n.samples || 0) / totalSamples).toFixed(2);
        const zoomPct = (100 * (n.samples || 0) / zoomSamples).toFixed(1);
        const selfPct = (100 * (n.self || 0) / totalSamples).toFixed(2);
        tooltip.hidden = false;
        tooltip.innerHTML = '';
        const titleEl = document.createElement('div');
        const codeEl = document.createElement('code');
        codeEl.textContent = n.name || '<unknown>';
        titleEl.appendChild(codeEl);
        const metaEl = document.createElement('div');
        metaEl.className = 'muted';
        metaEl.textContent = 'scope: ' + (n.scope || 'internal') + ' · incl: ' + totPct + '% (' + (n.samples || 0) + ') · self: ' + selfPct + '% · ' + zoomPct + '% of zoomed';
        tooltip.appendChild(titleEl);
        tooltip.appendChild(metaEl);
        tooltip.style.left = Math.min(window.innerWidth - 360, ev.clientX + 14) + 'px';
        tooltip.style.top = Math.min(window.innerHeight - 90, ev.clientY + 14) + 'px';
      });
      rect.addEventListener('mouseleave', () => {
        if (tooltip) tooltip.hidden = true;
      });
      g.appendChild(rect);

      if (w >= 36) {
        const text = document.createElementNS(svgNS, 'text');
        text.setAttribute('x', (x + 4).toFixed(2));
        text.setAttribute('y', (y + rowH - 7).toFixed(2));
        text.setAttribute('class', 'ic-label' + (matched || n.scope === 'user' ? ' ic-label-dark' : ''));
        const maxChars = Math.max(3, Math.floor((w - 8) / 6.8));
        const lbl = n.name || '';
        text.textContent = lbl.length > maxChars ? lbl.slice(0, maxChars - 1) + '…' : lbl;
        g.appendChild(text);
      }
      icicleSvg.appendChild(g);
    }

    ancestors.forEach((anc, i) => {
      drawBox(anc, 0, i * rowH, width, currentZoomPath.slice(0, i), true);
    });

    function drawSubtree(n, x, depthRow, w, pathSoFar) {
      drawBox(n, x, depthRow * rowH, w, pathSoFar, false);
      if (!n.children || !n.children.length || !n.samples) return;
      let cx = x;
      n.children.forEach((ch, idx) => {
        const cw = w * ((ch.samples || 0) / n.samples);
        drawSubtree(ch, cx, depthRow + 1, cw, pathSoFar.concat(idx));
        cx += cw;
      });
    }
    drawSubtree(zoomNode, 0, ancestors.length, width, currentZoomPath.slice());

    if (matchStats && currentQuery) {
      const mPct = (100 * matchSamples / totalSamples).toFixed(1);
      matchStats.textContent = matchCount + ' icicle frame(s) matched (self ' + mPct + '%)';
    }
  }

  if (resetZoomBtn) {
    resetZoomBtn.addEventListener('click', () => {
      currentZoomPath = [];
      renderIcicle();
    });
  }
  renderIcicle();

  // --- 2. Inverted Bottom-Up Sandwich Callers/Callees View ---
  const swList = document.getElementById('sandwichList');
  const swHeader = document.getElementById('sandwichHeader');
  const swCallers = document.getElementById('sandwichCallers');
  const swCallees = document.getElementById('sandwichCallees');

  function renderLinkTable(container, links, emptyMsg) {
    if (!container) return;
    container.innerHTML = '';
    if (!links || !links.length) {
      const p = document.createElement('p');
      p.className = 'muted';
      p.textContent = emptyMsg;
      container.appendChild(p);
      return;
    }
    const tbl = document.createElement('table');
    tbl.className = 'data-table';
    const thead = document.createElement('thead');
    thead.innerHTML = '<tr><th>Frame</th><th class="num">Samples</th><th class="num">Share</th></tr>';
    tbl.appendChild(thead);
    const tbody = document.createElement('tbody');
    links.forEach(lk => {
      const tr = document.createElement('tr');
      const tdName = document.createElement('td');
      const cd = document.createElement('code');
      cd.textContent = lk.name;
      tdName.appendChild(cd);
      const tdS = document.createElement('td');
      tdS.className = 'num';
      tdS.textContent = String(lk.samples);
      const tdP = document.createElement('td');
      tdP.className = 'num';
      tdP.textContent = (lk.pct || 0).toFixed(1) + '%';
      tr.appendChild(tdName);
      tr.appendChild(tdS);
      tr.appendChild(tdP);
      tr.style.cursor = 'pointer';
      tr.addEventListener('click', () => {
        const idx = (SANDWICH_DATA || []).findIndex(e => e.name === lk.name);
        if (idx >= 0) selectSandwich(idx);
      });
      tbody.appendChild(tr);
    });
    tbl.appendChild(tbody);
    container.appendChild(tbl);
  }

  function selectSandwich(idx) {
    if (!SANDWICH_DATA || !SANDWICH_DATA[idx]) return;
    const item = SANDWICH_DATA[idx];
    document.querySelectorAll('.sw-item').forEach((el, i) => {
      el.classList.toggle('active', i === idx);
    });
    if (swHeader) {
      swHeader.innerHTML = '';
      const cd = document.createElement('code');
      cd.textContent = item.name;
      const meta = document.createElement('span');
      meta.className = 'muted';
      meta.textContent = ' — incl ' + item.incl_pct.toFixed(1) + '% (' + item.incl + ') · self ' + item.self_pct.toFixed(1) + '% (' + item.self + ')';
      swHeader.appendChild(cd);
      swHeader.appendChild(meta);
    }
    renderLinkTable(swCallers, item.callers, 'No callers recorded (root entry point).');
    renderLinkTable(swCallees, item.callees, 'No callees recorded (leaf frame).');
  }

  if (swList && SANDWICH_DATA && SANDWICH_DATA.length > 0) {
    SANDWICH_DATA.forEach((item, idx) => {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'sw-item';
      btn.dataset.frame = (item.name || '').toLowerCase();
      const cd = document.createElement('code');
      cd.textContent = item.name;
      const pct = document.createElement('span');
      pct.className = 'muted';
      pct.textContent = item.incl_pct.toFixed(1) + '%';
      btn.appendChild(cd);
      btn.appendChild(pct);
      btn.addEventListener('click', () => selectSandwich(idx));
      swList.appendChild(btn);
    });
    selectSandwich(0);
  }

  // --- 3. Collapsible Flamegraph Tree ---
  const treeRoot = document.getElementById('flameTree');
  function renderNode(node, depth) {
    const wrap = document.createElement('div');
    wrap.className = 'ft-node';
    const hasChildren = node.children && node.children.length > 0;
    const row = document.createElement('div');
    row.className = 'ft-row';
    row.dataset.frame = (node.name || '').toLowerCase();
    row.dataset.pct = String(node.pct || 0);
    row.title = node.name + ' — ' + (node.pct || 0).toFixed(1) + '% (' + (node.samples || 0) + ' samples)';

    const bg = document.createElement('div');
    bg.className = 'ft-bg scope-' + (node.scope || 'internal');
    bg.style.width = Math.max(1, Math.min(100, node.pct || 0)).toFixed(1) + '%';
    row.appendChild(bg);

    const tog = document.createElement('span');
    tog.className = 'ft-toggle';
    tog.textContent = hasChildren ? '▾' : '·';
    row.appendChild(tog);

    const nm = document.createElement('code');
    nm.className = 'ft-name';
    nm.textContent = node.name || '<unknown>';
    row.appendChild(nm);

    const pct = document.createElement('span');
    pct.className = 'ft-pct';
    pct.textContent = (node.pct || 0).toFixed(1) + '% (' + (node.samples || 0) + ')';
    row.appendChild(pct);
    wrap.appendChild(row);

    if (hasChildren) {
      const chWrap = document.createElement('div');
      chWrap.className = 'ft-children';
      if (depth >= 4) {
        chWrap.classList.add('collapsed');
        tog.textContent = '▸';
      }
      node.children.forEach(c => chWrap.appendChild(renderNode(c, depth + 1)));
      row.addEventListener('click', () => {
        const isCol = chWrap.classList.toggle('collapsed');
        tog.textContent = isCol ? '▸' : '▾';
      });
      wrap.appendChild(chWrap);
    }
    return wrap;
  }

  if (treeRoot && FLAME_DATA && FLAME_DATA.samples > 0) {
    treeRoot.appendChild(renderNode(FLAME_DATA, 0));
  }

  const expandBtn = document.getElementById('expandAllBtn');
  const collapseBtn = document.getElementById('collapseAllBtn');
  if (expandBtn) {
    expandBtn.addEventListener('click', () => {
      document.querySelectorAll('.ft-children').forEach(el => el.classList.remove('collapsed'));
      document.querySelectorAll('.ft-toggle').forEach(el => { if (el.textContent === '▸') el.textContent = '▾'; });
    });
  }
  if (collapseBtn) {
    collapseBtn.addEventListener('click', () => {
      document.querySelectorAll('.ft-children').forEach(el => el.classList.add('collapsed'));
      document.querySelectorAll('.ft-toggle').forEach(el => { if (el.textContent === '▾') el.textContent = '▸'; });
    });
  }

  if (searchInput) {
    searchInput.addEventListener('input', () => {
      currentQuery = searchInput.value.trim().toLowerCase();
      renderIcicle();
      let hits = 0;
      document.querySelectorAll('.ft-row, .bar-row, .sw-item').forEach(el => {
        const txt = el.dataset.frame || '';
        el.classList.remove('match', 'dim');
        if (!currentQuery) return;
        if (txt.includes(currentQuery)) {
          el.classList.add('match');
          hits++;
        } else {
          el.classList.add('dim');
        }
      });
      if (matchStats && !currentQuery) {
        matchStats.textContent = '';
      } else if (matchStats && !icicleSvg) {
        matchStats.textContent = hits + ' matching frame(s)';
      }
    });
  }
})();
`
