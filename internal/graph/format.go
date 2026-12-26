package graph

import (
	"encoding/json"
	"fmt"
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

// FormatLLM renders a crisp, token-efficient Markdown report tailored for LLM consumption.
func FormatLLM(rep *Report) string {
	if rep == nil {
		return "# Nix Dependency Graph Report\n\nNo graph data.\n"
	}
	var b strings.Builder
	b.WriteString("# Nix Whole-Program Dependency Graph Report\n\n")
	fmt.Fprintf(&b, "- **Repository**: `%s`\n", rep.RootDir)
	fmt.Fprintf(&b, "- **Scanned**: %d `.nix` files (%.1f KiB, %d AST nodes, %d static edges in %.1f ms)\n",
		rep.Summary.TotalFiles, float64(rep.Summary.TotalBytes)/1024.0,
		rep.Summary.TotalASTNodes, rep.Summary.TotalEdges, rep.DurationMs)
	if rep.Summary.ParseErrors > 0 {
		fmt.Fprintf(&b, "- **Parse errors**: %d\n", rep.Summary.ParseErrors)
	}
	if len(rep.Entrypoints) > 0 {
		entryLabel := "Entrypoints"
		if !rep.HasClearEntrypoints {
			entryLabel = "Inferred roots (no top-level flake/default.nix)"
		}
		fmt.Fprintf(&b, "- **%s**: %s\n", entryLabel, formatBacktickList(rep.Entrypoints, 8))
	}
	fmt.Fprintf(&b, "- **Reachability**: %d/%d reachable, %d heavy node(s), %d orphan(s)\n",
		rep.Summary.ReachableFiles, rep.Summary.TotalFiles, rep.Summary.HeavyNodes, rep.Summary.OrphanFiles)
	b.WriteString("\n")

	// 1. Repository Architecture Breakdown
	b.WriteString("## 1. Repository Architecture\n\n")
	b.WriteString("| Node Kind | Files |\n")
	b.WriteString("| --- | ---: |\n")
	kindOrder := []NodeKind{
		NodeFlake, NodeNixOSModule, NodeOverlay, NodePackage, NodeLib, NodeDataLoader, NodeOther,
	}
	for _, k := range kindOrder {
		if cnt := rep.Summary.KindCounts[k]; cnt > 0 {
			fmt.Fprintf(&b, "| `%s` | %d |\n", k, cnt)
		}
	}
	b.WriteString("\n")

	// 2. Top Evaluation-Cost Blame Chains
	b.WriteString("## 2. Evaluation-Cost Blame Chains\n\n")
	if len(rep.BlameChains) == 0 {
		b.WriteString("No heavy evaluation nodes reachable from entrypoints.\n\n")
	} else {
		limit := len(rep.BlameChains)
		if limit > 15 {
			limit = 15
		}
		for i := 0; i < limit; i++ {
			bc := rep.BlameChains[i]
			fmt.Fprintf(&b, "%d. **%s** (`%s`, weight `%d`, %d hop(s)) — %s\n",
				i+1, bc.Target, bc.TargetKind, bc.WeightScore, bc.Hops, strings.Join(bc.HeavyReasons, ", "))
			fmt.Fprintf(&b, "   - Chain: `%s`\n", strings.Join(bc.Chain, " -> "))
		}
		if len(rep.BlameChains) > limit {
			fmt.Fprintf(&b, "\n*...and %d more heavy node blame chain(s).*\n", len(rep.BlameChains)-limit)
		}
		b.WriteString("\n")
	}

	// 3. Diamond Parameterized Imports & Duplicate Nixpkgs Fixpoints
	b.WriteString("## 3. Diamonds & Nixpkgs Fixpoints\n\n")
	if len(rep.Diamonds) == 0 && !rep.NixpkgsFixpoints.HasDuplicate {
		if rep.NixpkgsFixpoints.TotalSites == 0 {
			b.WriteString("No diamond parameterized imports or duplicate Nixpkgs fixpoints detected.\n\n")
		} else {
			fmt.Fprintf(&b, "Single Nixpkgs instantiation detected (%d site in `%s`); no diamond parameterized imports.\n\n",
				rep.NixpkgsFixpoints.TotalSites, rep.NixpkgsFixpoints.Sites[0].File)
		}
	} else {
		if len(rep.Diamonds) > 0 {
			fmt.Fprintf(&b, "### Parameterized Import Diamonds (%d)\n\n", len(rep.Diamonds))
			for _, d := range rep.Diamonds {
				tag := "repeated"
				if d.IsDiamond {
					tag = "diamond"
				}
				fmt.Fprintf(&b, "- **[%s] `%s`** (%d calls from %d caller(s): %s)\n",
					tag, d.Target, d.TotalCalls, len(d.Callers), formatBacktickList(d.Callers, 5))
				for _, p := range d.ReachablePaths {
					fmt.Fprintf(&b, "  - Path: `%s`\n", strings.Join(p, " -> "))
				}
			}
			b.WriteString("\n")
		}

		if rep.NixpkgsFixpoints.TotalSites > 0 || len(rep.NixpkgsFixpoints.LockDuplicates) > 0 {
			fmt.Fprintf(&b, "### Nixpkgs Fixpoints (%d direct import site(s) across %d file(s), %d `flake.lock` duplicate(s))\n\n",
				rep.NixpkgsFixpoints.TotalSites, rep.NixpkgsFixpoints.DistinctFiles, len(rep.NixpkgsFixpoints.LockDuplicates))
			for _, s := range rep.NixpkgsFixpoints.Sites {
				chainNote := ""
				if len(s.Chain) > 1 {
					chainNote = fmt.Sprintf(" (via `%s`)", strings.Join(s.Chain, " -> "))
				}
				fmt.Fprintf(&b, "- `%s:%d`: `import %s`%s\n", s.File, s.Line, s.Target, chainNote)
			}
			for _, ld := range rep.NixpkgsFixpoints.LockDuplicates {
				fmt.Fprintf(&b, "- `flake.lock` (%s): input `%s` locks separate `nixpkgs` via `%s` (`%s`)\n",
					ld.FlakeFile, ld.DirectInput, ld.FollowsPath, ld.RevShort)
			}
			b.WriteString("\n")
		}
	}

	// 4. Cycles & Overlay Chains
	b.WriteString("## 4. Cycles & Overlay Depth\n\n")
	if len(rep.Cycles) == 0 {
		b.WriteString("- **Import cycles**: none detected.\n")
	} else {
		fmt.Fprintf(&b, "- **Import cycles (%d)**:\n", len(rep.Cycles))
		for _, c := range rep.Cycles {
			fmt.Fprintf(&b, "  - `%s` (length %d, SCC size %d)\n", strings.Join(c.Nodes, " -> "), c.Length, c.SCCSize)
		}
	}
	if len(rep.OverlayChains) == 0 {
		b.WriteString("- **Overlay chain depth**: 0 (no overlay chains detected).\n\n")
	} else {
		fmt.Fprintf(&b, "- **Max overlay chain depth**: %d (%d chain(s))\n", rep.MaxOverlayDepth, len(rep.OverlayChains))
		limit := len(rep.OverlayChains)
		if limit > 8 {
			limit = 8
		}
		for i := 0; i < limit; i++ {
			oc := rep.OverlayChains[i]
			fmt.Fprintf(&b, "  - `%s` (depth %d: %d overlay file hop(s), %d stacked, %d extend site(s))\n",
				strings.Join(oc.Nodes, " -> "), oc.Depth, oc.FileChainDepth, oc.StackedOverlays, oc.ExtendSites)
		}
		b.WriteString("\n")
	}

	// 5. Unreachable / Orphan Files
	if rep.HasClearEntrypoints {
		b.WriteString("## 5. Unreachable / Orphan `.nix` Files\n\n")
		if len(rep.Orphans) == 0 {
			b.WriteString("All `.nix` files are statically reachable from repository entrypoints.\n\n")
		} else {
			limit := len(rep.Orphans)
			if limit > 20 {
				limit = 20
			}
			for i := 0; i < limit; i++ {
				b.WriteString("- `" + rep.Orphans[i] + "`\n")
			}
			if len(rep.Orphans) > limit {
				fmt.Fprintf(&b, "- *...and %d more orphan file(s).*\n", len(rep.Orphans)-limit)
			}
			b.WriteString("\n")
		}
	}

	// 6. Actionable Refactor Steps
	b.WriteString("## 6. Actionable Refactor Steps\n\n")
	if len(rep.Actions) == 0 {
		b.WriteString("No high-impact graph-level refactors needed.\n")
	} else {
		for i, act := range rep.Actions {
			fmt.Fprintf(&b, "%d. **[%s] %s** — %s", i+1, strings.ToUpper(act.Priority), act.Title, act.Detail)
			if len(act.Files) > 0 {
				fmt.Fprintf(&b, " (%s)", formatBacktickList(act.Files, 5))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// FormatMermaid renders a valid Mermaid `flowchart LR` highlighting entrypoints, heavy/hot nodes,
// diamond targets, cycle members, and orphans, bounded to maxNodes nodes.
func FormatMermaid(rep *Report, maxNodes int) string {
	if rep == nil || len(rep.Nodes) == 0 {
		return "flowchart LR\n  empty[\"No .nix files found\"]\n"
	}
	if maxNodes <= 0 {
		maxNodes = 40
	}

	// Classify special node roles for both priority selection and styling.
	entrySet := make(map[string]bool, len(rep.Entrypoints))
	for _, ep := range rep.Entrypoints {
		entrySet[ep] = true
	}
	cycleSet := make(map[string]bool)
	for _, c := range rep.Cycles {
		for _, n := range c.Nodes {
			cycleSet[n] = true
		}
	}
	diamondSet := make(map[string]bool)
	for _, d := range rep.Diamonds {
		diamondSet[d.Target] = true
	}
	blamePathSet := make(map[string]bool)
	for _, bc := range rep.BlameChains {
		for _, p := range bc.Chain {
			blamePathSet[p] = true
		}
	}
	orphanSet := make(map[string]bool, len(rep.Orphans))
	for _, o := range rep.Orphans {
		orphanSet[o] = true
	}

	// Rank nodes so truncation preserves the highest-signal architecture & hotspots.
	ranked := append([]*Node(nil), rep.Nodes...)
	nodePriority := func(n *Node) int {
		score := n.Metrics.WeightScore*10 + (n.InDegree+n.OutDegree)*3
		if entrySet[n.Path] {
			score += 10000
		}
		if cycleSet[n.Path] {
			score += 8000
		}
		if diamondSet[n.Path] {
			score += 6000
		}
		if n.Metrics.IsHeavy() {
			score += 4000
		}
		if blamePathSet[n.Path] {
			score += 2000
		}
		return score
	}
	sort.Slice(ranked, func(i, j int) bool {
		pi, pj := nodePriority(ranked[i]), nodePriority(ranked[j])
		if pi != pj {
			return pi > pj
		}
		return ranked[i].Path < ranked[j].Path
	})

	truncated := false
	if len(ranked) > maxNodes {
		ranked = ranked[:maxNodes]
		truncated = true
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].Path < ranked[j].Path
	})

	selected := make(map[string]string, len(ranked))
	for i, n := range ranked {
		selected[n.Path] = fmt.Sprintf("n%d", i)
	}

	var b strings.Builder
	b.WriteString("flowchart LR\n")
	if truncated {
		fmt.Fprintf(&b, "  %%%% Showing top %d of %d .nix files\n", len(ranked), len(rep.Nodes))
	}

	// Style classes.
	b.WriteString("  classDef entry fill:#1d4ed8,stroke:#1e3a8a,color:#ffffff,stroke-width:2px\n")
	b.WriteString("  classDef hot fill:#dc2626,stroke:#991b1b,color:#ffffff,stroke-width:2px\n")
	b.WriteString("  classDef cycle fill:#7c3aed,stroke:#5b21b6,color:#ffffff,stroke-width:2px\n")
	b.WriteString("  classDef diamond fill:#d97706,stroke:#92400e,color:#ffffff,stroke-width:2px\n")
	b.WriteString("  classDef orphan fill:#64748b,stroke:#475569,color:#ffffff,stroke-dasharray: 5 5\n")

	// Emit node declarations.
	for _, n := range ranked {
		id := selected[n.Path]
		label := mermaidLabel(n)
		fmt.Fprintf(&b, "  %s[\"%s\"]\n", id, label)
	}

	// Emit deduplicated edges among selected nodes.
	type edgePair struct {
		from string
		to   string
	}
	bestEdge := make(map[edgePair]Edge)
	for _, e := range rep.Edges {
		if _, ok := selected[e.From]; !ok {
			continue
		}
		if _, ok := selected[e.To]; !ok {
			continue
		}
		ep := edgePair{from: e.From, to: e.To}
		if prev, exists := bestEdge[ep]; !exists || edgeKindPriority(e.Kind) > edgeKindPriority(prev.Kind) {
			bestEdge[ep] = e
		}
	}
	pairs := make([]edgePair, 0, len(bestEdge))
	for ep := range bestEdge {
		pairs = append(pairs, ep)
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].from != pairs[j].from {
			return pairs[i].from < pairs[j].from
		}
		return pairs[i].to < pairs[j].to
	})
	for _, ep := range pairs {
		e := bestEdge[ep]
		fmt.Fprintf(&b, "  %s -->|%s| %s\n", selected[e.From], mermaidEdgeLabel(e.Kind), selected[e.To])
	}

	// Apply style classes (highest priority class wins per node).
	for _, n := range ranked {
		id := selected[n.Path]
		switch {
		case cycleSet[n.Path]:
			fmt.Fprintf(&b, "  class %s cycle\n", id)
		case n.Metrics.IsHeavy():
			fmt.Fprintf(&b, "  class %s hot\n", id)
		case diamondSet[n.Path]:
			fmt.Fprintf(&b, "  class %s diamond\n", id)
		case entrySet[n.Path]:
			fmt.Fprintf(&b, "  class %s entry\n", id)
		case orphanSet[n.Path]:
			fmt.Fprintf(&b, "  class %s orphan\n", id)
		}
	}

	return b.String()
}

func mermaidLabel(n *Node) string {
	path := escapeMermaid(n.Path)
	meta := string(n.Kind)
	if n.Metrics.IsHeavy() {
		meta = fmt.Sprintf("%s | w=%d", meta, n.Metrics.WeightScore)
	}
	return fmt.Sprintf("%s (%s)", path, escapeMermaid(meta))
}

func escapeMermaid(s string) string {
	s = strings.ReplaceAll(s, "\"", "'")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

func mermaidEdgeLabel(k EdgeKind) string {
	switch k {
	case EdgeImport:
		return "import"
	case EdgeImportParam:
		return "import param"
	case EdgeCallPackage:
		return "callPackage"
	case EdgeModuleImport:
		return "module"
	case EdgeDirLoad:
		return "dir"
	case EdgeOverlay:
		return "overlay"
	case EdgePathRef:
		return "path"
	default:
		return string(k)
	}
}

func formatBacktickList(items []string, max int) string {
	if len(items) == 0 {
		return ""
	}
	limit := len(items)
	if max > 0 && limit > max {
		limit = max
	}
	parts := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		parts = append(parts, "`"+items[i]+"`")
	}
	if len(items) > limit {
		parts = append(parts, fmt.Sprintf("+%d more", len(items)-limit))
	}
	return strings.Join(parts, ", ")
}
