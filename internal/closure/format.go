package closure

import (
	"encoding/json"
	"fmt"
	"html"
	"sort"
	"strings"
)

// FormatJSON returns a pretty-printed JSON representation of Report.
func FormatJSON(rep *Report) (string, error) {
	if rep == nil {
		return "{}\n", nil
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

// FormatLLM renders a concise, token-efficient Markdown report tailored for LLMs and humans.
func FormatLLM(rep *Report) string {
	if rep == nil {
		return "# Nix Derivation Closure Report\n\nNo closure data.\n"
	}
	var b strings.Builder
	b.WriteString("# Nix Derivation Closure & Rebuild Blast-Radius Report\n\n")

	if rep.Evaluator != "" {
		fmt.Fprintf(&b, "- **Evaluator**: `%s`\n", rep.Evaluator)
	}
	if rep.Graph != nil && len(rep.Graph.Roots) > 0 {
		rootNames := make([]string, 0, min(5, len(rep.Graph.Roots)))
		for i := 0; i < len(rep.Graph.Roots) && i < 5; i++ {
			rootNames = append(rootNames, "`"+StoreBasename(rep.Graph.Roots[i])+"`")
		}
		extra := ""
		if len(rep.Graph.Roots) > 5 {
			extra = fmt.Sprintf(" (+%d more)", len(rep.Graph.Roots)-5)
		}
		fmt.Fprintf(&b, "- **Roots**: %s%s\n", strings.Join(rootNames, ", "), extra)
	}
	fmt.Fprintf(&b, "- **Closure Size**: %d derivations, %d edges, %d distinct `inputSrcs` (%s ATerm total, %.1f ms)\n",
		rep.Summary.TotalDrvs, rep.Summary.TotalEdges, rep.Summary.TotalInputSrcs,
		humanBytes(rep.Summary.TotalDrvRawBytes), rep.DurationMs)
	fmt.Fprintf(&b, "- **Critical Path Depth**: %d stage(s) | **CA/FOD**: %d CA (%d FOD)",
		rep.Summary.CriticalPathDepth, rep.Summary.ContentAddressedDrv, rep.Summary.FixedOutputDrvs)
	if rep.Summary.MissingDrvs > 0 {
		fmt.Fprintf(&b, " | **Missing `.drv`s**: %d", rep.Summary.MissingDrvs)
	}
	b.WriteString("\n")
	if rep.Summary.ReadableInputSrcs > 0 {
		fmt.Fprintf(&b, "- **Local `inputSrcs` Disk Footprint**: %s across %d/%d readable source(s)\n",
			humanBytes(rep.Summary.TotalInputSrcBytes), rep.Summary.ReadableInputSrcs, rep.Summary.TotalInputSrcs)
	}
	b.WriteString("\n")

	// 1. Targeted Blast-Radius Simulation (if requested)
	if rep.Simulation != nil && len(rep.Simulation.ChangedPatterns) > 0 {
		b.WriteString("## 1. Rebuild Blast-Radius Simulation\n\n")
		fmt.Fprintf(&b, "- **Patterns**: `%s`\n", strings.Join(rep.Simulation.ChangedPatterns, "`, `"))
		fmt.Fprintf(&b, "- **Matched Sources**: %d | **Combined Invalidations**: **%d / %d derivations (%.1f%% of closure)**\n\n",
			len(rep.Simulation.MatchedSources), rep.Simulation.CombinedAffectedCount,
			rep.Simulation.TotalDrvs, rep.Simulation.CombinedImpactPct)
		for i, br := range rep.Simulation.PerSource {
			if i >= 15 {
				fmt.Fprintf(&b, "- *...and %d more matched source(s).*\n", len(rep.Simulation.PerSource)-15)
				break
			}
			fmt.Fprintf(&b, "- %s\n", br.Summary)
		}
		b.WriteString("\n")
	}

	// 2. Top Rebuild Blast-Radius Sources
	b.WriteString("## Top Rebuild Blast-Radius Sources\n\n")
	if len(rep.TopBlastRadius) == 0 {
		b.WriteString("No `inputSrcs` found in this derivation closure.\n\n")
	} else {
		b.WriteString("| Source | Direct Drvs | Transitive Impact | Share | Disk Size |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		limit := min(15, len(rep.TopBlastRadius))
		for i := 0; i < limit; i++ {
			br := rep.TopBlastRadius[i]
			sz := "-"
			if br.SizeBytes > 0 {
				sz = humanBytes(br.SizeBytes)
			}
			fmt.Fprintf(&b, "| `%s` | %d | %d / %d | %.1f%% | %s |\n",
				br.SourceName, br.DirectCount, br.AffectedCount, br.TotalDrvs, br.ImpactPct, sz)
		}
		b.WriteString("\n")
		for i := 0; i < min(3, len(rep.TopBlastRadius)); i++ {
			fmt.Fprintf(&b, "- %s\n", rep.TopBlastRadius[i].Summary)
		}
		b.WriteString("\n")
	}

	// 3. Oversized drv.env Variables
	b.WriteString("## Oversized Derivation `env` Variables\n\n")
	if len(rep.OversizedEnvs) == 0 {
		fmt.Fprintf(&b, "No derivation `env` variables >= %s detected.\n\n", humanBytes(int64(rep.OversizedEnvThresh)))
	} else {
		b.WriteString("| Derivation | Env Key | Value Size | `.drv` Size | Preview |\n")
		b.WriteString("| --- | --- | ---: | ---: | --- |\n")
		limit := min(15, len(rep.OversizedEnvs))
		for i := 0; i < limit; i++ {
			oe := rep.OversizedEnvs[i]
			fmt.Fprintf(&b, "| `%s` | `%s` | %s | %s | `%s` |\n",
				oe.DrvName, oe.EnvKey, humanBytes(int64(oe.SizeBytes)), humanBytes(int64(oe.DrvRawBytes)),
				escapeMarkdownCell(oe.Preview))
		}
		b.WriteString("\n")
	}

	// 4. Duplicate Content Across Closure
	b.WriteString("## Duplicate Content\n\n")
	if len(rep.DuplicateContents) == 0 {
		b.WriteString("No duplicate `passAsFile`, `env`, or `inputSrc` payloads detected.\n\n")
	} else {
		b.WriteString("| Kind | Payload Size | Copies | Wasted | Keys / Sample |\n")
		b.WriteString("| --- | ---: | ---: | ---: | --- |\n")
		limit := min(12, len(rep.DuplicateContents))
		for i := 0; i < limit; i++ {
			dc := rep.DuplicateContents[i]
			label := strings.Join(dc.EnvKeys, ", ")
			if label == "" {
				label = fmt.Sprintf("sha256:%s", dc.SHA256)
			}
			fmt.Fprintf(&b, "| `%s` | %s | %d | %s | `%s` |\n",
				dc.Kind, humanBytes(dc.SizeBytes), dc.Occurrences, humanBytes(dc.WastedBytes),
				escapeMarkdownCell(label))
		}
		b.WriteString("\n")
	}

	// 5. Heavy Local inputSrcs
	if len(rep.HeavyInputSrcs) > 0 && rep.Summary.ReadableInputSrcs > 0 {
		b.WriteString("## Heavy Local `inputSrcs`\n\n")
		b.WriteString("| Source | Size | Files | Transitive Drvs |\n")
		b.WriteString("| --- | ---: | ---: | ---: |\n")
		shown := 0
		for _, hs := range rep.HeavyInputSrcs {
			if !hs.Readable || shown >= 10 {
				continue
			}
			shown++
			fmt.Fprintf(&b, "| `%s` | %s | %d | %d (%.1f%%) |\n",
				hs.Name, humanBytes(hs.SizeBytes), hs.FileCount, hs.TransitiveDrvs, hs.ImpactPct)
		}
		b.WriteString("\n")
	}

	// 6. Critical Path & High Fan-In Choke Points
	b.WriteString("## Critical Path & High Fan-In Nodes\n\n")
	if len(rep.CriticalPathNames) > 0 {
		fmt.Fprintf(&b, "- **Longest Chain (%d stages)**: `%s`\n",
			len(rep.CriticalPathNames), strings.Join(rep.CriticalPathNames, " -> "))
	}
	if len(rep.HighFanIn) > 0 {
		b.WriteString("\n| Derivation | Direct Dependents | Transitive Dependents | Share | Depth |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		for i := 0; i < min(10, len(rep.HighFanIn)); i++ {
			fn := rep.HighFanIn[i]
			fmt.Fprintf(&b, "| `%s` | %d | %d | %.1f%% | %d |\n",
				fn.DrvName, fn.DirectDependents, fn.TransitiveDependents, fn.ImpactPct, fn.Depth)
		}
	}
	b.WriteString("\n")

	// 7. Actionable Diagnostics
	b.WriteString("## Diagnostics\n\n")
	if len(rep.Diagnostics) == 0 {
		b.WriteString("No high-impact derivation closure issues detected.\n")
	} else {
		for i, d := range rep.Diagnostics {
			fmt.Fprintf(&b, "%d. **[%s %s] %s** — %s\n", i+1, strings.ToUpper(d.Severity), d.Code, d.Title, d.Detail)
		}
	}

	return b.String()
}

// FormatMermaid renders a valid Mermaid `flowchart LR` highlighting roots, the critical path,
// bloated `.drv` nodes, high fan-in choke points, and top blast-radius `inputSrcs`, bounded
// to at most maxNodes derivation nodes.
func FormatMermaid(rep *Report, maxNodes int) string {
	if rep == nil || rep.Graph == nil || len(rep.Graph.Nodes) == 0 {
		return "flowchart LR\n  empty[\"No derivations found\"]\n"
	}
	if maxNodes <= 0 {
		maxNodes = 40
	}

	rootSet := make(map[string]bool, len(rep.Graph.Roots))
	for _, r := range rep.Graph.Roots {
		rootSet[r] = true
	}
	critSet := make(map[string]bool, len(rep.CriticalPath))
	for _, c := range rep.CriticalPath {
		critSet[c] = true
	}
	bloatedSet := make(map[string]bool, len(rep.OversizedEnvs))
	for _, oe := range rep.OversizedEnvs {
		bloatedSet[oe.DrvPath] = true
	}
	fanInScore := make(map[string]int, len(rep.HighFanIn))
	for _, fn := range rep.HighFanIn {
		fanInScore[fn.DrvPath] = fn.DirectDependents*10 + fn.TransitiveDependents
	}

	allNodes := sortedNodePaths(rep.Graph)
	priority := func(p string) int {
		score := fanInScore[p]
		if rootSet[p] {
			score += 10000
		}
		if critSet[p] {
			score += 6000
		}
		if bloatedSet[p] {
			score += 4000
		}
		score += rep.Graph.Nodes[p].RawSize / 1024
		return score
	}
	sort.Slice(allNodes, func(i, j int) bool {
		pi, pj := priority(allNodes[i]), priority(allNodes[j])
		if pi != pj {
			return pi > pj
		}
		return allNodes[i] < allNodes[j]
	})

	truncated := 0
	if len(allNodes) > maxNodes {
		truncated = len(allNodes) - maxNodes
		allNodes = allNodes[:maxNodes]
	}
	sort.Strings(allNodes)

	selected := make(map[string]bool, len(allNodes))
	idMap := make(map[string]string, len(allNodes))
	for i, p := range allNodes {
		selected[p] = true
		idMap[p] = fmt.Sprintf("d%d", i)
	}

	var b strings.Builder
	b.WriteString("flowchart LR\n")
	b.WriteString("  classDef root fill:#1d4ed8,stroke:#1e3a8a,color:#ffffff,font-weight:bold;\n")
	b.WriteString("  classDef critical fill:#d97706,stroke:#92400e,color:#ffffff;\n")
	b.WriteString("  classDef bloated fill:#dc2626,stroke:#7f1d1d,color:#ffffff;\n")
	b.WriteString("  classDef highfanin fill:#7c3aed,stroke:#4c1d95,color:#ffffff;\n")
	b.WriteString("  classDef src fill:#0f766e,stroke:#115e59,color:#ffffff;\n")

	for _, p := range allNodes {
		drv := rep.Graph.Nodes[p]
		label := fmt.Sprintf("%s (%s)", drv.ShortName(), humanBytes(int64(drv.RawSize)))
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", idMap[p], escapeMermaidLabel(label))
	}

	// Emit derivation -> derivation dependency edges.
	for _, e := range rep.Graph.Edges {
		if !selected[e.From] || !selected[e.To] {
			continue
		}
		arrow := "-->"
		if critSet[e.From] && critSet[e.To] {
			arrow = "==>"
		}
		fmt.Fprintf(&b, "  %s %s %s\n", idMap[e.From], arrow, idMap[e.To])
	}

	// Include top blast-radius inputSrc nodes (up to 5) that connect into selected drvs.
	srcAdded := 0
	for _, br := range rep.TopBlastRadius {
		if srcAdded >= 5 {
			break
		}
		var targets []string
		for _, d := range br.DirectDrvs {
			if selected[d] {
				targets = append(targets, d)
			}
		}
		if len(targets) == 0 {
			continue
		}
		sid := fmt.Sprintf("s%d", srcAdded)
		srcAdded++
		label := fmt.Sprintf("src: %s (%.0f%% blast)", br.SourceName, br.ImpactPct)
		fmt.Fprintf(&b, "  %s([\"%s\"])\n", sid, escapeMermaidLabel(label))
		for _, d := range targets {
			fmt.Fprintf(&b, "  %s -.-> %s\n", idMap[d], sid)
		}
		fmt.Fprintf(&b, "  class %s src;\n", sid)
	}

	// Apply node classes (highest-priority role wins).
	for _, p := range allNodes {
		switch {
		case bloatedSet[p]:
			fmt.Fprintf(&b, "  class %s bloated;\n", idMap[p])
		case rootSet[p]:
			fmt.Fprintf(&b, "  class %s root;\n", idMap[p])
		case critSet[p]:
			fmt.Fprintf(&b, "  class %s critical;\n", idMap[p])
		case fanInScore[p] > 0:
			fmt.Fprintf(&b, "  class %s highfanin;\n", idMap[p])
		}
	}

	if truncated > 0 {
		fmt.Fprintf(&b, "  trunc[\"... +%d more derivation(s) omitted (maxNodes=%d)\"]\n", truncated, maxNodes)
	}
	return b.String()
}

// FormatHTML renders a clean, zero-dependency standalone HTML report displaying headline
// closure KPIs, top rebuild blast-radius sources with percentage bars, oversized `.drv` envs,
// duplicate content waste, heavy local `inputSrcs`, critical-path depth, and high fan-in nodes.
func FormatHTML(rep *Report) string {
	if rep == nil {
		return "<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>nixperf Closure Report</title></head><body><h1>No closure data</h1></body></html>\n"
	}

	var b strings.Builder
	evalLabel := rep.Evaluator
	if evalLabel == "" {
		evalLabel = "closure"
	}

	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	fmt.Fprintf(&b, "<title>nixperf Derivation Closure Report (%s)</title>\n", html.EscapeString(evalLabel))
	b.WriteString("<style>\n")
	b.WriteString(closureHTMLCSS)
	b.WriteString("\n</style>\n</head>\n<body>\n<div class=\"container\">\n")

	// Header
	b.WriteString("<header class=\"header\">\n<div>\n")
	fmt.Fprintf(&b, "<h1>nixperf Derivation Closure Report <span class=\"badge badge-eval\">%s</span></h1>\n", html.EscapeString(evalLabel))
	b.WriteString("<div class=\"meta\">")
	if rep.Timestamp != "" {
		fmt.Fprintf(&b, "<span><strong>Timestamp:</strong> %s</span>", html.EscapeString(rep.Timestamp))
	}
	fmt.Fprintf(&b, "<span><strong>Duration:</strong> %.1f ms</span>", rep.DurationMs)
	if rep.Graph != nil && len(rep.Graph.Roots) > 0 {
		fmt.Fprintf(&b, "<span><strong>Roots:</strong> <code>%s</code></span>", html.EscapeString(StoreBasename(rep.Graph.Roots[0])))
	}
	b.WriteString("</div>\n")
	if len(rep.Command) > 0 {
		fmt.Fprintf(&b, "<div class=\"cmd\"><code>%s</code></div>\n", html.EscapeString(strings.Join(rep.Command, " ")))
	}
	b.WriteString("</div>\n</header>\n")

	// KPI Cards
	b.WriteString("<section class=\"kpis\">\n")
	writeKPICard(&b, "Derivations", fmt.Sprintf("%d", rep.Summary.TotalDrvs), fmt.Sprintf("%d edges, %d CA (%d FOD)", rep.Summary.TotalEdges, rep.Summary.ContentAddressedDrv, rep.Summary.FixedOutputDrvs))
	writeKPICard(&b, "Critical Path Depth", fmt.Sprintf("%d", rep.Summary.CriticalPathDepth), "longest serial .drv chain")
	writeKPICard(&b, "Distinct inputSrcs", fmt.Sprintf("%d", rep.Summary.TotalInputSrcs), humanBytes(rep.Summary.TotalInputSrcBytes)+" readable on disk")
	writeKPICard(&b, "Total .drv ATerm", humanBytes(rep.Summary.TotalDrvRawBytes), fmt.Sprintf("%d oversized env(s) >= %s", rep.Summary.OversizedEnvCount, humanBytes(int64(rep.OversizedEnvThresh))))
	writeKPICard(&b, "Duplicate Waste", humanBytes(rep.Summary.DuplicateWasteBytes), fmt.Sprintf("%d duplicate group(s)", rep.Summary.DuplicateCount))
	b.WriteString("</section>\n")

	// Diagnostics banner
	if len(rep.Diagnostics) > 0 {
		b.WriteString("<section class=\"card\">\n<h2>Actionable Diagnostics</h2>\n<ul class=\"diag-list\">\n")
		for _, d := range rep.Diagnostics {
			sevClass := "sev-low"
			if d.Severity == "high" {
				sevClass = "sev-high"
			} else if d.Severity == "medium" {
				sevClass = "sev-med"
			}
			fmt.Fprintf(&b, "<li><span class=\"badge %s\">%s %s</span> <strong>%s</strong> — %s</li>\n",
				sevClass, html.EscapeString(strings.ToUpper(d.Severity)), html.EscapeString(d.Code),
				html.EscapeString(d.Title), html.EscapeString(d.Detail))
		}
		b.WriteString("</ul>\n</section>\n")
	}

	// Top Rebuild Blast-Radius Sources
	b.WriteString("<section class=\"card\">\n<h2>Top Rebuild Blast-Radius Sources</h2>\n")
	if rep.Simulation != nil && len(rep.Simulation.ChangedPatterns) > 0 {
		fmt.Fprintf(&b, "<p class=\"sim-banner\"><strong>Simulation (<code>%s</code>):</strong> touching %d matched source(s) invalidates <strong>%d / %d derivations (%.1f%%)</strong>.</p>\n",
			html.EscapeString(strings.Join(rep.Simulation.ChangedPatterns, ", ")),
			len(rep.Simulation.MatchedSources), rep.Simulation.CombinedAffectedCount,
			rep.Simulation.TotalDrvs, rep.Simulation.CombinedImpactPct)
	}
	if len(rep.TopBlastRadius) == 0 {
		b.WriteString("<p class=\"muted\">No <code>inputSrcs</code> found in this derivation closure.</p>\n")
	} else {
		b.WriteString("<table>\n<thead><tr><th>Source</th><th class=\"num\">Direct</th><th class=\"num\">Invalidated</th><th>Closure Blast Radius</th><th class=\"num\">Disk Size</th></tr></thead>\n<tbody>\n")
		for _, br := range rep.TopBlastRadius {
			sz := "-"
			if br.SizeBytes > 0 {
				sz = humanBytes(br.SizeBytes)
			}
			pctWidth := br.ImpactPct
			if pctWidth > 100 {
				pctWidth = 100
			}
			fmt.Fprintf(&b, "<tr><td><code>%s</code><div class=\"sub\">%s</div></td><td class=\"num\">%d</td><td class=\"num\">%d / %d</td><td><div class=\"bar-wrap\"><div class=\"bar\" style=\"width:%.1f%%\"></div><span>%.1f%%</span></div></td><td class=\"num\">%s</td></tr>\n",
				html.EscapeString(br.SourceName), html.EscapeString(br.SourcePath),
				br.DirectCount, br.AffectedCount, br.TotalDrvs, pctWidth, br.ImpactPct, html.EscapeString(sz))
		}
		b.WriteString("</tbody>\n</table>\n")
	}
	b.WriteString("</section>\n")

	// Oversized drv.env Variables
	b.WriteString("<section class=\"card\">\n<h2>Oversized Derivation <code>env</code> Variables</h2>\n")
	if len(rep.OversizedEnvs) == 0 {
		fmt.Fprintf(&b, "<p class=\"muted\">No derivation <code>env</code> variables &ge; %s detected.</p>\n",
			html.EscapeString(humanBytes(int64(rep.OversizedEnvThresh))))
	} else {
		b.WriteString("<table>\n<thead><tr><th>Derivation</th><th>Env Key</th><th class=\"num\">Value Size</th><th class=\"num\">.drv Size</th><th>Preview</th></tr></thead>\n<tbody>\n")
		for _, oe := range rep.OversizedEnvs {
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td><code>%s</code></td><td class=\"num\">%s</td><td class=\"num\">%s</td><td class=\"preview\"><code>%s</code></td></tr>\n",
				html.EscapeString(oe.DrvName), html.EscapeString(oe.EnvKey),
				html.EscapeString(humanBytes(int64(oe.SizeBytes))),
				html.EscapeString(humanBytes(int64(oe.DrvRawBytes))),
				html.EscapeString(oe.Preview))
		}
		b.WriteString("</tbody>\n</table>\n")
	}
	b.WriteString("</section>\n")

	// Duplicate Content
	if len(rep.DuplicateContents) > 0 {
		b.WriteString("<section class=\"card\">\n<h2>Duplicate Content Across Closure</h2>\n")
		b.WriteString("<table>\n<thead><tr><th>Kind</th><th class=\"num\">Size</th><th class=\"num\">Copies</th><th class=\"num\">Wasted</th><th>Keys / SHA-256</th></tr></thead>\n<tbody>\n")
		for _, dc := range rep.DuplicateContents {
			label := strings.Join(dc.EnvKeys, ", ")
			if label == "" {
				label = "sha256:" + dc.SHA256
			}
			fmt.Fprintf(&b, "<tr><td><span class=\"badge badge-neutral\">%s</span></td><td class=\"num\">%s</td><td class=\"num\">%d</td><td class=\"num\">%s</td><td><code>%s</code></td></tr>\n",
				html.EscapeString(dc.Kind), html.EscapeString(humanBytes(dc.SizeBytes)),
				dc.Occurrences, html.EscapeString(humanBytes(dc.WastedBytes)), html.EscapeString(label))
		}
		b.WriteString("</tbody>\n</table>\n</section>\n")
	}

	// DAG Critical Path & High Fan-In
	b.WriteString("<section class=\"card\">\n<h2>Critical Path &amp; High Fan-In Choke Points</h2>\n")
	if len(rep.CriticalPathNames) > 0 {
		b.WriteString("<div class=\"chain\">")
		for i, name := range rep.CriticalPathNames {
			if i > 0 {
				b.WriteString("<span class=\"arrow\">&rarr;</span>")
			}
			fmt.Fprintf(&b, "<span class=\"node-pill\">%s</span>", html.EscapeString(name))
		}
		b.WriteString("</div>\n")
	}
	if len(rep.HighFanIn) == 0 {
		b.WriteString("<p class=\"muted\">No shared internal derivation dependencies (all derivations have fan-in 0).</p>\n")
	} else {
		b.WriteString("<table>\n<thead><tr><th>Derivation</th><th class=\"num\">Direct Dependents</th><th class=\"num\">Transitive Dependents</th><th class=\"num\">Impact</th><th class=\"num\">Depth</th></tr></thead>\n<tbody>\n")
		for _, fn := range rep.HighFanIn {
			fmt.Fprintf(&b, "<tr><td><code>%s</code></td><td class=\"num\">%d</td><td class=\"num\">%d</td><td class=\"num\">%.1f%%</td><td class=\"num\">%d</td></tr>\n",
				html.EscapeString(fn.DrvName), fn.DirectDependents, fn.TransitiveDependents, fn.ImpactPct, fn.Depth)
		}
		b.WriteString("</tbody>\n</table>\n")
	}
	b.WriteString("</section>\n")

	b.WriteString("</div>\n</body>\n</html>\n")
	return b.String()
}

func writeKPICard(b *strings.Builder, label, value, sub string) {
	fmt.Fprintf(b, "<div class=\"kpi\"><div class=\"kpi-label\">%s</div><div class=\"kpi-value\">%s</div><div class=\"kpi-sub\">%s</div></div>\n",
		html.EscapeString(label), html.EscapeString(value), html.EscapeString(sub))
}

func escapeMarkdownCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "`", "'")
	return s
}

