package profile

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"
)

// htmlFlameNode represents one node in the collapsible interactive flamegraph tree.
type htmlFlameNode struct {
	Name     string           `json:"name"`
	Scope    string           `json:"scope"`
	Samples  int64            `json:"samples"`
	Pct      float64          `json:"pct"`
	Children []*htmlFlameNode `json:"children,omitempty"`
}

// FormatHTML renders a zero-dependency, standalone single-file interactive HTML report
// containing headline metrics, an interactive collapsible flamegraph + top-paths viewer,
// Call-Graph Dominator Choke-Points, `iets` arena breakdown (if present), and runtime anomalies.
func FormatHTML(r *ProfileResult) string {
	if r == nil {
		return "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>nixperf Report</title></head><body><h1>No profile data</h1></body></html>\n"
	}

	var b strings.Builder
	evalLabel := r.Evaluator
	if evalLabel == "" {
		evalLabel = "nix"
	}
	title := fmt.Sprintf("nixperf Profile Report (%s)", evalLabel)

	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(title))
	b.WriteString("<style>\n")
	b.WriteString(htmlReportCSS)
	b.WriteString("\n</style>\n</head>\n<body>\n<div class=\"container\">\n")

	// Header
	b.WriteString("<header class=\"header\">\n<div>\n")
	fmt.Fprintf(&b, "<h1>nixperf Evaluation Profile <span class=\"badge badge-eval\">%s</span></h1>\n", html.EscapeString(evalLabel))
	fmt.Fprintf(&b, "<div class=\"meta\"><span><strong>Version:</strong> <code>%s</code></span>", html.EscapeString(r.NixVersion))
	if r.Timestamp != "" {
		fmt.Fprintf(&b, "<span><strong>Timestamp:</strong> %s</span>", html.EscapeString(r.Timestamp))
	}
	if r.ExitCode != 0 {
		fmt.Fprintf(&b, "<span class=\"badge badge-high\">Exit %d</span>", r.ExitCode)
	}
	b.WriteString("</div>\n")
	if len(r.Command) > 0 {
		fmt.Fprintf(&b, "<div class=\"cmd\"><code>%s</code></div>\n", html.EscapeString(strings.Join(r.Command, " ")))
	}
	b.WriteString("</div>\n")
	b.WriteString("<button id=\"themeToggle\" class=\"btn\" type=\"button\" title=\"Toggle light/dark theme\">Toggle Theme</button>\n")
	b.WriteString("</header>\n")

	// 1. Headline Metric Cards
	b.WriteString("<section class=\"cards\">\n")
	wallSub := fmt.Sprintf("User %.1f ms · Sys %.1f ms", r.Process.UserCPUMs, r.Process.SysCPUMs)
	if r.MultiRun != nil {
		wallSub = fmt.Sprintf("Median of %d runs (%.1f–%.1f ms)", r.MultiRun.Runs, r.MultiRun.MinWallMs, r.MultiRun.MaxWallMs)
	}
	writeHTMLCard(&b, "Wall Time", fmt.Sprintf("%.1f ms", r.WallMs), wallSub, "")
	writeHTMLCard(&b, "Peak RSS", fmt.Sprintf("%.1f MiB", bytesToMiB(r.Process.PeakRSSBytes)), "OS resident high-water mark", "")

	if r.IetsStats != nil {
		is := r.IetsStats
		writeHTMLCard(&b, "Bump Arena", fmt.Sprintf("%.2f MiB", bytesToMiB(is.ArenaBytes)),
			fmt.Sprintf("Mapped %.1f MiB · No mid-eval GC", bytesToMiB(is.ArenaMappedBytes)), "")
		writeHTMLCard(&b, "IR Compile", fmt.Sprintf("%.2f ms", is.CompileMs),
			fmt.Sprintf("%d files · IR %s bytes", is.Files, fmtInt(is.IRSize)), "")
	} else if r.NixStats != nil {
		d := r.Derived
		writeHTMLCard(&b, "Eval CPU / GC", fmt.Sprintf("%.1f ms", d.EvalCPUMs),
			fmt.Sprintf("GC %.1f ms (%.1f%% · %d cycles)", d.GCTimeMs, d.GCFraction*100, d.GCCycles), "")
		churn := ""
		if r.Process.PeakRSSBytes > 0 {
			churn = fmt.Sprintf("%.2fx Peak RSS churn", float64(d.GCTotalBytes)/float64(r.Process.PeakRSSBytes))
		}
		writeHTMLCard(&b, "GC Total Allocated", fmt.Sprintf("%.1f MiB", bytesToMiB(d.GCTotalBytes)), churn, "")
	}

	if r.NixStats != nil {
		s := r.NixStats
		writeHTMLCard(&b, "Calls / Thunks", fmtInt(s.NrFunctionCalls),
			fmt.Sprintf("%s thunks · %s primops", fmtInt(s.NrThunks), fmtInt(s.NrPrimOpCalls)), "")
	}
	anomTone := ""
	if len(r.Anomalies) > 0 {
		anomTone = "card-warn"
		for _, a := range r.Anomalies {
			if strings.EqualFold(a.Severity, "high") {
				anomTone = "card-danger"
				break
			}
		}
	}
	writeHTMLCard(&b, "Anomalies", fmt.Sprintf("%d", len(r.Anomalies)), "Automatic runtime checks", anomTone)
	b.WriteString("</section>\n")

	// 2. Runtime Anomalies
	b.WriteString("<section class=\"panel\">\n<h2>Runtime Anomalies</h2>\n")
	if len(r.Anomalies) == 0 {
		b.WriteString("<p class=\"muted\">No runtime performance anomalies triggered automatic thresholds.</p>\n")
	} else {
		b.WriteString("<div class=\"anomaly-list\">\n")
		for _, an := range r.Anomalies {
			sev := strings.ToLower(an.Severity)
			if sev != "high" && sev != "medium" && sev != "low" {
				sev = "low"
			}
			docsURL := an.DocsURL
			if docsURL == "" && an.Code != "" {
				docsURL = AnomalyDocURL(an.Code)
			}
			fmt.Fprintf(&b, "<div class=\"anomaly anomaly-%s\">\n", sev)
			fmt.Fprintf(&b, "<div class=\"anomaly-head\"><span class=\"badge badge-%s\">%s</span> ", sev, strings.ToUpper(sev))
			if docsURL != "" {
				fmt.Fprintf(&b, "<a class=\"code-link\" href=\"%s\" target=\"_blank\" rel=\"noopener noreferrer\"><code>%s</code></a> ", html.EscapeString(docsURL), html.EscapeString(an.Code))
			} else {
				fmt.Fprintf(&b, "<code>%s</code> ", html.EscapeString(an.Code))
			}
			fmt.Fprintf(&b, "<strong>%s</strong></div>\n", html.EscapeString(an.Title))
			fmt.Fprintf(&b, "<div class=\"anomaly-body\"><div><strong>Evidence:</strong> %s</div><div><strong>Action:</strong> %s</div></div>\n",
				html.EscapeString(an.Evidence), html.EscapeString(an.Suggestion))
			b.WriteString("</div>\n")
		}
		b.WriteString("</div>\n")
	}
	b.WriteString("</section>\n")

	// 3. Interactive Collapsible Flamegraph & Top Paths / Hotspots
	if r.Flamegraph != nil && r.Flamegraph.TotalSamples > 0 {
		fg := r.Flamegraph
		b.WriteString("<section class=\"panel\">\n")
		fmt.Fprintf(&b, "<div class=\"panel-head\"><h2>Interactive Flamegraph &amp; Hotspots</h2><span class=\"muted\">%s samples · %d unique stacks · %d Hz</span></div>\n",
			fmtInt(fg.TotalSamples), fg.UniqueStacks, fg.Frequency)
		b.WriteString("<div class=\"controls\">\n")
		b.WriteString("<div class=\"tabs\" role=\"tablist\">\n")
		b.WriteString("<button class=\"tab active\" data-tab=\"flame\" type=\"button\">Flamegraph Tree</button>\n")
		b.WriteString("<button class=\"tab\" data-tab=\"paths\" type=\"button\">Top Call Paths</button>\n")
		b.WriteString("<button class=\"tab\" data-tab=\"user\" type=\"button\">User Hotspots</button>\n")
		b.WriteString("<button class=\"tab\" data-tab=\"incl\" type=\"button\">Top Inclusive</button>\n")
		b.WriteString("<button class=\"tab\" data-tab=\"self\" type=\"button\">Top Self</button>\n")
		b.WriteString("</div>\n")
		b.WriteString("<div class=\"search-wrap\"><input id=\"frameSearch\" type=\"search\" placeholder=\"Filter / highlight frames...\" aria-label=\"Filter frames\"><span id=\"matchStats\" class=\"muted\"></span><button id=\"expandAllBtn\" class=\"btn btn-sm\" type=\"button\">Expand All</button><button id=\"collapseAllBtn\" class=\"btn btn-sm\" type=\"button\">Collapse</button></div>\n")
		b.WriteString("</div>\n")
		b.WriteString("<div class=\"legend\"><span class=\"swatch swatch-user\"></span>user <span class=\"swatch swatch-store\"></span>store/nixpkgs <span class=\"swatch swatch-expr\"></span>expr <span class=\"swatch swatch-internal\"></span>internal/primop</div>\n")

		// Flamegraph tree container (populated by inline JS from embedded JSON)
		b.WriteString("<div id=\"tab-flame\" class=\"tab-pane active\"><div id=\"flameTree\" class=\"flame-tree\"></div></div>\n")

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

		b.WriteString("</section>\n")

		// 4. Call-Graph Dominator Choke-Points Table
		if len(fg.Dominators) > 0 {
			b.WriteString("<section class=\"panel\">\n")
			b.WriteString("<div class=\"panel-head\"><h2>Call-Graph Dominator Choke-Points</h2><span class=\"muted\">Optimizing or caching a choke-point eliminates its entire Retained % subtree</span></div>\n")
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\" id=\"domTable\">\n<thead><tr>")
			b.WriteString("<th>Frame</th><th>Scope</th><th class=\"num\">Retained %</th><th class=\"num\">Incl %</th><th class=\"num\">Self %</th><th class=\"num\">Dominated Frames</th><th>Immediate Dominator</th>")
			b.WriteString("</tr></thead>\n<tbody>\n")
			for _, dom := range fg.Dominators {
				imm := dom.ImmediateDom
				if imm == "" {
					imm = "<root>"
				}
				fmt.Fprintf(&b, "<tr data-frame=\"%s\">", html.EscapeString(strings.ToLower(dom.Display)))
				fmt.Fprintf(&b, "<td><code>%s</code>", html.EscapeString(dom.Display))
				if dom.Snippet != "" {
					fmt.Fprintf(&b, "<div class=\"snippet\">%s</div>", html.EscapeString(dom.Snippet))
				}
				b.WriteString("</td>")
				fmt.Fprintf(&b, "<td><span class=\"scope scope-%s\">%s</span></td>", html.EscapeString(safeScope(dom.Scope)), html.EscapeString(dom.Scope))
				fmt.Fprintf(&b, "<td class=\"num\"><div class=\"mini-bar-wrap\"><span><strong>%.1f%%</strong></span><div class=\"mini-bar\"><div class=\"mini-fill scope-%s\" style=\"width:%.1f%%\"></div></div></div></td>",
					dom.RetainedPct, html.EscapeString(safeScope(dom.Scope)), clampPct(dom.RetainedPct))
				fmt.Fprintf(&b, "<td class=\"num\">%.1f%%</td>", dom.InclPct)
				fmt.Fprintf(&b, "<td class=\"num\">%.1f%%</td>", dom.SelfPct)
				fmt.Fprintf(&b, "<td class=\"num\">%d</td>", dom.DominatedSubs)
				fmt.Fprintf(&b, "<td><code>%s</code></td></tr>\n", html.EscapeString(imm))
			}
			b.WriteString("</tbody>\n</table></div>\n</section>\n")
		}
	}

	// 5. `iets` Bump-Arena & Store-Add Breakdown (if present)
	if r.IetsStats != nil {
		is := r.IetsStats
		b.WriteString("<section class=\"panel\">\n")
		fmt.Fprintf(&b, "<div class=\"panel-head\"><h2><code>iets</code> Bump-Arena Breakdown</h2><span class=\"muted\">%.2f MiB allocated · %.1f MiB mapped · mode: %s</span></div>\n",
			bytesToMiB(is.ArenaBytes), bytesToMiB(is.ArenaMappedBytes), html.EscapeString(is.ProfileMode))
		if len(is.TopBuckets) > 0 {
			tot := float64(max(int64(1), is.ArenaBytes))
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Object Kind</th><th class=\"num\">Count</th><th class=\"num\">Bytes</th><th class=\"num\">Share</th></tr></thead>\n<tbody>\n")
			for _, bk := range is.TopBuckets[:min(15, len(is.TopBuckets))] {
				pct := 100.0 * float64(bk.Bytes) / tot
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%s</td><td class=\"num\">%.2f MiB</td><td class=\"num\"><div class=\"mini-bar-wrap\"><span>%.1f%%</span><div class=\"mini-bar\"><div class=\"mini-fill scope-expr\" style=\"width:%.1f%%\"></div></div></div></td></tr>\n",
					html.EscapeString(bk.Kind), fmtInt(bk.Count), bytesToMiB(bk.Bytes), pct, clampPct(pct))
			}
			b.WriteString("</tbody>\n</table></div>\n")
		}
		if len(is.StoreAdds) > 0 {
			fmt.Fprintf(&b, "<h3>Store Additions (<code>IETS_EVENTS=store</code>: %d events, %.2f MiB total)</h3>\n",
				len(is.StoreAdds), bytesToMiB(is.TotalStoreAddBytes))
			b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Kind</th><th class=\"num\">Size</th><th>From</th><th>At</th></tr></thead>\n<tbody>\n")
			for _, sa := range is.StoreAdds[:min(15, len(is.StoreAdds))] {
				fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%.2f KiB</td><td><code>%s</code></td><td><code>%s</code></td></tr>\n",
					html.EscapeString(sa.Kind), float64(sa.Size)/1024.0, html.EscapeString(sa.From), html.EscapeString(sa.At))
			}
			b.WriteString("</tbody>\n</table></div>\n")
		}
		b.WriteString("</section>\n")
	} else if r.NixStats != nil && r.Derived.StructuredBytesTotal > 0 {
		s := r.NixStats
		tot := float64(r.Derived.StructuredBytesTotal)
		b.WriteString("<section class=\"panel\">\n<h2>Memory Allocation Breakdown</h2>\n")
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
				html.EscapeString(row.name), bytesToMiB(row.bytes), pct, clampPct(pct), html.EscapeString(row.detail))
		}
		b.WriteString("</tbody>\n</table></div>\n</section>\n")
	}

	// 6. Memoization Candidates (if present)
	if len(r.MemoCandidates) > 0 {
		b.WriteString("<section class=\"panel\">\n<h2>High-ROI Memoization &amp; Hoisting Candidates</h2>\n")
		b.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Function</th><th>Scope</th><th class=\"num\">Calls</th><th class=\"num\">Incl %</th><th class=\"num\">ROI</th><th>Action</th></tr></thead>\n<tbody>\n")
		for _, mc := range r.MemoCandidates[:min(10, len(r.MemoCandidates))] {
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><span class=\"scope scope-%s\">%s</span></td><td class=\"num\">%s</td><td class=\"num\">%.1f%%</td><td class=\"num\">%.1f</td><td>%s</td></tr>\n",
				html.EscapeString(mc.Display), html.EscapeString(safeScope(mc.Scope)), html.EscapeString(mc.Scope),
				fmtInt(mc.Calls), mc.InclPct, mc.ROIScore, html.EscapeString(mc.Suggestion))
		}
		b.WriteString("</tbody>\n</table></div>\n</section>\n")
	}

	b.WriteString("<footer class=\"footer\">Generated by <strong>nixperf</strong> · Standalone self-contained HTML report (zero external dependencies)</footer>\n")
	b.WriteString("</div>\n")

	// Embed flamegraph tree JSON safely (encoding/json escapes <, >, & as \u003c, \u003e, \u0026).
	tree := buildHTMLFlameTree(r.Flamegraph)
	treeJSON, _ := json.Marshal(tree)
	b.WriteString("<script>\nconst FLAME_DATA = ")
	b.Write(treeJSON)
	b.WriteString(";\n")
	b.WriteString(htmlReportJS)
	b.WriteString("\n</script>\n</body>\n</html>\n")
	return b.String()
}

