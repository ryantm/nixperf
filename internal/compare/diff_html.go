package compare

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/profile"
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
		return "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>nixperf Differential Report</title></head><body><h1>No comparison data</h1></body></html>\n"
	}

	var b strings.Builder
	verdictClass := "badge-neutral"
	switch res.Verdict {
	case "IMPROVED":
		verdictClass = "badge-improved"
	case "REGRESSED":
		verdictClass = "badge-regressed"
	}

	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>nixperf Differential Comparison — %s</title>\n", html.EscapeString(res.Verdict))
	b.WriteString("<style>\n")
	b.WriteString(diffHTMLCSS)
	b.WriteString("\n</style>\n</head>\n<body>\n<div class=\"container\">\n")

	// Header
	b.WriteString("<header class=\"header\">\n<div>\n")
	fmt.Fprintf(&b, "<h1>nixperf Differential Comparison <span class=\"badge %s\">%s</span></h1>\n",
		verdictClass, html.EscapeString(res.Verdict))
	b.WriteString("<div class=\"meta\">")
	if base != nil {
		bEval := base.Evaluator
		if bEval == "" {
			bEval = "nix"
		}
		fmt.Fprintf(&b, "<span><strong>Baseline:</strong> <code>%s</code> (%s)</span>",
			html.EscapeString(bEval), html.EscapeString(base.NixVersion))
	}
	if cand != nil {
		cEval := cand.Evaluator
		if cEval == "" {
			cEval = "nix"
		}
		fmt.Fprintf(&b, "<span><strong>Candidate:</strong> <code>%s</code> (%s)</span>",
			html.EscapeString(cEval), html.EscapeString(cand.NixVersion))
	}
	if res.HasMultiRunStats {
		b.WriteString("<span class=\"badge badge-stat\">Multi-Run Statistical Analysis</span>")
	}
	b.WriteString("</div>\n")
	if base != nil && len(base.Command) > 0 {
		fmt.Fprintf(&b, "<div class=\"cmd\"><strong>Base:</strong> <code>%s</code></div>\n",
			html.EscapeString(strings.Join(base.Command, " ")))
	}
	if cand != nil && len(cand.Command) > 0 {
		fmt.Fprintf(&b, "<div class=\"cmd\"><strong>Cand:</strong> <code>%s</code></div>\n",
			html.EscapeString(strings.Join(cand.Command, " ")))
	}
	b.WriteString("</div>\n")
	b.WriteString("<button id=\"themeToggle\" class=\"btn\" type=\"button\" title=\"Toggle light/dark theme\">Toggle Theme</button>\n")
	b.WriteString("</header>\n")

	// Regression gate failures banner
	if res.GateFailed && len(res.GateFailures) > 0 {
		b.WriteString("<section class=\"panel panel-danger\">\n<h2>Regression Gate Failures</h2>\n<ul class=\"gate-list\">\n")
		for _, f := range res.GateFailures {
			fmt.Fprintf(&b, "<li><strong>FAIL:</strong> %s</li>\n", html.EscapeString(f))
		}
		b.WriteString("</ul>\n</section>\n")
	}

	// Headline cards
	b.WriteString("<section class=\"cards\">\n")
	for _, want := range []string{"Wall Time", "Eval CPU Time", "Peak RSS", "GC Total Allocated", "Thunks Created"} {
		if m, ok := findMetric(res.Metrics, want); ok {
			writeDiffCard(&b, m)
		}
	}
	b.WriteString("</section>\n")

	// 1. Metric Summary Table
	b.WriteString("<section class=\"panel\">\n")
	b.WriteString("<div class=\"panel-head\"><h2>Metric Deltas &amp; Statistical Confidence</h2>")
	b.WriteString("<span class=\"muted\">Deterministic counters have 0% measurement noise; noisy metrics require p &lt; 0.05 &amp; 95% CI excluding 0</span></div>\n")
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	b.WriteString("<th>Metric</th><th>Kind</th><th class=\"num\">Baseline</th><th class=\"num\">Candidate</th><th class=\"num\">Delta</th><th class=\"num\">Change</th><th>Confidence / Stats</th>")
	b.WriteString("</tr></thead>\n<tbody>\n")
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
		fmt.Fprintf(&b, "<tr><td><strong>%s</strong></td><td>%s</td><td class=\"num\">%s</td><td class=\"num\">%s</td><td class=\"num %s\">%s%s</td><td class=\"num %s\"><strong>%s%.1f%%</strong></td><td class=\"conf-cell\">%s</td></tr>\n",
			html.EscapeString(m.Name),
			kindBadge,
			html.EscapeString(formatMetricValue(m.Before, m.Unit)),
			html.EscapeString(formatMetricValue(m.After, m.Unit)),
			deltaClass, sign, html.EscapeString(formatMetricValue(m.Delta, m.Unit)),
			deltaClass, sign, m.DeltaPct,
			html.EscapeString(confText),
		)
	}
	b.WriteString("</tbody>\n</table></div>\n</section>\n")

	// 2. Interactive Red-Blue Differential Flamegraph
	var baseFG, candFG *profile.FlamegraphSummary
	if base != nil {
		baseFG = base.Flamegraph
	}
	if cand != nil {
		candFG = cand.Flamegraph
	}
	payload := buildDiffFlamePayload(baseFG, candFG)

	b.WriteString("<section class=\"panel\">\n")
	b.WriteString("<div class=\"panel-head\"><h2>Red-Blue Differential Flamegraph</h2>")
	fmt.Fprintf(&b, "<span class=\"muted\">Baseline: %d samples · Candidate: %d samples · Red = regression (+pp), Blue = improvement (-pp)</span></div>\n",
		payload.BaseSamples, payload.CandSamples)

	if len(payload.Root.Children) == 0 {
		b.WriteString("<p class=\"muted\">No flamegraph stack samples available in baseline or candidate profiles.</p>\n")
	} else {
		b.WriteString("<div class=\"fg-controls\">\n")
		b.WriteString("<div class=\"fg-left\">\n")
		b.WriteString("<input id=\"fgSearch\" type=\"search\" placeholder=\"Search / highlight frame...\" aria-label=\"Search flamegraph frames\">\n")
		b.WriteString("<span id=\"fgMatchInfo\" class=\"muted\"></span>\n")
		b.WriteString("</div>\n")
		b.WriteString("<div class=\"fg-right\">\n")
		b.WriteString("<button id=\"fgResetBtn\" class=\"btn btn-sm\" type=\"button\">Reset Zoom</button>\n")
		b.WriteString("<button id=\"fgLayoutBtn\" class=\"btn btn-sm\" type=\"button\">Icicle View</button>\n")
		b.WriteString("</div>\n")
		b.WriteString("</div>\n")

		b.WriteString("<div class=\"fg-legend\">\n")
		b.WriteString("<span class=\"legend-blue\">Faster (-pp / Blue)</span>\n")
		b.WriteString("<div class=\"legend-gradient\"></div>\n")
		b.WriteString("<span class=\"legend-red\">Slower (+pp / Red)</span>\n")
		b.WriteString("<span id=\"fgBreadcrumb\" class=\"muted fg-crumb\">Click any frame to zoom · Esc to reset</span>\n")
		b.WriteString("</div>\n")

		b.WriteString("<div id=\"diffFlameWrap\" class=\"flame-wrap\"><svg id=\"diffFlameSvg\" role=\"img\" aria-label=\"Red-Blue Differential Flamegraph\"></svg></div>\n")
		b.WriteString("<div id=\"fgTooltip\" class=\"fg-tooltip\" hidden></div>\n")
	}
	b.WriteString("</section>\n")

	// 3. Hotspot Shifts & Dominator Shifts
	if len(res.HotspotChanges) > 0 {
		b.WriteString("<section class=\"panel\">\n")
		b.WriteString("<div class=\"panel-head\"><h2>Hotspot Shifts (Inclusive Sample Share)</h2><span class=\"muted\">Top frames with &ge; 2.0 pp shift</span></div>\n")
		writeHotspotShiftTable(&b, res.HotspotChanges, "Function")
		b.WriteString("</section>\n")
	}

	if len(res.DominatorChanges) > 0 {
		b.WriteString("<section class=\"panel\">\n")
		b.WriteString("<div class=\"panel-head\"><h2>Call-Graph Dominator Shifts (Retained Subtree Share)</h2><span class=\"muted\">Choke-point shifts between baseline and candidate</span></div>\n")
		writeHotspotShiftTable(&b, res.DominatorChanges, "Choke-Point Frame")
		b.WriteString("</section>\n")
	}

	// 4. Exact Function & PrimOp Call-Count Deltas
	if len(res.FunctionDeltas) > 0 {
		b.WriteString("<section class=\"panel\">\n")
		b.WriteString("<div class=\"panel-head\"><h2>Exact Function Call-Count Deltas</h2><span class=\"pill pill-det\">deterministic</span></div>\n")
		writeCountDeltaTable(&b, res.FunctionDeltas, "Function", "")
		b.WriteString("</section>\n")
	}

	if len(res.PrimOpDeltas) > 0 {
		b.WriteString("<section class=\"panel\">\n")
		b.WriteString("<div class=\"panel-head\"><h2>Exact PrimOp Call-Count Deltas</h2><span class=\"pill pill-det\">deterministic</span></div>\n")
		writeCountDeltaTable(&b, res.PrimOpDeltas, "PrimOp", "builtins.")
		b.WriteString("</section>\n")
	}

	// 5. Anomaly Changes
	if len(res.ResolvedAnomalies) > 0 || len(res.NewAnomalies) > 0 {
		b.WriteString("<section class=\"panel\">\n<h2>Anomaly Changes</h2>\n<ul class=\"anom-list\">\n")
		for _, a := range res.ResolvedAnomalies {
			fmt.Fprintf(&b, "<li class=\"anom-resolved\"><span class=\"pill pill-improved\">RESOLVED</span> %s</li>\n", html.EscapeString(a))
		}
		for _, a := range res.NewAnomalies {
			fmt.Fprintf(&b, "<li class=\"anom-new\"><span class=\"pill pill-regressed\">NEW</span> %s</li>\n", html.EscapeString(a))
		}
		b.WriteString("</ul>\n</section>\n")
	}

	b.WriteString("<footer class=\"footer\">Generated by <strong>nixperf</strong> · Standalone Red-Blue Differential Flamegraph Report (zero external dependencies)</footer>\n")
	b.WriteString("</div>\n")

	// Embed flamegraph JSON safely (encoding/json escapes <, >, & as \u003c, \u003e, \u0026).
	payloadJSON, _ := json.Marshal(payload)
	b.WriteString("<script>\nconst DIFF_FLAME = ")
	b.Write(payloadJSON)
	b.WriteString(";\n")
	b.WriteString(diffHTMLJS)
	b.WriteString("\n</script>\n</body>\n</html>\n")
	return b.String()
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
		// Fall back to TopInclusive (or Dominators if TopInclusive is absent).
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

