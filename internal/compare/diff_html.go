package compare

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/report"
)

// diffFlameNode represents a node in the Brendan Gregg red-blue differential flamegraph tree.
type diffFlameNode struct {
	Name        string           `json:"name"`
	Scope       string           `json:"scope"`
	BaseSamples int64            `json:"base_samples"`
	CandSamples int64            `json:"cand_samples"`
	BasePct     float64          `json:"base_pct"`
	CandPct     float64          `json:"cand_pct"`
	DeltaPctPts float64          `json:"delta_pct_pts"` // CandPct - BasePct (+ => red regression, - => blue improvement)
	WidthPct    float64          `json:"width_pct"`     // layout weight >= sum(children.WidthPct)
	Children    []*diffFlameNode `json:"children,omitempty"`
}

type diffFlamePayload struct {
	Root        *diffFlameNode `json:"root"`
	BaseSamples int64          `json:"base_samples"`
	CandSamples int64          `json:"cand_samples"`
	MaxAbsDelta float64        `json:"max_abs_delta"`
}

// FormatDiffHTML renders a zero-dependency, standalone single-file HTML comparison report featuring:
//   - Metric summary table with p-values, 95% confidence intervals, and deterministic/noisy badges
//   - Interactive zoomable SVG Brendan Gregg Red-Blue Differential Flamegraph
//   - Hotspot & call-graph dominator shifts
//   - Exact function & primop call-count deltas and anomaly changes
func FormatDiffHTML(base, cand *profile.ProfileResult, res *Result) string {
	if res == nil && base != nil && cand != nil {
		res = Compare(base, cand, Thresholds{})
	}
	if res == nil {
		return report.RenderPage(report.HTMLPage{
			Title:    "nixperf Differential Report",
			NoScript: true,
			Sections: []report.HTMLSection{
				{Title: "No comparison data", BodyHTML: "<p class=\"muted\">No baseline or candidate profile data was provided.</p>"},
			},
		})
	}

	verdictTone := ""
	switch res.Verdict {
	case "IMPROVED":
		verdictTone = "accent"
	case "REGRESSED":
		verdictTone = "bad"
	}
	badges := []report.HTMLBadge{{Text: res.Verdict, Tone: verdictTone}}
	if res.HasMultiRunStats {
		badges = append(badges, report.HTMLBadge{Text: "Multi-Run Statistical Analysis", Tone: "info"})
	}

	var meta strings.Builder
	meta.WriteString("<div class=\"meta\">")
	if base != nil {
		bEval := base.Evaluator
		if bEval == "" {
			bEval = "nix"
		}
		fmt.Fprintf(&meta, "<span><strong>Baseline:</strong> <code>%s</code> (%s)</span>",
			report.EscapeHTML(bEval), report.EscapeHTML(base.NixVersion))
	}
	if cand != nil {
		cEval := cand.Evaluator
		if cEval == "" {
			cEval = "nix"
		}
		fmt.Fprintf(&meta, "<span><strong>Candidate:</strong> <code>%s</code> (%s)</span>",
			report.EscapeHTML(cEval), report.EscapeHTML(cand.NixVersion))
	}
	meta.WriteString("</div>\n")
	if base != nil && len(base.Command) > 0 {
		fmt.Fprintf(&meta, "<div class=\"cmd\"><strong>Base:</strong> <code>%s</code></div>\n",
			report.EscapeHTML(strings.Join(base.Command, " ")))
	}
	if cand != nil && len(cand.Command) > 0 {
		fmt.Fprintf(&meta, "<div class=\"cmd\"><strong>Cand:</strong> <code>%s</code></div>\n",
			report.EscapeHTML(strings.Join(cand.Command, " ")))
	}

	// Headline KPI cards
	var kpis []report.HTMLKPI
	for _, want := range []string{"Wall Time", "Eval CPU Time", "Peak RSS", "GC Total Allocated", "Thunks Created"} {
		if m, ok := findMetric(res.Metrics, want); ok {
			kpis = append(kpis, metricToKPI(m))
		}
	}

	var sections []report.HTMLSection

	// Regression gate failures banner
	if res.GateFailed && len(res.GateFailures) > 0 {
		var gb strings.Builder
		gb.WriteString("<ul class=\"gate-list\">\n")
		for _, f := range res.GateFailures {
			fmt.Fprintf(&gb, "<li><strong>FAIL:</strong> %s</li>\n", report.EscapeHTML(f))
		}
		gb.WriteString("</ul>\n")
		sections = append(sections, report.HTMLSection{
			ID:       "gate-failures",
			Title:    "Regression Gate Failures",
			Tone:     "bad",
			BodyHTML: gb.String(),
		})
	}

	// 1. Metric Summary Table
	var mb strings.Builder
	mb.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	mb.WriteString("<th>Metric</th><th>Kind</th><th class=\"num\">Baseline</th><th class=\"num\">Candidate</th><th class=\"num\">Delta</th><th class=\"num\">Change</th><th>Confidence / Stats</th>")
	mb.WriteString("</tr></thead>\n<tbody>\n")
	for _, m := range res.Metrics {
		kindBadge := "<span class=\"pill pill-noisy\">noisy</span>"
		if m.Deterministic {
			kindBadge = "<span class=\"pill pill-det\">deterministic</span>"
		}
		deltaClass := deltaToneClass(m)
		sign := ""
		if m.Delta > 0 {
			sign = "+"
		}
		confText := formatMetricConfidence(m)
		if m.Stats != nil {
			confText = m.Stats.FormatBenchstat() + " · " + confText
		}
		fmt.Fprintf(&mb, "<tr><td><strong>%s</strong></td><td>%s</td><td class=\"num\">%s</td><td class=\"num\">%s</td><td class=\"num %s\">%s%s</td><td class=\"num %s\"><strong>%s%.1f%%</strong></td><td class=\"conf-cell\">%s</td></tr>\n",
			report.EscapeHTML(m.Name),
			kindBadge,
			report.EscapeHTML(formatMetricValue(m.Before, m.Unit)),
			report.EscapeHTML(formatMetricValue(m.After, m.Unit)),
			deltaClass, sign, report.EscapeHTML(formatMetricValue(m.Delta, m.Unit)),
			deltaClass, sign, m.DeltaPct,
			report.EscapeHTML(confText),
		)
	}
	mb.WriteString("</tbody>\n</table></div>\n")
	sections = append(sections, report.HTMLSection{
		ID:       "metrics",
		Title:    "Metric Deltas & Statistical Confidence",
		Subtitle: "Deterministic counters have 0% measurement noise; noisy metrics require p < 0.05 & 95% CI excluding 0",
		BodyHTML: mb.String(),
	})

	// 2. Interactive Red-Blue Differential Flamegraph
	var baseFG, candFG *profile.FlamegraphSummary
	if base != nil {
		baseFG = base.Flamegraph
	}
	if cand != nil {
		candFG = cand.Flamegraph
	}
	payload := buildDiffFlamePayload(baseFG, candFG)

	var fgb strings.Builder
	if len(payload.Root.Children) == 0 {
		fgb.WriteString("<p class=\"muted\">No flamegraph stack samples available in baseline or candidate profiles.</p>\n")
	} else {
		fgb.WriteString("<div class=\"fg-controls\">\n")
		fgb.WriteString("<div class=\"fg-left\">\n")
		fgb.WriteString("<input id=\"fgSearch\" type=\"search\" placeholder=\"Search / highlight frame...\" aria-label=\"Search flamegraph frames\">\n")
		fgb.WriteString("<span id=\"fgMatchInfo\" class=\"muted\"></span>\n")
		fgb.WriteString("</div>\n")
		fgb.WriteString("<div class=\"fg-right\">\n")
		fgb.WriteString("<button id=\"fgResetBtn\" class=\"btn btn-sm\" type=\"button\">Reset Zoom</button>\n")
		fgb.WriteString("<button id=\"fgLayoutBtn\" class=\"btn btn-sm\" type=\"button\">Icicle View</button>\n")
		fgb.WriteString("</div>\n")
		fgb.WriteString("</div>\n")

		fgb.WriteString("<div class=\"fg-legend\">\n")
		fgb.WriteString("<span class=\"legend-blue\">Faster (-pp / Blue)</span>\n")
		fgb.WriteString("<div class=\"legend-gradient\"></div>\n")
		fgb.WriteString("<span class=\"legend-red\">Slower (+pp / Red)</span>\n")
		fgb.WriteString("<span id=\"fgBreadcrumb\" class=\"muted fg-crumb\">Click any frame to zoom · Esc to reset</span>\n")
		fgb.WriteString("</div>\n")

		fgb.WriteString("<div id=\"diffFlameWrap\" class=\"flame-wrap\"><svg id=\"diffFlameSvg\" role=\"img\" aria-label=\"Red-Blue Differential Flamegraph\"></svg></div>\n")
		fgb.WriteString("<div id=\"fgTooltip\" class=\"fg-tooltip\" hidden></div>\n")
	}
	sections = append(sections, report.HTMLSection{
		ID:       "diff-flamegraph",
		Title:    "Red-Blue Differential Flamegraph",
		Subtitle: fmt.Sprintf("Baseline: %d samples · Candidate: %d samples · Red = regression (+pp), Blue = improvement (-pp)", payload.BaseSamples, payload.CandSamples),
		BodyHTML: fgb.String(),
	})

	// 3. Hotspot Shifts & Dominator Shifts
	if len(res.HotspotChanges) > 0 {
		var hb strings.Builder
		writeHotspotShiftTable(&hb, res.HotspotChanges, "Function")
		sections = append(sections, report.HTMLSection{
			ID:       "hotspot-shifts",
			Title:    "Hotspot Shifts (Inclusive Sample Share)",
			Subtitle: "Top frames with >= 2.0 pp shift",
			BodyHTML: hb.String(),
		})
	}
	if len(res.DominatorChanges) > 0 {
		var db strings.Builder
		writeHotspotShiftTable(&db, res.DominatorChanges, "Choke-Point Frame")
		sections = append(sections, report.HTMLSection{
			ID:       "dominator-shifts",
			Title:    "Call-Graph Dominator Shifts (Retained Subtree Share)",
			Subtitle: "Choke-point shifts between baseline and candidate",
			BodyHTML: db.String(),
		})
	}

	// 4. Exact Function & PrimOp Call-Count Deltas
	if len(res.FunctionDeltas) > 0 {
		var fb strings.Builder
		writeCountDeltaTable(&fb, res.FunctionDeltas, "Function", "")
		sections = append(sections, report.HTMLSection{
			ID:        "func-deltas",
			Title:     "Exact Function Call-Count Deltas",
			Badge:     "deterministic",
			BadgeTone: "info",
			BodyHTML:  fb.String(),
		})
	}
	if len(res.PrimOpDeltas) > 0 {
		var pb strings.Builder
		writeCountDeltaTable(&pb, res.PrimOpDeltas, "PrimOp", "builtins.")
		sections = append(sections, report.HTMLSection{
			ID:        "primop-deltas",
			Title:     "Exact PrimOp Call-Count Deltas",
			Badge:     "deterministic",
			BadgeTone: "info",
			BodyHTML:  pb.String(),
		})
	}

	// 5. Anomaly Changes
	if len(res.ResolvedAnomalies) > 0 || len(res.NewAnomalies) > 0 {
		var ab strings.Builder
		ab.WriteString("<ul class=\"anom-list\">\n")
		for _, a := range res.ResolvedAnomalies {
			fmt.Fprintf(&ab, "<li class=\"anom-resolved\"><span class=\"pill pill-improved\">RESOLVED</span> %s</li>\n", report.EscapeHTML(a))
		}
		for _, a := range res.NewAnomalies {
			fmt.Fprintf(&ab, "<li class=\"anom-new\"><span class=\"pill pill-regressed\">NEW</span> %s</li>\n", report.EscapeHTML(a))
		}
		ab.WriteString("</ul>\n")
		sections = append(sections, report.HTMLSection{
			ID:       "anomaly-changes",
			Title:    "Anomaly Changes",
			BodyHTML: ab.String(),
		})
	}

	payloadJSON, err := report.SafeJSONForScript(payload)
	if err != nil {
		payloadJSON = "{}"
	}
	var js strings.Builder
	js.WriteString("const DIFF_FLAME = ")
	js.WriteString(payloadJSON)
	js.WriteString(";\n")
	js.WriteString(diffHTMLJS)

	return report.RenderPage(report.HTMLPage{
		Title:    fmt.Sprintf("nixperf Differential Comparison — %s", res.Verdict),
		Badges:   badges,
		MetaHTML: meta.String(),
		KPIs:     kpis,
		Sections: sections,
		ExtraCSS: diffHTMLCSS,
		ExtraJS:  js.String(),
		Footer:   "Generated by nixperf · Standalone Red-Blue Differential Flamegraph Report (zero external dependencies)",
	})
}

