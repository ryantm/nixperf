package closure

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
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
		brNameCounts := countBlastRadiusNames(rep.TopBlastRadius[:limit])
		for i := 0; i < limit; i++ {
			br := rep.TopBlastRadius[i]
			sz := "-"
			if br.SizeBytes > 0 {
				sz = humanBytes(br.SizeBytes)
			}
			label := disambiguateStoreLabel(br.SourceName, br.SourcePath, brNameCounts)
			fmt.Fprintf(&b, "| `%s` | %d | %d / %d | %.1f%% | %s |\n",
				label, br.DirectCount, br.AffectedCount, br.TotalDrvs, br.ImpactPct, sz)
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
		var displayed []InputSrcInfo
		for _, hs := range rep.HeavyInputSrcs {
			if !hs.Readable || len(displayed) >= 10 {
				continue
			}
			displayed = append(displayed, hs)
		}
		hsNameCounts := countHeavyInputSrcNames(displayed)
		for _, hs := range displayed {
			label := disambiguateStoreLabel(hs.Name, hs.Path, hsNameCounts)
			fmt.Fprintf(&b, "| `%s` | %s | %d | %d (%.1f%%) |\n",
				label, humanBytes(hs.SizeBytes), hs.FileCount, hs.TransitiveDrvs, hs.ImpactPct)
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
	brNameCounts := countBlastRadiusNames(rep.TopBlastRadius)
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
		srcLabel := disambiguateStoreLabel(br.SourceName, br.SourcePath, brNameCounts)
		label := fmt.Sprintf("src: %s (%.0f%% blast)", srcLabel, br.ImpactPct)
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
		return report.RenderPage(report.HTMLPage{
			Title:    "nixperf Closure Report",
			NoScript: true,
			Sections: []report.HTMLSection{
				{Title: "No closure data", BodyHTML: "<p class=\"muted\">No derivation closure data was provided.</p>"},
			},
		})
	}

	evalLabel := rep.Evaluator
	if evalLabel == "" {
		evalLabel = "closure"
	}

	var meta strings.Builder
	meta.WriteString("<div class=\"meta\">")
	if rep.Timestamp != "" {
		fmt.Fprintf(&meta, "<span><strong>Timestamp:</strong> %s</span>", report.EscapeHTML(rep.Timestamp))
	}
	fmt.Fprintf(&meta, "<span><strong>Duration:</strong> %.1f ms</span>", rep.DurationMs)
	if rep.Graph != nil && len(rep.Graph.Roots) > 0 {
		fmt.Fprintf(&meta, "<span><strong>Roots:</strong> <code>%s</code></span>", report.EscapeHTML(StoreBasename(rep.Graph.Roots[0])))
	}
	meta.WriteString("</div>\n")
	if len(rep.Command) > 0 {
		fmt.Fprintf(&meta, "<div class=\"cmd\"><code>%s</code></div>\n", report.EscapeHTML(strings.Join(rep.Command, " ")))
	}

	kpis := []report.HTMLKPI{
		{
			Label: "Derivations",
			Value: fmt.Sprintf("%d", rep.Summary.TotalDrvs),
			Sub:   fmt.Sprintf("%d edges, %d CA (%d FOD)", rep.Summary.TotalEdges, rep.Summary.ContentAddressedDrv, rep.Summary.FixedOutputDrvs),
			Tone:  "accent",
		},
		{
			Label: "Critical Path Depth",
			Value: fmt.Sprintf("%d", rep.Summary.CriticalPathDepth),
			Sub:   "longest serial .drv chain",
			Tone:  "accent",
		},
		{
			Label: "Distinct inputSrcs",
			Value: fmt.Sprintf("%d", rep.Summary.TotalInputSrcs),
			Sub:   humanBytes(rep.Summary.TotalInputSrcBytes) + " readable on disk",
			Tone:  "accent",
		},
		{
			Label: "Total .drv ATerm",
			Value: humanBytes(rep.Summary.TotalDrvRawBytes),
			Sub:   fmt.Sprintf("%d oversized env(s) >= %s", rep.Summary.OversizedEnvCount, humanBytes(int64(rep.OversizedEnvThresh))),
			Tone:  closureCountTone(rep.Summary.OversizedEnvCount),
		},
		{
			Label: "Duplicate Waste",
			Value: humanBytes(rep.Summary.DuplicateWasteBytes),
			Sub:   fmt.Sprintf("%d duplicate group(s)", rep.Summary.DuplicateCount),
			Tone:  closureCountTone(rep.Summary.DuplicateCount),
		},
	}

	var sections []report.HTMLSection

	// Diagnostics banner
	if len(rep.Diagnostics) > 0 {
		var db strings.Builder
		db.WriteString("<ul class=\"diag-list\">\n")
		for _, d := range rep.Diagnostics {
			tone := "good"
			if d.Severity == "high" {
				tone = "bad"
			} else if d.Severity == "medium" {
				tone = "warn"
			}
			fmt.Fprintf(&db, "<li>%s <strong>%s</strong> — %s</li>\n",
				report.RenderBadge(report.HTMLBadge{Text: strings.ToUpper(d.Severity) + " " + d.Code, Tone: tone}),
				report.EscapeHTML(d.Title), report.EscapeHTML(d.Detail))
		}
		db.WriteString("</ul>\n")
		sections = append(sections, report.HTMLSection{
			ID:       "diagnostics",
			Title:    "Actionable Diagnostics",
			BodyHTML: db.String(),
		})
	}

	// Top Rebuild Blast-Radius Sources
	var brb strings.Builder
	if rep.Simulation != nil && len(rep.Simulation.ChangedPatterns) > 0 {
		fmt.Fprintf(&brb, "<p class=\"sim-banner\"><strong>Simulation (<code>%s</code>):</strong> touching %d matched source(s) invalidates <strong>%d / %d derivations (%.1f%%)</strong>.</p>\n",
			report.EscapeHTML(strings.Join(rep.Simulation.ChangedPatterns, ", ")),
			len(rep.Simulation.MatchedSources), rep.Simulation.CombinedAffectedCount,
			rep.Simulation.TotalDrvs, rep.Simulation.CombinedImpactPct)
	}
	if len(rep.TopBlastRadius) == 0 {
		brb.WriteString("<p class=\"muted\">No <code>inputSrcs</code> found in this derivation closure.</p>\n")
	} else {
		brNameCounts := countBlastRadiusNames(rep.TopBlastRadius)
		brb.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Source</th><th class=\"num\">Direct</th><th class=\"num\">Invalidated</th><th>Closure Blast Radius</th><th class=\"num\">Disk Size</th></tr></thead>\n<tbody>\n")
		for _, br := range rep.TopBlastRadius {
			sz := "-"
			if br.SizeBytes > 0 {
				sz = humanBytes(br.SizeBytes)
			}
			pctWidth := br.ImpactPct
			if pctWidth > 100 {
				pctWidth = 100
			}
			srcLabel := disambiguateStoreLabel(br.SourceName, br.SourcePath, brNameCounts)
			fmt.Fprintf(&brb, "<tr><td><code>%s</code><div class=\"sub\">%s</div></td><td class=\"num\">%d</td><td class=\"num\">%d / %d</td><td><div class=\"bar-wrap\"><div class=\"bar\" style=\"width:%.1f%%\"></div><span>%.1f%%</span></div></td><td class=\"num\">%s</td></tr>\n",
				report.EscapeHTML(srcLabel), report.EscapeHTML(br.SourcePath),
				br.DirectCount, br.AffectedCount, br.TotalDrvs, pctWidth, br.ImpactPct, report.EscapeHTML(sz))
		}
		brb.WriteString("</tbody>\n</table></div>\n")
	}
	sections = append(sections, report.HTMLSection{
		ID:       "blast-radius",
		Title:    "Top Rebuild Blast-Radius Sources",
		BodyHTML: brb.String(),
	})

	// Oversized drv.env Variables
	var oeb strings.Builder
	if len(rep.OversizedEnvs) == 0 {
		fmt.Fprintf(&oeb, "<p class=\"muted\">No derivation <code>env</code> variables &ge; %s detected.</p>\n",
			report.EscapeHTML(humanBytes(int64(rep.OversizedEnvThresh))))
	} else {
		oeb.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Derivation</th><th>Env Key</th><th class=\"num\">Value Size</th><th class=\"num\">.drv Size</th><th>Preview</th></tr></thead>\n<tbody>\n")
		for _, oe := range rep.OversizedEnvs {
			fmt.Fprintf(&oeb, "<tr><td><code>%s</code></td><td><code>%s</code></td><td class=\"num\">%s</td><td class=\"num\">%s</td><td class=\"preview\"><code>%s</code></td></tr>\n",
				report.EscapeHTML(oe.DrvName), report.EscapeHTML(oe.EnvKey),
				report.EscapeHTML(humanBytes(int64(oe.SizeBytes))),
				report.EscapeHTML(humanBytes(int64(oe.DrvRawBytes))),
				report.EscapeHTML(oe.Preview))
		}
		oeb.WriteString("</tbody>\n</table></div>\n")
	}
	sections = append(sections, report.HTMLSection{
		ID:        "oversized-envs",
		Title:     "Oversized Derivation env Variables",
		TitleHTML: "Oversized Derivation <code>env</code> Variables",
		BodyHTML:  oeb.String(),
	})

	// Duplicate Content
	if len(rep.DuplicateContents) > 0 {
		var dcb strings.Builder
		dcb.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Kind</th><th class=\"num\">Size</th><th class=\"num\">Copies</th><th class=\"num\">Wasted</th><th>Keys / SHA-256</th></tr></thead>\n<tbody>\n")
		for _, dc := range rep.DuplicateContents {
			label := strings.Join(dc.EnvKeys, ", ")
			if label == "" {
				label = "sha256:" + dc.SHA256
			}
			fmt.Fprintf(&dcb, "<tr><td>%s</td><td class=\"num\">%s</td><td class=\"num\">%d</td><td class=\"num\">%s</td><td><code>%s</code></td></tr>\n",
				report.RenderBadge(report.HTMLBadge{Text: dc.Kind}),
				report.EscapeHTML(humanBytes(dc.SizeBytes)),
				dc.Occurrences, report.EscapeHTML(humanBytes(dc.WastedBytes)), report.EscapeHTML(label))
		}
		dcb.WriteString("</tbody>\n</table></div>\n")
		sections = append(sections, report.HTMLSection{
			ID:       "duplicates",
			Title:    "Duplicate Content Across Closure",
			BodyHTML: dcb.String(),
		})
	}

	// DAG Critical Path & High Fan-In
	var cpb strings.Builder
	if len(rep.CriticalPathNames) > 0 {
		cpb.WriteString("<div class=\"chain\">")
		for i, name := range rep.CriticalPathNames {
			if i > 0 {
				cpb.WriteString("<span class=\"arrow\">&rarr;</span>")
			}
			fmt.Fprintf(&cpb, "<span class=\"node-pill\">%s</span>", report.EscapeHTML(name))
		}
		cpb.WriteString("</div>\n")
	}
	if len(rep.HighFanIn) == 0 {
		cpb.WriteString("<p class=\"muted\">No shared internal derivation dependencies (all derivations have fan-in 0).</p>\n")
	} else {
		cpb.WriteString("<div class=\"table-wrap\"><table class=\"data-table\">\n<thead><tr><th>Derivation</th><th class=\"num\">Direct Dependents</th><th class=\"num\">Transitive Dependents</th><th class=\"num\">Impact</th><th class=\"num\">Depth</th></tr></thead>\n<tbody>\n")
		for _, fn := range rep.HighFanIn {
			fmt.Fprintf(&cpb, "<tr><td><code>%s</code></td><td class=\"num\">%d</td><td class=\"num\">%d</td><td class=\"num\">%.1f%%</td><td class=\"num\">%d</td></tr>\n",
				report.EscapeHTML(fn.DrvName), fn.DirectDependents, fn.TransitiveDependents, fn.ImpactPct, fn.Depth)
		}
		cpb.WriteString("</tbody>\n</table></div>\n")
	}
	sections = append(sections, report.HTMLSection{
		ID:       "critical-path",
		Title:    "Critical Path & High Fan-In Choke Points",
		BodyHTML: cpb.String(),
	})

	return report.RenderPage(report.HTMLPage{
		Title:    fmt.Sprintf("nixperf Derivation Closure Report (%s)", evalLabel),
		Badges:   []report.HTMLBadge{{Text: evalLabel, Tone: "accent"}},
		MetaHTML: meta.String(),
		KPIs:     kpis,
		Sections: sections,
		NoScript: true,
		ExtraCSS: closureHTMLCSS,
		Footer:   "Generated by nixperf · Standalone Derivation Closure Report (zero external dependencies)",
	})
}