func buildHTMLFlameTree(fg *FlamegraphSummary) *htmlFlameNode {
	root := &htmlFlameNode{Name: "<root>", Scope: "internal"}
	if fg == nil || fg.TotalSamples <= 0 {
		return root
	}
	root.Samples = fg.TotalSamples
	root.Pct = 100.0

	// Build a scope index from known hotspots so frames get accurate scope colors.
	scopeByDisplay := make(map[string]string)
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

	if len(fg.TopCallPaths) > 0 {
		for _, cp := range fg.TopCallPaths {
			parts := strings.Split(cp.Path, " -> ")
			cur := root
			for _, rawPart := range parts {
				part := strings.TrimSpace(rawPart)
				if part == "" {
					continue
				}
				baseName := strings.Split(part, " [x")[0]
				sc := scopeByDisplay[baseName]
				if sc == "" {
					sc = inferFrameScope(baseName)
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
				child.Samples += cp.Samples
				child.Pct += cp.Pct
				cur = child
			}
		}
	} else {
		for _, h := range fg.TopInclusive {
			root.Children = append(root.Children, &htmlFlameNode{
				Name:    h.Display,
				Scope:   safeScope(h.Scope),
				Samples: h.InclSamples,
				Pct:     h.InclPct,
			})
		}
	}

	sortFlameChildren(root)
	return root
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

func writeHTMLCard(b *strings.Builder, label, value, sub, extraClass string) {
	cls := "card"
	if extraClass != "" {
		cls += " " + extraClass
	}
	fmt.Fprintf(b, "<div class=\"%s\"><div class=\"card-label\">%s</div><div class=\"card-val\">%s</div><div class=\"card-sub\">%s</div></div>\n",
		cls, html.EscapeString(label), html.EscapeString(value), html.EscapeString(sub))
}

func writeBarRow(b *strings.Builder, label, scope string, pct float64, metricText, snippet string) {
	sc := safeScope(scope)
	fmt.Fprintf(b, "<div class=\"bar-row\" data-frame=\"%s\">", html.EscapeString(strings.ToLower(label)))
	fmt.Fprintf(b, "<div class=\"bar-label\"><code>%s</code>", html.EscapeString(label))
	if snippet != "" {
		fmt.Fprintf(b, "<div class=\"snippet\">%s</div>", html.EscapeString(snippet))
	}
	b.WriteString("</div>")
	fmt.Fprintf(b, "<div class=\"bar-track\"><div class=\"bar-fill scope-%s\" style=\"width:%.1f%%\"></div><span class=\"bar-val\">%s</span></div></div>\n",
		html.EscapeString(sc), clampPct(pct), html.EscapeString(metricText))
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

func inferFrameScope(name string) string {
	switch {
	case strings.HasPrefix(name, "primop"), strings.HasPrefix(name, "<root>"), strings.HasPrefix(name, "..."):
		return "internal"
	case strings.HasPrefix(name, "<expr>"):
		return "expr"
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

const htmlReportCSS = `
:root {
  --bg: #0f1419; --panel: #161d26; --panel-2: #1d2633; --border: #2a3647;
  --text: #e6edf3; --muted: #8b9bb0; --accent: #58a6ff;
  --user: #f0883e; --store: #4b8bbe; --expr: #a371f7; --internal: #6e7681;
  --high: #f85149; --medium: #d29922; --low: #58a6ff;
}
body.light {
  --bg: #f6f8fa; --panel: #ffffff; --panel-2: #f0f3f6; --border: #d0d7de;
  --text: #1f2328; --muted: #57606a; --accent: #0969da;
}
* { box-sizing: border-box; }
body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; background: var(--bg); color: var(--text); line-height: 1.5; }
code { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 0.88em; }
.container { max-width: 1240px; margin: 0 auto; padding: 24px 20px 48px; }
.header { display: flex; justify-content: space-between; align-items: flex-start; gap: 16px; margin-bottom: 20px; border-bottom: 1px solid var(--border); padding-bottom: 16px; }
.header h1 { margin: 0 0 8px; font-size: 1.45rem; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
.meta { display: flex; gap: 16px; flex-wrap: wrap; font-size: 0.88rem; color: var(--muted); }
.cmd { margin-top: 8px; padding: 8px 10px; background: var(--panel); border: 1px solid var(--border); border-radius: 6px; overflow-x: auto; font-size: 0.82rem; }
.btn { background: var(--panel-2); color: var(--text); border: 1px solid var(--border); border-radius: 6px; padding: 6px 12px; cursor: pointer; font-size: 0.84rem; }
.btn:hover { border-color: var(--accent); }
.btn-sm { padding: 4px 8px; font-size: 0.78rem; }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(185px, 1fr)); gap: 12px; margin-bottom: 20px; }
.card { background: var(--panel); border: 1px solid var(--border); border-radius: 8px; padding: 14px 16px; }
.card-warn { border-color: var(--medium); }
.card-danger { border-color: var(--high); }
.card-label { font-size: 0.78rem; text-transform: uppercase; letter-spacing: 0.04em; color: var(--muted); }
.card-val { font-size: 1.4rem; font-weight: 700; margin: 4px 0; }
.card-sub { font-size: 0.8rem; color: var(--muted); }
.panel { background: var(--panel); border: 1px solid var(--border); border-radius: 8px; padding: 18px 20px; margin-bottom: 18px; }
.panel h2 { margin: 0 0 12px; font-size: 1.1rem; }
.panel h3 { margin: 16px 0 10px; font-size: 0.96rem; }
.panel-head { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.panel-head h2 { margin: 0; }
.muted { color: var(--muted); font-size: 0.86rem; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 0.72rem; font-weight: 700; letter-spacing: 0.03em; }
.badge-eval { background: rgba(88,166,255,0.18); color: var(--accent); }
.badge-high { background: rgba(248,81,73,0.2); color: var(--high); }
.badge-medium { background: rgba(210,153,34,0.2); color: var(--medium); }
.badge-low { background: rgba(88,166,255,0.2); color: var(--low); }
.anomaly-list { display: grid; gap: 10px; }
.anomaly { border: 1px solid var(--border); border-left: 4px solid var(--low); border-radius: 6px; padding: 10px 14px; background: var(--panel-2); }
.anomaly-high { border-left-color: var(--high); }
.anomaly-medium { border-left-color: var(--medium); }
.anomaly-head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-bottom: 6px; }
.anomaly-body { font-size: 0.86rem; display: grid; gap: 4px; color: var(--muted); }
.anomaly-body strong { color: var(--text); }
.code-link { color: var(--accent); text-decoration: none; }
.code-link:hover { text-decoration: underline; }
.controls { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 10px; margin-bottom: 10px; }
.tabs { display: flex; gap: 6px; flex-wrap: wrap; }
.tab { background: var(--panel-2); color: var(--muted); border: 1px solid var(--border); border-radius: 6px; padding: 6px 12px; cursor: pointer; font-size: 0.84rem; }
.tab.active { background: var(--accent); color: #fff; border-color: var(--accent); }
.search-wrap { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.search-wrap input { background: var(--panel-2); color: var(--text); border: 1px solid var(--border); border-radius: 6px; padding: 5px 10px; font-size: 0.84rem; min-width: 210px; }
.legend { display: flex; gap: 14px; align-items: center; font-size: 0.78rem; color: var(--muted); margin-bottom: 12px; flex-wrap: wrap; }
.swatch { display: inline-block; width: 10px; height: 10px; border-radius: 2px; margin-right: 4px; vertical-align: middle; }
.swatch-user, .scope-user { background: var(--user); color: #111; }
.swatch-store, .scope-store { background: var(--store); color: #fff; }
.swatch-expr, .scope-expr { background: var(--expr); color: #fff; }
.swatch-internal, .scope-internal { background: var(--internal); color: #fff; }
.scope { display: inline-block; padding: 1px 7px; border-radius: 4px; font-size: 0.74rem; font-weight: 600; }
.tab-pane { display: none; }
.tab-pane.active { display: block; }
.flame-tree { font-size: 0.84rem; }
.ft-node { margin: 3px 0; }
.ft-row { display: flex; align-items: center; gap: 8px; padding: 5px 8px; border-radius: 5px; background: var(--panel-2); border: 1px solid var(--border); cursor: pointer; position: relative; overflow: hidden; }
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
.bar-row { display: grid; grid-template-columns: minmax(220px, 1.4fr) minmax(180px, 1fr); gap: 12px; align-items: center; padding: 6px 8px; border-radius: 6px; background: var(--panel-2); }
.bar-row.dim { opacity: 0.3; }
.bar-label { overflow-wrap: anywhere; font-size: 0.84rem; }
.bar-track { position: relative; height: 22px; background: var(--bg); border-radius: 4px; overflow: hidden; display: flex; align-items: center; }
.bar-fill { height: 100%; opacity: 0.8; }
.bar-val { position: absolute; right: 8px; font-size: 0.78rem; font-weight: 600; text-shadow: 0 1px 2px rgba(0,0,0,0.65); color: #fff; }
.snippet { font-family: ui-monospace, monospace; font-size: 0.76rem; color: var(--muted); margin-top: 2px; }
.table-wrap { overflow-x: auto; }
.data-table { width: 100%; border-collapse: collapse; font-size: 0.85rem; }
.data-table th, .data-table td { padding: 8px 10px; border-bottom: 1px solid var(--border); text-align: left; vertical-align: top; }
.data-table th { color: var(--muted); font-weight: 600; white-space: nowrap; }
.data-table th.num, .data-table td.num { text-align: right; font-variant-numeric: tabular-nums; white-space: nowrap; }
.mini-bar-wrap { display: inline-flex; align-items: center; gap: 8px; justify-content: flex-end; }
.mini-bar { width: 72px; height: 8px; background: var(--bg); border-radius: 4px; overflow: hidden; }
.mini-fill { height: 100%; }
.footer { text-align: center; color: var(--muted); font-size: 0.8rem; margin-top: 24px; }
@media (max-width: 720px) { .bar-row { grid-template-columns: 1fr; } }
`

const htmlReportJS = `
(function() {
  const toggleBtn = document.getElementById('themeToggle');
  if (toggleBtn) {
    toggleBtn.addEventListener('click', () => document.body.classList.toggle('light'));
  }

  document.querySelectorAll('.tab').forEach(btn => {
    btn.addEventListener('click', () => {
      document.querySelectorAll('.tab').forEach(t => t.classList.remove('active'));
      document.querySelectorAll('.tab-pane').forEach(p => p.classList.remove('active'));
      btn.classList.add('active');
      const pane = document.getElementById('tab-' + btn.dataset.tab);
      if (pane) pane.classList.add('active');
    });
  });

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

  const searchInput = document.getElementById('frameSearch');
  const matchStats = document.getElementById('matchStats');
  if (searchInput) {
    searchInput.addEventListener('input', () => {
      const q = searchInput.value.trim().toLowerCase();
      let hits = 0;
      document.querySelectorAll('.ft-row, .bar-row').forEach(el => {
        const txt = el.dataset.frame || '';
        el.classList.remove('match', 'dim');
        if (!q) return;
        if (txt.includes(q)) {
          el.classList.add('match');
          hits++;
        } else {
          el.classList.add('dim');
        }
      });
      if (matchStats) {
        matchStats.textContent = q ? (hits + ' matching frame(s)') : '';
      }
    });
  }
})();
`