func escapeMermaidLabel(s string) string {
	s = strings.ReplaceAll(s, "\\", "/")
	s = strings.ReplaceAll(s, "\"", "'")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

const closureHTMLCSS = `
:root {
  --bg: #0f172a;
  --surface: #1e293b;
  --border: #334155;
  --text: #e2e8f0;
  --muted: #94a3b8;
  --accent: #38bdf8;
  --bar: #f59e0b;
  --high: #ef4444;
  --med: #f59e0b;
  --low: #22c55e;
}
@media (prefers-color-scheme: light) {
  :root {
    --bg: #f8fafc;
    --surface: #ffffff;
    --border: #e2e8f0;
    --text: #0f172a;
    --muted: #64748b;
    --accent: #0284c7;
    --bar: #d97706;
  }
}
* { box-sizing: border-box; }
body { margin: 0; font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; background: var(--bg); color: var(--text); line-height: 1.5; }
.container { max-width: 1120px; margin: 0 auto; padding: 24px 20px 48px; }
.header { margin-bottom: 20px; border-bottom: 1px solid var(--border); padding-bottom: 14px; }
h1 { margin: 0 0 8px; font-size: 1.6rem; display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
h2 { margin: 0 0 12px; font-size: 1.15rem; }
.meta { display: flex; gap: 16px; flex-wrap: wrap; color: var(--muted); font-size: 0.9rem; }
.cmd { margin-top: 8px; padding: 8px 10px; background: var(--surface); border: 1px solid var(--border); border-radius: 6px; font-size: 0.85rem; overflow-x: auto; }
code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 0.88em; }
.kpis { display: grid; grid-template-columns: repeat(auto-fit, minmax(185px, 1fr)); gap: 12px; margin-bottom: 20px; }
.kpi { background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 14px; }
.kpi-label { font-size: 0.8rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }
.kpi-value { font-size: 1.5rem; font-weight: 700; margin: 4px 0; color: var(--accent); }
.kpi-sub { font-size: 0.8rem; color: var(--muted); }
.card { background: var(--surface); border: 1px solid var(--border); border-radius: 8px; padding: 16px 18px; margin-bottom: 18px; overflow-x: auto; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 0.75rem; font-weight: 600; }
.badge-eval { background: var(--accent); color: #0f172a; }
.badge-neutral { background: var(--border); color: var(--text); }
.sev-high { background: var(--high); color: #fff; }
.sev-med { background: var(--med); color: #0f172a; }
.sev-low { background: var(--low); color: #0f172a; }
.diag-list { margin: 0; padding-left: 18px; display: flex; flex-direction: column; gap: 8px; }
.sim-banner { padding: 10px 12px; border-left: 4px solid var(--bar); background: rgba(245, 158, 11, 0.12); border-radius: 4px; margin: 0 0 12px; }
table { width: 100%; border-collapse: collapse; font-size: 0.9rem; }
th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid var(--border); vertical-align: top; }
th { color: var(--muted); font-weight: 600; font-size: 0.82rem; text-transform: uppercase; }
.num { text-align: right; white-space: nowrap; }
.sub { color: var(--muted); font-size: 0.78rem; word-break: break-all; }
.preview { max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.muted { color: var(--muted); }
.bar-wrap { position: relative; min-width: 140px; height: 20px; background: rgba(148, 163, 184, 0.2); border-radius: 4px; overflow: hidden; display: flex; align-items: center; padding: 0 6px; }
.bar { position: absolute; left: 0; top: 0; bottom: 0; background: var(--bar); opacity: 0.45; }
.bar-wrap span { position: relative; z-index: 1; font-size: 0.8rem; font-weight: 600; }
.chain { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-bottom: 14px; }
.node-pill { padding: 4px 10px; border-radius: 6px; background: rgba(56, 189, 248, 0.15); border: 1px solid var(--accent); font-family: ui-monospace, monospace; font-size: 0.84rem; }
.arrow { color: var(--muted); font-weight: 700; }
`
