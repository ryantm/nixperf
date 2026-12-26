package profile

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// FormatJSON returns pretty-printed JSON of ProfileResult.
func FormatJSON(r *ProfileResult) (string, error) {
	return report.MarshalJSON(r)
}

// FormatLLM renders a compact, structured, LLM-digestible Markdown trace report.
func FormatLLM(r *ProfileResult) string {
	var b strings.Builder
	b.WriteString("# Nix Evaluation Performance Trace\n\n")

	if r.OOMKilled {
		fmt.Fprintf(&b, "> **OOM KILLED (Exit %d)**: Evaluation process was terminated due to memory exhaustion.\n", r.ExitCode)
		fmt.Fprintf(&b, "> - **Observed Peak RSS**: %.1f MiB over %.1f ms", bytesToMiB(r.Process.PeakRSSBytes), r.WallMs)
		if len(r.MemoryTimeline) >= 2 {
			rate := memoryGrowthRateMiBPerSec(r.MemoryTimeline)
			fmt.Fprintf(&b, " (%d live `/proc` RSS samples, avg growth %+.1f MiB/s)", len(r.MemoryTimeline), rate)
		}
		b.WriteString("\n> - **Partial telemetry preserved**: Check live RSS timeline, partial flamegraph (if flushed), and run `nixperf lint` to find quadratic `//` / `++` loops, infinite recursion, repeated `import nixpkgs`, or unfiltered `./.` store copies.\n\n")
	} else if r.ExitCode != 0 {
		fmt.Fprintf(&b, "> **Warning**: Nix evaluation exited with code `%d`.\n", r.ExitCode)
		if r.StderrPreview != "" {
			fmt.Fprintf(&b, "> ```\n> %s\n> ```\n\n", strings.ReplaceAll(r.StderrPreview, "\n", "\n> "))
		}
	}

	if r.Evaluator != "" && r.Evaluator != "nix" {
		fmt.Fprintf(&b, "- **Evaluator**: `%s` (`%s`)\n", r.Evaluator, r.NixVersion)
	} else {
		fmt.Fprintf(&b, "- **Nix**: `%s`\n", r.NixVersion)
	}
	fmt.Fprintf(&b, "- **Command**: `%s`\n", strings.Join(r.Command, " "))
	if r.MultiRun != nil {
		fmt.Fprintf(&b, "- **Runs**: %d (median wall %.1f ms, range %.1f–%.1f ms; median peak RSS %.1f MiB)\n",
			r.MultiRun.Runs, r.MultiRun.MedianWallMs, r.MultiRun.MinWallMs, r.MultiRun.MaxWallMs,
			bytesToMiB(r.MultiRun.MedianPeakRSS))
	}
	b.WriteString("\n")

	// 1. Headline Resource & Evaluator Metrics
	b.WriteString("## 1. Headline Metrics\n\n")
	b.WriteString("| Metric | Value | Notes |\n")
	b.WriteString("| --- | ---: | --- |\n")
	fmt.Fprintf(&b, "| Wall Time | %.1f ms | User CPU %.1f ms, Sys CPU %.1f ms |\n",
		r.WallMs, r.Process.UserCPUMs, r.Process.SysCPUMs)
	rssNote := "Live OS resident memory high-water mark"
	if len(r.MemoryTimeline) >= 2 {
		rssNote = fmt.Sprintf("Live OS high-water mark (%d `/proc` samples, avg %+.1f MiB/s)",
			len(r.MemoryTimeline), memoryGrowthRateMiBPerSec(r.MemoryTimeline))
	}
	if r.OOMKilled {
		rssNote += " — **OOM KILLED**"
	}
	fmt.Fprintf(&b, "| Peak RSS | %.1f MiB | %s |\n",
		bytesToMiB(r.Process.PeakRSSBytes), rssNote)
	if r.NixStats != nil {
		s := r.NixStats
		d := r.Derived
		fmt.Fprintf(&b, "| Eval CPU / GC | %.1f ms / %.1f ms (%.1f%% GC) | %d GC cycles |\n",
			d.EvalCPUMs, d.GCTimeMs, d.GCFraction*100, d.GCCycles)
		churnNote := ""
		if r.Process.PeakRSSBytes > 0 {
			churnNote = fmt.Sprintf("%.2fx Peak RSS", float64(d.GCTotalBytes)/float64(r.Process.PeakRSSBytes))
		}
		fmt.Fprintf(&b, "| GC Total Allocated | %.1f MiB | %s |\n", bytesToMiB(d.GCTotalBytes), churnNote)
		fmt.Fprintf(&b, "| Thunks / Exprs | %s / %s | Avoided: %s |\n",
			fmtInt(s.NrThunks), fmtInt(s.NrExprs), fmtInt(s.NrAvoided))
		fmt.Fprintf(&b, "| Function / PrimOp Calls | %s / %s | Dynamic lookups: %s |\n",
			fmtInt(s.NrFunctionCalls), fmtInt(s.NrPrimOpCalls), fmtInt(s.NrLookups))
		fmt.Fprintf(&b, "| AttrSet `//` Updates | %s ops (%s values copied) | Avg %.1f values copied/op |\n",
			fmtInt(s.NrOpUpdates), fmtInt(s.NrOpUpdateValuesCopied), d.OpUpdateCopyRatio)
		fmt.Fprintf(&b, "| List `++` Concats | %s ops (%s elems, %.1f MiB) | Avg %.1f elems/concat |\n",
			fmtInt(s.List.Concats), fmtInt(s.List.Elements), bytesToMiB(s.List.Bytes), d.AvgListConcatElements)
		if s.NrFibersSpawned > 0 {
			fmt.Fprintf(&b, "| Parallel Fibers | %s spawned (max live %s) | Thunks awaited: %s (wait %.1f ms) |\n",
				fmtInt(s.NrFibersSpawned), fmtInt(s.MaxLiveFibers), fmtInt(s.NrThunksAwaited), s.WaitingTime*1000.0)
		}
	}
	b.WriteString("\n")

	// 2. Detected Runtime Bottlenecks
	b.WriteString("## 2. Detected Runtime Bottlenecks\n\n")
	if len(r.Anomalies) == 0 {
		b.WriteString("No major runtime anomalies triggered automatic thresholds.\n\n")
	} else {
		for _, an := range r.Anomalies {
			docsURL := an.DocsURL
			if docsURL == "" && an.Code != "" {
				docsURL = AnomalyDocURL(an.Code)
			}
			fmt.Fprintf(&b, "- **[%s] [`%s`](%s) %s**\n", strings.ToUpper(an.Severity), an.Code, docsURL, an.Title)
			fmt.Fprintf(&b, "  - *Evidence*: %s\n", an.Evidence)
			fmt.Fprintf(&b, "  - *Action*: %s\n", an.Suggestion)
		}
		b.WriteString("\n")
	}

	// 3. Memory Allocation Breakdown
	if r.NixStats != nil && r.Derived.StructuredBytesTotal > 0 {
		s := r.NixStats
		tot := float64(r.Derived.StructuredBytesTotal)
		b.WriteString("## 3. Memory Allocation Breakdown\n\n")
		b.WriteString("| Bucket | Bytes | Share | Count / Elements |\n")
		b.WriteString("| --- | ---: | ---: | --- |\n")
		fmt.Fprintf(&b, "| Values | %.2f MiB | %.1f%% | %s values |\n", bytesToMiB(s.Values.Bytes), 100*float64(s.Values.Bytes)/tot, fmtInt(s.Values.Number))
		fmt.Fprintf(&b, "| AttrSets (`sets`) | %.2f MiB | %.1f%% | %s sets, %s bindings |\n", bytesToMiB(s.Sets.Bytes), 100*float64(s.Sets.Bytes)/tot, fmtInt(s.Sets.Number), fmtInt(s.Sets.Elements))
		fmt.Fprintf(&b, "| Lists (`list`) | %.2f MiB | %.1f%% | %s elements, %s concats |\n", bytesToMiB(s.List.Bytes), 100*float64(s.List.Bytes)/tot, fmtInt(s.List.Elements), fmtInt(s.List.Concats))
		fmt.Fprintf(&b, "| Closure Envs (`envs`) | %.2f MiB | %.1f%% | %s envs, %s slots |\n", bytesToMiB(s.Envs.Bytes), 100*float64(s.Envs.Bytes)/tot, fmtInt(s.Envs.Number), fmtInt(s.Envs.Elements))
		fmt.Fprintf(&b, "| Symbols | %.2f MiB | %.1f%% | %s symbols |\n\n", bytesToMiB(s.Symbols.Bytes), 100*float64(s.Symbols.Bytes)/tot, fmtInt(s.Symbols.Number))
	}

	if r.IetsStats != nil {
		is := r.IetsStats
		b.WriteString("## 3b. `iets` Bump-Arena & Store-Add Telemetry\n\n")
		fmt.Fprintf(&b, "- **Arena allocated**: %.2f MiB (mapped %.1f MiB) | **Compile**: %.2f ms (IR %s bytes) | **Files**: %d | **Drvs**: %d | **Profile mode**: `%s`\n\n",
			bytesToMiB(is.ArenaBytes), bytesToMiB(is.ArenaMappedBytes), is.CompileMs, fmtInt(is.IRSize), is.Files, is.Drvs, is.ProfileMode)
		if len(is.TopBuckets) > 0 {
			b.WriteString("| Arena Object Kind | Count | Bytes | Share |\n")
			b.WriteString("| --- | ---: | ---: | ---: |\n")
			totA := float64(max(int64(1), is.ArenaBytes))
			for _, bk := range is.TopBuckets[:min(10, len(is.TopBuckets))] {
				fmt.Fprintf(&b, "| `%s` | %s | %.2f MiB | %.1f%% |\n",
					bk.Kind, fmtInt(bk.Count), bytesToMiB(bk.Bytes), 100.0*float64(bk.Bytes)/totA)
			}
			b.WriteString("\n")
		}
		if len(is.StoreAdds) > 0 {
			fmt.Fprintf(&b, "### Store Additions (`IETS_EVENTS=store`: %d adds, %.2f MiB total)\n\n",
				len(is.StoreAdds), bytesToMiB(is.TotalStoreAddBytes))
			b.WriteString("| Kind | Size | Source | At |\n")
			b.WriteString("| --- | ---: | --- | --- |\n")
			for _, sa := range is.StoreAdds[:min(8, len(is.StoreAdds))] {
				fmt.Fprintf(&b, "| `%s` | %.2f KiB | `%s` | `%s` |\n",
					sa.Kind, float64(sa.Size)/1024.0, sa.From, sa.At)
			}
			b.WriteString("\n")
		}
	}

	// 4. Flamegraph Hotspots & User-Code Boundary Attribution
	if r.Flamegraph != nil && r.Flamegraph.TotalSamples > 0 {
		fg := r.Flamegraph
		modeNote := fmt.Sprintf("%d Hz sampling", fg.Frequency)
		if fg.Frequency == 0 || fg.ResampledExact {
			modeNote = "exact every-call sampling (freq=0)"
		}
		fmt.Fprintf(&b, "## 4. Call-Stack Hotspots (%s samples, %s)\n\n", fmtInt(fg.TotalSamples), modeNote)

		if len(fg.UserHotspots) > 0 {
			b.WriteString("### User-Code Hotspots (Boundary-Attributed)\n")
			b.WriteString("*Samples spent in nixpkgs/store callees are attributed back to the deepest caller in your workspace.*\n\n")
			for i, h := range fg.UserHotspots[:min(10, len(fg.UserHotspots))] {
				fmt.Fprintf(&b, "%d. **`%s`** — **%.1f%% boundary** (incl %.1f%%, self %.1f%%)\n",
					i+1, h.Display, h.BoundaryPct, h.InclPct, h.SelfPct)
				if h.Snippet != "" {
					fmt.Fprintf(&b, "   - Code: `%s`\n", h.Snippet)
				}
				if len(h.TopCallees) > 0 {
					fmt.Fprintf(&b, "   - Calls into: %s\n", strings.Join(h.TopCallees, ", "))
				}
			}
			b.WriteString("\n")
		}

		if len(fg.TopSelf) > 0 {
			b.WriteString("### Top Self-Time Frames\n\n")
			b.WriteString("| Frame | Scope | Self % | Incl % | Source |\n")
			b.WriteString("| --- | --- | ---: | ---: | --- |\n")
			for _, h := range fg.TopSelf[:min(10, len(fg.TopSelf))] {
				snip := strings.ReplaceAll(h.Snippet, "|", "\\|")
				if len(snip) > 60 {
					snip = snip[:57] + "..."
				}
				fmt.Fprintf(&b, "| `%s` | %s | %.1f%% | %.1f%% | `%s` |\n",
					h.Display, h.Scope, h.SelfPct, h.InclPct, snip)
			}
			b.WriteString("\n")
		}

		if len(fg.TopCallPaths) > 0 {
			b.WriteString("### Top Hot Call Paths (Recursion-Collapsed)\n\n")
			for i, cp := range fg.TopCallPaths[:min(8, len(fg.TopCallPaths))] {
				fmt.Fprintf(&b, "%d. **(%.1f%%, %s samples)** `%s`\n", i+1, cp.Pct, fmtInt(cp.Samples), cp.Path)
			}
			b.WriteString("\n")
		}

		if len(fg.Dominators) > 0 {
			b.WriteString("### Call-Graph Dominator Choke-Points (Highest-Leverage Optimization Targets)\n")
			b.WriteString("*Every sample in a node's `Retained %` subtree must pass through that frame; optimizing or caching it eliminates that entire downstream subtree.*\n\n")
			b.WriteString("| Frame | Scope | Retained % | Incl % | Dominated Frames | Immediate Dominator |\n")
			b.WriteString("| --- | --- | ---: | ---: | ---: | --- |\n")
			for _, dom := range fg.Dominators[:min(8, len(fg.Dominators))] {
				imm := dom.ImmediateDom
				if imm == "" {
					imm = "`<root>`"
				} else {
					imm = "`" + imm + "`"
				}
				fmt.Fprintf(&b, "| `%s` | %s | **%.1f%%** | %.1f%% | %d | %s |\n",
					dom.Display, dom.Scope, dom.RetainedPct, dom.InclPct, dom.DominatedSubs, imm)
			}
			b.WriteString("\n")
		}

		if len(fg.TopFiles) > 0 {
			b.WriteString("### Hottest Files\n\n")
			b.WriteString("| File | Scope | Incl % | Self % |\n")
			b.WriteString("| --- | --- | ---: | ---: |\n")
			for _, f := range fg.TopFiles[:min(10, len(fg.TopFiles))] {
				fmt.Fprintf(&b, "| `%s` | %s | %.1f%% | %.1f%% |\n", f.NormFile, f.Scope, f.InclPct, f.SelfPct)
			}
			b.WriteString("\n")
		}
	}

	// 4b. Auto-Detected NixOS / evalModules Module & Phase Attribution
	if r.NixOSModules != nil && r.NixOSModules.Detected {
		writeNixOSModulesMarkdown(&b, "## 4b. NixOS / `evalModules` Module & Phase Attribution", r.NixOSModules)
	}

	// 5. Top PrimOps & Function Call Counts
	if r.NixStats != nil && (len(r.Derived.TopPrimOps) > 0 || len(r.Derived.TopFunctions) > 0) {
		b.WriteString("## 5. Hot PrimOps & Function Call Counts\n\n")
		if len(r.Derived.TopPrimOps) > 0 {
			var parts []string
			for _, po := range r.Derived.TopPrimOps[:min(12, len(r.Derived.TopPrimOps))] {
				parts = append(parts, fmt.Sprintf("`%s`: %s", po.Name, fmtInt(po.Count)))
			}
			fmt.Fprintf(&b, "- **Top PrimOps**: %s\n", strings.Join(parts, ", "))
		}
		if len(r.Derived.TopFunctions) > 0 {
			b.WriteString("- **Most Called Functions**:\n")
			for _, fn := range r.Derived.TopFunctions[:min(10, len(r.Derived.TopFunctions))] {
				fmt.Fprintf(&b, "  - `%s` (%s): **%s** calls\n", fn.Display, fn.Scope, fmtInt(fn.Count))
			}
		}
		b.WriteString("\n")
	}

	if len(r.MemoCandidates) > 0 {
		b.WriteString("## 5b. High-ROI Memoization & Hoisting Candidates\n\n")
		for i, mc := range r.MemoCandidates[:min(6, len(r.MemoCandidates))] {
			fmt.Fprintf(&b, "%d. **`%s`** (%s) — **%s calls**, **%.1f%% incl share** (ROI %.1f)\n",
				i+1, mc.Display, mc.Scope, fmtInt(mc.Calls), mc.InclPct, mc.ROIScore)
			if mc.Snippet != "" {
				fmt.Fprintf(&b, "   - Code: `%s`\n", mc.Snippet)
			}
			fmt.Fprintf(&b, "   - Action: %s\n", mc.Suggestion)
		}
		b.WriteString("\n")
	}

	// 6. Exact Call Trace Timings (when --trace-calls enabled)
	if r.CallTrace != nil && len(r.CallTrace.TopBySelf) > 0 {
		b.WriteString("## 6. Exact Function Call Timings (`--trace-function-calls`)\n\n")
		b.WriteString("| Call Site | Calls | Self (ms) | Incl (ms) | Avg Self (us) |\n")
		b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
		for _, c := range r.CallTrace.TopBySelf[:min(12, len(r.CallTrace.TopBySelf))] {
			fmt.Fprintf(&b, "| `%s` | %s | %.2f | %.2f | %.1f |\n",
				c.Display, fmtInt(c.Calls), c.TotalSelfMs, c.TotalInclMs, c.AvgSelfUs)
		}
		b.WriteString("\n")
	}

	return b.String()
}