func buildDiffFlamePayload(baseFG, candFG *profile.FlamegraphSummary) diffFlamePayload {
	root := &diffFlameNode{
		Name:    "all (<root>)",
		Scope:   "internal",
		BasePct: 100.0,
		CandPct: 100.0,
	}
	var baseTotal, candTotal int64
	if baseFG != nil {
		baseTotal = baseFG.TotalSamples
		root.BaseSamples = baseTotal
	}
	if candFG != nil {
		candTotal = candFG.TotalSamples
		root.CandSamples = candTotal
	}

	scopeByDisplay := make(map[string]string)
	collectScopes := func(fg *profile.FlamegraphSummary) {
		if fg == nil {
			return
		}
		for _, h := range fg.TopInclusive {
			scopeByDisplay[h.Display] = h.Scope
		}
		for _, h := range fg.UserHotspots {
			scopeByDisplay[h.Display] = h.Scope
		}
		for _, h := range fg.TopSelf {
			scopeByDisplay[h.Display] = h.Scope
		}
		for _, d := range fg.Dominators {
			scopeByDisplay[d.Display] = d.Scope
		}
	}
	collectScopes(baseFG)
	collectScopes(candFG)

	hasPaths := (baseFG != nil && len(baseFG.TopCallPaths) > 0) || (candFG != nil && len(candFG.TopCallPaths) > 0)
	if hasPaths {
		insertPath := func(path string, samples int64, pct float64, isCand bool) {
			parts := strings.Split(path, " -> ")
			cur := root
			for _, rawPart := range parts {
				part := strings.TrimSpace(rawPart)
				if part == "" {
					continue
				}
				baseName := strings.Split(part, " [x")[0]
				sc := scopeByDisplay[baseName]
				if sc == "" {
					sc = inferDiffScope(baseName)
				}
				var child *diffFlameNode
				for _, ch := range cur.Children {
					if ch.Name == part {
						child = ch
						break
					}
				}
				if child == nil {
					child = &diffFlameNode{Name: part, Scope: sc}
					cur.Children = append(cur.Children, child)
				}
				if isCand {
					child.CandSamples += samples
					child.CandPct += pct
				} else {
					child.BaseSamples += samples
					child.BasePct += pct
				}
				cur = child
			}
		}
		if baseFG != nil {
			for _, cp := range baseFG.TopCallPaths {
				insertPath(cp.Path, cp.Samples, cp.Pct, false)
			}
		}
		if candFG != nil {
			for _, cp := range candFG.TopCallPaths {
				insertPath(cp.Path, cp.Samples, cp.Pct, true)
			}
		}
	} else {
		nodes := make(map[string]*diffFlameNode)
		getNode := func(name, scope string) *diffFlameNode {
			n, ok := nodes[name]
			if !ok {
				if scope == "" {
					scope = inferDiffScope(name)
				}
				n = &diffFlameNode{Name: name, Scope: scope}
				nodes[name] = n
				root.Children = append(root.Children, n)
			}
			return n
		}
		hasIncl := (baseFG != nil && len(baseFG.TopInclusive) > 0) || (candFG != nil && len(candFG.TopInclusive) > 0)
		if hasIncl {
			if baseFG != nil {
				for _, h := range baseFG.TopInclusive {
					n := getNode(h.Display, h.Scope)
					n.BaseSamples += h.InclSamples
					n.BasePct += h.InclPct
				}
			}
			if candFG != nil {
				for _, h := range candFG.TopInclusive {
					n := getNode(h.Display, h.Scope)
					n.CandSamples += h.InclSamples
					n.CandPct += h.InclPct
				}
			}
		} else {
			if baseFG != nil {
				for _, d := range baseFG.Dominators {
					n := getNode(d.Display, d.Scope)
					n.BaseSamples += int64(math.Round(d.RetainedPct / 100.0 * float64(baseFG.TotalSamples)))
					n.BasePct += d.RetainedPct
				}
			}
			if candFG != nil {
				for _, d := range candFG.Dominators {
					n := getNode(d.Display, d.Scope)
					n.CandSamples += int64(math.Round(d.RetainedPct / 100.0 * float64(candFG.TotalSamples)))
					n.CandPct += d.RetainedPct
				}
			}
		}
	}

	maxAbsDelta := 20.0
	var finalize func(n *diffFlameNode, isRoot bool) float64
	finalize = func(n *diffFlameNode, isRoot bool) float64 {
		n.DeltaPctPts = n.CandPct - n.BasePct
		if !isRoot {
			if ad := math.Abs(n.DeltaPctPts); ad > maxAbsDelta {
				maxAbsDelta = ad
			}
		}
		childSum := 0.0
		for _, ch := range n.Children {
			childSum += finalize(ch, false)
		}
		selfW := math.Max(n.BasePct, n.CandPct)
		if isRoot {
			n.BasePct = 100.0
			n.CandPct = 100.0
			n.DeltaPctPts = 0.0
			selfW = 100.0
		}
		n.WidthPct = math.Max(selfW, childSum)
		if n.WidthPct <= 0 {
			n.WidthPct = 0.1
		}
		sort.Slice(n.Children, func(i, j int) bool {
			if n.Children[i].WidthPct != n.Children[j].WidthPct {
				return n.Children[i].WidthPct > n.Children[j].WidthPct
			}
			ai, aj := math.Abs(n.Children[i].DeltaPctPts), math.Abs(n.Children[j].DeltaPctPts)
			if ai != aj {
				return ai > aj
			}
			return n.Children[i].Name < n.Children[j].Name
		})
		return n.WidthPct
	}
	finalize(root, true)

	return diffFlamePayload{
		Root:        root,
		BaseSamples: baseTotal,
		CandSamples: candTotal,
		MaxAbsDelta: maxAbsDelta,
	}
}