func writeDiffCard(b *strings.Builder, m MetricDelta) {
	tone := deltaToneClass(m)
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
	fmt.Fprintf(b, "<div class=\"card\"><div class=\"card-label\">%s</div><div class=\"card-val %s\">%s%.1f%%</div><div class=\"card-sub\">%s</div></div>\n",
		html.EscapeString(m.Name), tone, sign, m.DeltaPct, html.EscapeString(sub))
}

func writeHotspotShiftTable(b *strings.Builder, changes []HotspotDelta, colName string) {
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	fmt.Fprintf(b, "<th>%s</th><th class=\"num\">Before</th><th class=\"num\">After</th><th class=\"num\">Shift</th>", html.EscapeString(colName))
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, h := range changes {
		cls := "tone-muted"
		if h.DeltaPctPts > 0 {
			cls = "tone-red"
		} else if h.DeltaPctPts < 0 {
			cls = "tone-blue"
		}
		fmt.Fprintf(b, "<tr><td><code>%s</code></td><td class=\"num\">%.1f%%</td><td class=\"num\">%.1f%%</td><td class=\"num %s\"><strong>%+.1f pp</strong></td></tr>\n",
			html.EscapeString(h.Display), h.BeforePct, h.AfterPct, cls, h.DeltaPctPts)
	}
	b.WriteString("</tbody>\n</table></div>\n")
}