func closureCountTone(n int) string {
	if n > 0 {
		return "warn"
	}
	return "accent"
}

func countBlastRadiusNames(entries []SourceBlastRadius) map[string]int {
	counts := make(map[string]int, len(entries))
	for _, e := range entries {
		counts[e.SourceName]++
	}
	return counts
}

func countHeavyInputSrcNames(entries []InputSrcInfo) map[string]int {
	counts := make(map[string]int, len(entries))
	for _, e := range entries {
		counts[e.Name]++
	}
	return counts
}

// storeHashPrefix extracts the 8-character Nix store hash prefix from a path whose basename
// starts with `<32-char-nixbase32-hash>-<name>`, returning "" if none is present.
func storeHashPrefix(p string) string {
	base := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		base = p[idx+1:]
	}
	if len(base) > 33 && base[32] == '-' {
		for i := 0; i < 32; i++ {
			c := base[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')) {
				return ""
			}
		}
		return base[:8]
	}
	return ""
}

// disambiguateStoreLabel prefixes `<8-char-hash>-` when multiple rows share the exact same basename.
func disambiguateStoreLabel(name, fullPath string, counts map[string]int) string {
	if counts[name] > 1 {
		if h := storeHashPrefix(fullPath); h != "" {
			return h + "-" + name
		}
	}
	return name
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
.diag-list { margin: 0; padding-left: 18px; display: flex; flex-direction: column; gap: 8px; }
.sim-banner { padding: 10px 12px; border-left: 4px solid var(--warn); background: var(--warn-bg); border-radius: 4px; margin: 0 0 12px; }
.sub { color: var(--muted); font-size: 0.78rem; word-break: break-all; }
.preview { max-width: 340px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.bar-wrap { position: relative; min-width: 140px; height: 20px; background: var(--surface-2); border-radius: 4px; overflow: hidden; display: flex; align-items: center; padding: 0 6px; }
.bar { position: absolute; left: 0; top: 0; bottom: 0; background: var(--warn); opacity: 0.45; }
.bar-wrap span { position: relative; z-index: 1; font-size: 0.8rem; font-weight: 600; }
.chain { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin-bottom: 14px; }
.node-pill { padding: 4px 10px; border-radius: 6px; background: var(--accent-bg); border: 1px solid var(--accent); font-family: ui-monospace, monospace; font-size: 0.84rem; }
.arrow { color: var(--muted); font-weight: 700; }
`