func writeNixOSModulesMarkdown(b *strings.Builder, heading string, nm *NixOSModuleSummary) {
	if nm == nil || !nm.Detected {
		return
	}
	b.WriteString(heading + "\n\n")
	fmt.Fprintf(b, "- **Detected via**: %s\n", nm.DetectionReason)
	if nm.TotalModuleSamples > 0 {
		fmt.Fprintf(b, "- **Module-system share**: **%.1f%%** (%s samples)\n", nm.ModuleSharePct, fmtInt(nm.TotalModuleSamples))
	}
	b.WriteString("\n")

	if len(nm.PhaseBreakdown) > 0 {
		b.WriteString("### `evalModules` Phase Breakdown\n\n")
		b.WriteString("| Phase | Description | Samples | Eval % | Module % |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: |\n")
		for _, ph := range nm.PhaseBreakdown {
			fmt.Fprintf(b, "| `%s` | %s | %s | %.1f%% | %.1f%% |\n",
				ph.Phase, ph.Label, fmtInt(ph.Samples), ph.Pct, ph.ModulePct)
		}
		b.WriteString("\n")
	}

	if len(nm.TopModules) > 0 {
		b.WriteString("### Most Expensive Modules\n\n")
		b.WriteString("| Module | Scope | Samples | Eval % | Dominant Phase |\n")
		b.WriteString("| --- | --- | ---: | ---: | --- |\n")
		for _, m := range nm.TopModules[:min(12, len(nm.TopModules))] {
			fmt.Fprintf(b, "| `%s` | %s | %s | %.1f%% | `%s` |\n",
				m.Module, m.Scope, fmtInt(m.Samples), m.Pct, m.TopPhase)
		}
		b.WriteString("\n")
	}

	if len(nm.TopOptions) > 0 {
		b.WriteString("### Most Expensive NixOS Option Paths\n\n")
		b.WriteString("| Option Path | Module | Samples | Eval % | Source |\n")
		b.WriteString("| --- | --- | ---: | ---: | --- |\n")
		for _, opt := range nm.TopOptions[:min(12, len(nm.TopOptions))] {
			snip := strings.ReplaceAll(opt.Snippet, "|", "\\|")
			if len(snip) > 60 {
				snip = snip[:57] + "..."
			}
			fmt.Fprintf(b, "| `%s` | `%s` | %s | %.1f%% | `%s` |\n",
				opt.OptionPath, opt.Module, fmtInt(opt.Samples), opt.Pct, snip)
		}
		b.WriteString("\n")
	}

	if len(nm.MergeHotspots) > 0 {
		b.WriteString("### Top Module-System & Merge Hotspots\n\n")
		b.WriteString("| Frame | Incl % | Self % |\n")
		b.WriteString("| --- | ---: | ---: |\n")
		for _, h := range nm.MergeHotspots[:min(8, len(nm.MergeHotspots))] {
			fmt.Fprintf(b, "| `%s` | %.1f%% | %.1f%% |\n", h.Display, h.InclPct, h.SelfPct)
		}
		b.WriteString("\n")
	}
}

func fmtInt(v int64) string {
	s := fmt.Sprintf("%d", v)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
		if len(s) > rem {
			out = append(out, ',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		out = append(out, s[i:i+3]...)
		if i+3 < len(s) {
			out = append(out, ',')
		}
	}
	return string(out)
}