func writeCountDeltaTable(b *strings.Builder, deltas []CountDelta, colName, prefix string) {
	b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr>")
	fmt.Fprintf(b, "<th>%s</th><th class=\"num\">Before</th><th class=\"num\">After</th><th class=\"num\">Delta</th><th class=\"num\">Change</th>", html.EscapeString(colName))
	b.WriteString("</tr></thead>\n<tbody>\n")
	for _, d := range deltas {
		cls := "tone-muted"
		if d.Delta > 0 {
			cls = "tone-red"
		} else if d.Delta < 0 {
			cls = "tone-blue"
		}
		fmt.Fprintf(b, "<tr><td><code>%s%s</code></td><td class=\"num\">%d</td><td class=\"num\">%d</td><td class=\"num %s\">%+d</td><td class=\"num %s\"><strong>%+.1f%%</strong></td></tr>\n",
			html.EscapeString(prefix), html.EscapeString(d.Name), d.Before, d.After, cls, d.Delta, cls, d.DeltaPct)
	}
	b.WriteString("</tbody>\n</table></div>\n")
}

const diffHTMLCSS = `
:root {
  --bg: #f8fafc;
  --surface: #ffffff;
  --surface-2: #f1f5f9;
  --border: #e2e8f0;
  --text: #0f172a;
  --muted: #64748b;
  --red: #dc2626;
  --red-bg: #fee2e2;
  --blue: #2563eb;
  --blue-bg: #dbeafe;
  --det-bg: #e0e7ff;
  --det-fg: #3730a3;
  --noisy-bg: #fef3c7;
  --noisy-fg: #92400e;
  --frame-stroke: rgba(15, 23, 42, 0.2);
  --frame-text: #0f172a;
  --frame-neutral: #e5e7eb;
}
:root[data-theme="dark"] {
  --bg: #0d1117;
  --surface: #161b22;
  --surface-2: #21262d;
  --border: #30363d;
  --text: #e6edf3;
  --muted: #8b949e;
  --red: #f85149;
  --red-bg: rgba(248, 81, 73, 0.16);
  --blue: #58a6ff;
  --blue-bg: rgba(88, 166, 255, 0.16);
  --det-bg: rgba(129, 140, 248, 0.18);
  --det-fg: #a5b4fc;
  --noisy-bg: rgba(251, 191, 36, 0.16);
  --noisy-fg: #fcd34d;
  --frame-stroke: rgba(255, 255, 255, 0.16);
  --frame-text: #f8fafc;
  --frame-neutral: #30363d;
}
* { box-sizing: border-box; }
body {
  margin: 0;
  font-family: ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.5;
}
code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 0.88em;
}
.container {
  max-width: 1280px;
  margin: 0 auto;
  padding: 20px;
}
.header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  margin-bottom: 18px;
}
h1 { margin: 0 0 6px 0; font-size: 1.55rem; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
h2 { margin: 0 0 12px 0; font-size: 1.12rem; }
.meta { display: flex; flex-wrap: wrap; gap: 12px; font-size: 0.88rem; color: var(--muted); align-items: center; }
.cmd { margin-top: 4px; font-size: 0.82rem; color: var(--muted); word-break: break-all; }
.badge {
  display: inline-block;
  padding: 2px 10px;
  border-radius: 999px;
  font-size: 0.78rem;
  font-weight: 700;
  letter-spacing: 0.03em;
}
.badge-improved { background: var(--blue-bg); color: var(--blue); }
.badge-regressed { background: var(--red-bg); color: var(--red); }
.badge-neutral { background: var(--surface-2); color: var(--muted); }
.badge-stat { background: var(--det-bg); color: var(--det-fg); font-weight: 600; }
.pill {
  display: inline-block;
  padding: 2px 8px;
  border-radius: 6px;
  font-size: 0.74rem;
  font-weight: 600;
}
.pill-det { background: var(--det-bg); color: var(--det-fg); }
.pill-noisy { background: var(--noisy-bg); color: var(--noisy-fg); }
.pill-improved { background: var(--blue-bg); color: var(--blue); }
.pill-regressed { background: var(--red-bg); color: var(--red); }
.btn {
  background: var(--surface);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: 8px;
  padding: 6px 12px;
  font-size: 0.84rem;
  cursor: pointer;
}
.btn:hover { background: var(--surface-2); }
.btn-sm { padding: 4px 10px; font-size: 0.8rem; }
.cards {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
  gap: 12px;
  margin-bottom: 18px;
}
.card {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 14px 16px;
}
.card-label { font-size: 0.78rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.card-val { font-size: 1.45rem; font-weight: 700; margin: 4px 0; }
.card-sub { font-size: 0.8rem; color: var(--muted); }
.panel {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 16px 18px;
  margin-bottom: 18px;
}
.panel-danger { border-color: var(--red); background: var(--red-bg); }
.panel-head {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 12px;
}
.panel-head h2 { margin: 0; }
.muted { color: var(--muted); font-size: 0.84rem; }
.tone-red { color: var(--red); }
.tone-blue { color: var(--blue); }
.tone-muted { color: var(--muted); }
.table-wrap { overflow-x: auto; }
.data-table { width: 100%; border-collapse: collapse; font-size: 0.88rem; }
.data-table th, .data-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border);
  text-align: left;
}
.data-table th { font-weight: 600; color: var(--muted); font-size: 0.8rem; text-transform: uppercase; letter-spacing: 0.03em; }
.data-table th.num, .data-table td.num { text-align: right; white-space: nowrap; }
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
.legend-blue { color: var(--blue); font-weight: 600; }
.legend-red { color: var(--red); font-weight: 600; }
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
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.18);
  max-width: 440px;
  word-break: break-word;
}
.fg-tooltip .tt-name { font-family: ui-monospace, monospace; font-weight: 700; margin-bottom: 4px; }
.fg-tooltip .tt-row { display: flex; justify-content: space-between; gap: 14px; }
.gate-list, .anom-list { margin: 0; padding-left: 18px; }
.anom-list { list-style: none; padding-left: 0; display: grid; gap: 6px; }
.footer { text-align: center; font-size: 0.8rem; color: var(--muted); padding: 12px 0 24px 0; }
`

const diffHTMLJS = `
(function() {
  const rootEl = document.documentElement;
  const themeBtn = document.getElementById('themeToggle');
  if (themeBtn) {
    themeBtn.addEventListener('click', function() {
      const next = rootEl.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
      rootEl.setAttribute('data-theme', next);
      renderFlame();
    });
  }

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
    const isDark = rootEl.getAttribute('data-theme') === 'dark';
    const scale = Math.max(20.0, DIFF_FLAME.max_abs_delta || 30.0);
    if (Math.abs(deltaPctPts) < 0.05) {
      return isDark ? 'rgb(52, 58, 66)' : 'rgb(236, 238, 242)';
    }
    const t = Math.min(1.0, Math.abs(deltaPctPts) / scale);
    if (deltaPctPts > 0) {
      // Regression -> Red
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
    // Improvement -> Blue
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

    // Draw ancestors above/below zoom root (full width, dimmed)
    for (let i = 0; i < zoomPath.length - 1; i++) {
      drawFrame(zoomPath[i], 0, width, i, true);
    }

    // Draw zoomed subtree recursively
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