func inferDiffScope(name string) string {
	switch {
	case strings.Contains(name, "<nixpkgs>") || strings.Contains(name, "/nix/store/"):
		return "store"
	case strings.Contains(name, "<expr>") || strings.HasPrefix(name, "«string»"):
		return "expr"
	case strings.HasPrefix(name, "builtins.") || strings.HasPrefix(name, "<"):
		return "internal"
	default:
		return "user"
	}
}

func findMetric(metrics []MetricDelta, name string) (MetricDelta, bool) {
	for _, m := range metrics {
		if m.Name == name {
			return m, true
		}
	}
	return MetricDelta{}, false
}

func formatMetricValue(v float64, unit string) string {
	if unit == "count" {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.2f %s", v, unit)
}

func deltaToneClass(m MetricDelta) string {
	if m.Stats != nil && !m.Deterministic {
		if !m.Stats.Significant {
			return "tone-muted"
		}
		if m.DeltaPct <= -1.0 {
			return "tone-blue"
		}
		if m.DeltaPct >= 1.0 {
			return "tone-red"
		}
		return "tone-muted"
	}
	if m.DeltaPct <= -5.0 {
		return "tone-blue"
	}
	if m.DeltaPct >= 5.0 {
		return "tone-red"
	}
	return "tone-muted"
}

func metricToKPI(m MetricDelta) report.HTMLKPI {
	tone := ""
	switch deltaToneClass(m) {
	case "tone-blue":
		tone = "accent"
	case "tone-red":
		tone = "bad"
	}
	sign := ""
	if m.DeltaPct > 0 {
		sign = "+"
	}
	sub := fmt.Sprintf("%s -> %s", formatMetricValue(m.Before, m.Unit), formatMetricValue(m.After, m.Unit))
	if m.Stats != nil {
		sub = m.Stats.FormatBenchstat()
	} else if m.Deterministic {
		sub += " · deterministic"
	}
	return report.HTMLKPI{
		Label: m.Name,
		Value: fmt.Sprintf("%s%.1f%%", sign, m.DeltaPct),
		Sub:   sub,
		Tone:  tone,
	}
}

func writeHotspotShiftTable(b *strings.Builder, changes []HotspotDelta, colName string) {
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	fmt.Fprintf(b, "<th>%s</th><th class=\"num\">Before</th><th class=\"num\">After</th><th class=\"num\">Shift</th>", report.EscapeHTML(colName))
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, h := range changes {
		cls := "tone-muted"
		if h.DeltaPctPts > 0 {
			cls = "tone-red"
		} else if h.DeltaPctPts < 0 {
			cls = "tone-blue"
		}
		fmt.Fprintf(b, "<tr><td><code>%s</code></td><td class=\"num\">%.1f%%</td><td class=\"num\">%.1f%%</td><td class=\"num %s\"><strong>%+.1f pp</strong></td></tr>\n",
			report.EscapeHTML(h.Display), h.BeforePct, h.AfterPct, cls, h.DeltaPctPts)
	}
	b.WriteString("</tbody>\n</table></div>\n")
}

func writeCountDeltaTable(b *strings.Builder, deltas []CountDelta, colName, prefix string) {
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	fmt.Fprintf(b, "<th>%s</th><th class=\"num\">Before</th><th class=\"num\">After</th><th class=\"num\">Delta</th><th class=\"num\">Change</th>", report.EscapeHTML(colName))
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, d := range deltas {
		cls := "tone-muted"
		if d.Delta > 0 {
			cls = "tone-red"
		} else if d.Delta < 0 {
			cls = "tone-blue"
		}
		fmt.Fprintf(b, "<tr><td><code>%s%s</code></td><td class=\"num\">%d</td><td class=\"num\">%d</td><td class=\"num %s\">%+d</td><td class=\"num %s\"><strong>%+.1f%%</strong></td></tr>\n",
			report.EscapeHTML(prefix), report.EscapeHTML(d.Name), d.Before, d.After, cls, d.Delta, cls, d.DeltaPct)
	}
	b.WriteString("</tbody>\n</table></div>\n")
}

const diffHTMLCSS = `
:root {
  --frame-stroke: rgba(255, 255, 255, 0.16);
  --frame-text: #f8fafc;
}
@media (prefers-color-scheme: light) {
  :root:not([data-theme="dark"]) {
    --frame-stroke: rgba(15, 23, 42, 0.2);
    --frame-text: #0f172a;
  }
}
:root[data-theme="light"] {
  --frame-stroke: rgba(15, 23, 42, 0.2);
  --frame-text: #0f172a;
}
.pill {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 6px;
  font-size: 0.74rem;
  font-weight: 600;
}
.pill-det { background: var(--info-bg); color: var(--info); }
.pill-noisy { background: var(--warn-bg); color: var(--warn); }
.pill-improved { background: var(--accent-bg); color: var(--accent); }
.pill-regressed { background: var(--bad-bg); color: var(--bad); }
.tone-red { color: var(--bad); }
.tone-blue { color: var(--accent); }
.tone-muted { color: var(--muted); }
.conf-cell { font-size: 0.82rem; color: var(--muted); }
.fg-controls {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 10px;
}
.fg-left, .fg-right { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
#fgSearch {
  padding: 5px 10px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: var(--surface-2);
  color: var(--text);
  min-width: 240px;
  font-size: 0.84rem;
}
.fg-legend {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-bottom: 10px;
  font-size: 0.8rem;
}
.legend-blue { color: var(--accent); font-weight: 600; }
.legend-red { color: var(--bad); font-weight: 600; }
.legend-gradient {
  width: 180px;
  height: 12px;
  border-radius: 6px;
  border: 1px solid var(--border);
  background: linear-gradient(90deg, rgb(40,115,255) 0%, rgb(170,205,255) 30%, rgb(236,236,236) 50%, rgb(255,180,175) 70%, rgb(245,55,45) 100%);
}
.fg-crumb { margin-left: auto; }
.flame-wrap {
  width: 100%;
  overflow-x: auto;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--surface-2);
  padding: 8px;
}
#diffFlameSvg { display: block; width: 100%; user-select: none; }
.flame-frame { cursor: pointer; }
.flame-frame rect { stroke: var(--frame-stroke); stroke-width: 0.8; transition: opacity 0.1s ease; }
.flame-frame:hover rect { stroke: var(--text); stroke-width: 1.4; }
.flame-frame.dimmed rect { opacity: 0.42; }
.flame-frame.matched rect { stroke: #a855f7; stroke-width: 2; }
.flame-label {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11px;
  fill: var(--frame-text);
  pointer-events: none;
}
.fg-tooltip {
  position: fixed;
  z-index: 9999;
  pointer-events: none;
  background: var(--surface);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 8px 10px;
  font-size: 0.8rem;
  box-shadow: var(--shadow);
  max-width: 440px;
  word-break: break-word;
}
.fg-tooltip .tt-name { font-family: ui-monospace, monospace; font-weight: 700; margin-bottom: 4px; }
.fg-tooltip .tt-row { display: flex; justify-content: space-between; gap: 14px; }
.gate-list, .anom-list { margin: 0; padding-left: 18px; }
.anom-list { list-style: none; padding-left: 0; display: grid; gap: 6px; }
`

const diffHTMLJS = `
(function() {
  const rootEl = document.documentElement;
  const svg = document.getElementById('diffFlameSvg');
  if (!svg || !DIFF_FLAME || !DIFF_FLAME.root || !DIFF_FLAME.root.children || DIFF_FLAME.root.children.length === 0) {
    return;
  }

  const tooltip = document.getElementById('fgTooltip');
  const searchInput = document.getElementById('fgSearch');
  const matchInfo = document.getElementById('fgMatchInfo');
  const resetBtn = document.getElementById('fgResetBtn');
  const layoutBtn = document.getElementById('fgLayoutBtn');
  const crumbEl = document.getElementById('fgBreadcrumb');

  let zoomNode = DIFF_FLAME.root;
  let zoomPath = [DIFF_FLAME.root];
  let icicleMode = false;
  let searchQuery = '';

  const ROW_H = 22;
  const ROW_GAP = 1;
  const PAD = 6;

  function isDarkTheme() {
    const explicit = rootEl.getAttribute('data-theme');
    if (explicit === 'dark') return true;
    if (explicit === 'light') return false;
    return !(window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches);
  }

  function maxDepth(node) {
    if (!node || !node.children || node.children.length === 0) return 1;
    let d = 0;
    for (let i = 0; i < node.children.length; i++) {
      const cd = maxDepth(node.children[i]);
      if (cd > d) d = cd;
    }
    return 1 + d;
  }

  function diffColor(deltaPctPts) {
    const isDark = isDarkTheme();
    const scale = Math.max(20.0, DIFF_FLAME.max_abs_delta || 30.0);
    if (Math.abs(deltaPctPts) < 0.05) {
      return isDark ? 'rgb(52, 58, 66)' : 'rgb(236, 238, 242)';
    }
    const t = Math.min(1.0, Math.abs(deltaPctPts) / scale);
    if (deltaPctPts > 0) {
      if (isDark) {
        const r = Math.round(95 + 140 * t);
        const g = Math.round(52 - 18 * t);
        const b = Math.round(52 - 18 * t);
        return 'rgb(' + r + ',' + g + ',' + b + ')';
      }
      const g = Math.round(236 - 132 * t);
      const b = Math.round(236 - 138 * t);
      return 'rgb(255,' + g + ',' + b + ')';
    }
    if (isDark) {
      const r = Math.round(45 - 18 * t);
      const g = Math.round(78 + 46 * t);
      const b = Math.round(115 + 120 * t);
      return 'rgb(' + r + ',' + g + ',' + b + ')';
    }
    const r = Math.round(236 - 136 * t);
    const g = Math.round(236 - 78 * t);
    return 'rgb(' + r + ',' + g + ',255)';
  }

  function findPath(cur, target, acc) {
    acc.push(cur);
    if (cur === target) return true;
    if (cur.children) {
      for (let i = 0; i < cur.children.length; i++) {
        if (findPath(cur.children[i], target, acc)) return true;
      }
    }
    acc.pop();
    return false;
  }

  function showTooltip(ev, node) {
    if (!tooltip) return;
    const sign = node.delta_pct_pts > 0 ? '+' : '';
    const verdict = node.delta_pct_pts > 0.05 ? 'REGRESSION' : (node.delta_pct_pts < -0.05 ? 'IMPROVEMENT' : 'UNCHANGED');
    const toneCls = node.delta_pct_pts > 0.05 ? 'tone-red' : (node.delta_pct_pts < -0.05 ? 'tone-blue' : 'tone-muted');
    tooltip.innerHTML = '';
    const nameDiv = document.createElement('div');
    nameDiv.className = 'tt-name';
    nameDiv.textContent = node.name;
    tooltip.appendChild(nameDiv);

    const rows = [
      ['Scope', node.scope || 'unknown', ''],
      ['Before', node.base_pct.toFixed(1) + '% (' + node.base_samples + ' samples)', ''],
      ['After', node.cand_pct.toFixed(1) + '% (' + node.cand_samples + ' samples)', ''],
      ['Delta', sign + node.delta_pct_pts.toFixed(1) + ' pp (' + verdict + ')', toneCls]
    ];
    for (let i = 0; i < rows.length; i++) {
      const r = document.createElement('div');
      r.className = 'tt-row';
      const k = document.createElement('span');
      k.className = 'muted';
      k.textContent = rows[i][0];
      const v = document.createElement('span');
      if (rows[i][2]) v.className = rows[i][2];
      v.textContent = rows[i][1];
      r.appendChild(k);
      r.appendChild(v);
      tooltip.appendChild(r);
    }
    tooltip.hidden = false;
    moveTooltip(ev);
  }

  function moveTooltip(ev) {
    if (!tooltip || tooltip.hidden) return;
    const x = Math.min(window.innerWidth - tooltip.offsetWidth - 14, ev.clientX + 14);
    const y = Math.min(window.innerHeight - tooltip.offsetHeight - 14, ev.clientY + 14);
    tooltip.style.left = Math.max(8, x) + 'px';
    tooltip.style.top = Math.max(8, y) + 'px';
  }

  function hideTooltip() {
    if (tooltip) tooltip.hidden = true;
  }

  function renderFlame() {
    const wrap = document.getElementById('diffFlameWrap');
    const width = Math.max(680, (wrap ? wrap.clientWidth - 18 : 1000));
    const totalLevels = (zoomPath.length - 1) + maxDepth(zoomNode);
    const height = totalLevels * (ROW_H + ROW_GAP) + PAD * 2;
    const NS = 'http://www.w3.org/2000/svg';

    svg.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
    svg.setAttribute('width', String(width));
    svg.setAttribute('height', String(height));
    while (svg.firstChild) svg.removeChild(svg.firstChild);

    const q = searchQuery.trim().toLowerCase();
    let matchedCount = 0;
    let matchedDelta = 0;

    function rowY(level) {
      if (icicleMode) {
        return PAD + level * (ROW_H + ROW_GAP);
      }
      return height - PAD - (level + 1) * (ROW_H + ROW_GAP);
    }

    function drawFrame(node, x, w, level, dimmed) {
      if (w < 1.5) return;
      const g = document.createElementNS(NS, 'g');
      let cls = 'flame-frame';
      if (dimmed) cls += ' dimmed';
      const isMatch = q !== '' && node.name.toLowerCase().indexOf(q) !== -1;
      if (isMatch) {
        cls += ' matched';
        matchedCount++;
        matchedDelta += node.delta_pct_pts;
      }
      g.setAttribute('class', cls);

      const y = rowY(level);
      const rect = document.createElementNS(NS, 'rect');
      rect.setAttribute('x', x.toFixed(2));
      rect.setAttribute('y', y.toFixed(2));
      rect.setAttribute('width', Math.max(1, w - 0.8).toFixed(2));
      rect.setAttribute('height', String(ROW_H));
      rect.setAttribute('rx', '2');
      rect.setAttribute('fill', diffColor(node.delta_pct_pts));
      g.appendChild(rect);

      if (w >= 40) {
        const sign = node.delta_pct_pts > 0 ? '+' : '';
        const fullLabel = node.name + ' (' + sign + node.delta_pct_pts.toFixed(1) + ' pp)';
        const maxChars = Math.max(3, Math.floor((w - 8) / 6.7));
        const label = fullLabel.length > maxChars ? fullLabel.slice(0, maxChars - 1) + '…' : fullLabel;
        const txt = document.createElementNS(NS, 'text');
        txt.setAttribute('class', 'flame-label');
        txt.setAttribute('x', (x + 4).toFixed(2));
        txt.setAttribute('y', (y + 14.5).toFixed(2));
        txt.textContent = label;
        g.appendChild(txt);
      }

      g.addEventListener('mouseenter', function(ev) { showTooltip(ev, node); });
      g.addEventListener('mousemove', moveTooltip);
      g.addEventListener('mouseleave', hideTooltip);
      g.addEventListener('click', function() {
        const p = [];
        if (findPath(DIFF_FLAME.root, node, p)) {
          zoomNode = node;
          zoomPath = p;
          hideTooltip();
          renderFlame();
        }
      });

      svg.appendChild(g);
    }

    for (let i = 0; i < zoomPath.length - 1; i++) {
      drawFrame(zoomPath[i], 0, width, i, true);
    }

    function drawSubtree(node, x, w, level) {
      drawFrame(node, x, w, level, false);
      if (!node.children || node.children.length === 0) return;
      const denom = node.width_pct > 0 ? node.width_pct : 1;
      let cursor = x;
      for (let i = 0; i < node.children.length; i++) {
        const ch = node.children[i];
        const cw = w * (ch.width_pct / denom);
        drawSubtree(ch, cursor, cw, level + 1);
        cursor += cw;
      }
    }
    drawSubtree(zoomNode, 0, width, zoomPath.length - 1);

    if (crumbEl) {
      if (zoomNode === DIFF_FLAME.root) {
        crumbEl.textContent = 'Click any frame to zoom · Esc to reset';
      } else {
        const sign = zoomNode.delta_pct_pts > 0 ? '+' : '';
        crumbEl.textContent = 'Zoomed: ' + zoomNode.name + ' (' + zoomNode.base_pct.toFixed(1) + '% -> ' + zoomNode.cand_pct.toFixed(1) + '%, ' + sign + zoomNode.delta_pct_pts.toFixed(1) + ' pp)';
      }
    }
    if (matchInfo) {
      if (q === '') {
        matchInfo.textContent = '';
      } else {
        const sign = matchedDelta > 0 ? '+' : '';
        matchInfo.textContent = matchedCount + ' frame(s) matched (sum ' + sign + matchedDelta.toFixed(1) + ' pp)';
      }
    }
  }

  document.addEventListener('nixperf:themechange', renderFlame);
  if (searchInput) {
    searchInput.addEventListener('input', function() {
      searchQuery = searchInput.value || '';
      renderFlame();
    });
  }
  if (resetBtn) {
    resetBtn.addEventListener('click', function() {
      zoomNode = DIFF_FLAME.root;
      zoomPath = [DIFF_FLAME.root];
      renderFlame();
    });
  }
  if (layoutBtn) {
    layoutBtn.addEventListener('click', function() {
      icicleMode = !icicleMode;
      layoutBtn.textContent = icicleMode ? 'Flamegraph View' : 'Icicle View';
      renderFlame();
    });
  }
  document.addEventListener('keydown', function(ev) {
    if (ev.key === 'Escape' && zoomNode !== DIFF_FLAME.root) {
      zoomNode = DIFF_FLAME.root;
      zoomPath = [DIFF_FLAME.root];
      renderFlame();
    }
  });
  window.addEventListener('resize', renderFlame);
  renderFlame();
})();
`
