package profile

import (
	"fmt"
	"strings"
)

// DocsBaseURL is the published documentation root for nixperf (generated with mmdoc).
const DocsBaseURL = "https://ryantm.github.io/nixperf"

// AnomalyDocURL returns the documentation webpage URL explaining a runtime anomaly (e.g. RT001).
func AnomalyDocURL(code string) string {
	return DocsBaseURL + "/anomalies/" + strings.ToLower(strings.TrimSpace(code)) + "/"
}

// Anomaly represents an automatically detected runtime performance bottleneck.
type Anomaly struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"` // "high", "medium", "low"
	Title      string `json:"title"`
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion"`
	DocsURL    string `json:"docs_url,omitempty"`
}

// DetectAnomalies analyzes OS metrics, Nix evaluator stats, flamegraph samples, and call traces
// to surface high-signal runtime bottlenecks for LLMs.
func DetectAnomalies(r *ProfileResult) []Anomaly {
	var out []Anomaly
	if r == nil {
		for i := range out {
		if out[i].DocsURL == "" && out[i].Code != "" {
			out[i].DocsURL = AnomalyDocURL(out[i].Code)
		}
	}
	return out
	}

	s := r.NixStats
	d := r.Derived
	pm := r.Process

	// RT001: Quadratic attrset update pressure (//)
	if s != nil && s.NrOpUpdates > 0 {
		ratio := d.OpUpdateCopyRatio
		if (s.NrOpUpdates >= 200 && ratio >= 25.0) || s.NrOpUpdateValuesCopied >= 100_000 {
			sev := "medium"
			if ratio >= 80.0 || s.NrOpUpdateValuesCopied >= 1_000_000 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT001",
				Severity:   sev,
				Title:      "Quadratic attribute set update (`//`) copying detected",
				Evidence:   fmt.Sprintf("%d `//` ops copied %d bindings (avg %.1f bindings/op; sets allocated %.1f MiB)", s.NrOpUpdates, s.NrOpUpdateValuesCopied, ratio, bytesToMiB(s.Sets.Bytes)),
				Suggestion: "Replace `foldl' (acc: x: acc // ...)` with `lib.mergeAttrsList` (O(n log n) binary merge) or `builtins.listToAttrs`.",
			})
		}
	}

	// RT002: Heavy list concatenation churn (++)
	if s != nil && s.List.Concats > 0 {
		if (s.List.Concats >= 200 && d.AvgListConcatElements >= 50) || s.List.Concats >= 3000 || s.List.Bytes >= 16*1024*1024 {
			sev := "medium"
			if s.List.Bytes >= 64*1024*1024 || (s.List.Concats >= 500 && d.AvgListConcatElements >= 200) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT002",
				Severity:   sev,
				Title:      "Heavy list concatenation (`++`) allocation churn",
				Evidence:   fmt.Sprintf("%d list concats copying %d elements (avg %.1f elems/concat, %.1f MiB list bytes)", s.List.Concats, s.List.Elements, d.AvgListConcatElements, bytesToMiB(s.List.Bytes)),
				Suggestion: "Replace `foldl' (acc: x: acc ++ ...)` with `builtins.map`, `builtins.concatMap`, or `builtins.concatLists`.",
			})
		}
	}

	// RT003: High GC overhead
	if s != nil && ((d.GCFraction >= 0.25 && d.EvalCPUMs >= 50) || (d.GCTimeMs >= 500 && d.GCFraction >= 0.15)) {
		domCat, domPct := dominantAllocCategory(s)
		sev := "medium"
		if d.GCFraction >= 0.40 || d.GCTimeMs >= 2000 {
			sev = "high"
		}
		out = append(out, Anomaly{
			Code:       "RT003",
			Severity:   sev,
			Title:      "High Boehm GC overhead during evaluation",
			Evidence:   fmt.Sprintf("GC consumed %.1f%% of CPU time (%.0f ms across %d cycles; %.1f MiB total GC allocs); largest structured bucket is `%s` (%.1f%%)", d.GCFraction*100, d.GCTimeMs, d.GCCycles, bytesToMiB(d.GCTotalBytes), domCat, domPct),
			Suggestion: "Reduce temporary allocations in hot functions (avoid quadratic `++`/`//`, repeated `attrNames`, and redundant nixpkgs/module evaluations).",
		})
	}

	// RT004: High memory / churn ratio
	if pm.PeakRSSBytes >= 512*1024*1024 || (s != nil && s.GC.TotalBytes >= 512*1024*1024) {
		churn := 0.0
		if pm.PeakRSSBytes > 0 && s != nil {
			churn = float64(s.GC.TotalBytes) / float64(pm.PeakRSSBytes)
		}
		sev := "medium"
		if pm.PeakRSSBytes >= 2*1024*1024*1024 {
			sev = "high"
		}
		kind := "high live memory retention (check repeated `import nixpkgs`, `pkgs.extend`, or shared large closures)"
		if churn >= 3.0 {
			kind = fmt.Sprintf("high allocation churn (%.1fx peak RSS allocated transiently; check folds and intermediate lists/sets)", churn)
		}
		out = append(out, Anomaly{
			Code:       "RT004",
			Severity:   sev,
			Title:      "High evaluator memory footprint",
			Evidence:   fmt.Sprintf("Peak RSS %.1f MiB, GC total allocated %.1f MiB (ratio %.2fx)", bytesToMiB(pm.PeakRSSBytes), bytesToMiB(d.GCTotalBytes), churn),
			Suggestion: "Investigate " + kind + ".",
		})
	}

	// RT005: Repeated nixpkgs/overlay/module-system calls
	if s != nil {
		if impCnt := s.PrimOps["import"]; impCnt >= 300 {
			out = append(out, Anomaly{
				Code:       "RT005",
				Severity:   "medium",
				Title:      "High number of `import` primop evaluations",
				Evidence:   fmt.Sprintf("`builtins.import` invoked %d times", impCnt),
				Suggestion: "Check for repeated `import nixpkgs` / unhoisted `import` inside lambdas or redundant module evaluations.",
			})
		}
		for _, fn := range d.TopFunctions {
			lower := strings.ToLower(fn.Name)
			if (lower == "extend" || lower == "appendoverlays" || lower == "makeextensible") && fn.Count >= 5 {
				out = append(out, Anomaly{
					Code:       "RT005",
					Severity:   "high",
					Title:      "Repeated Nixpkgs/extensible fixpoint extension",
					Evidence:   fmt.Sprintf("`%s` called %d times", fn.Display, fn.Count),
					Suggestion: "Compose overlays once (`lib.composeManyExtensions` or `nixpkgs.overlays`) instead of calling `pkgs.extend` multiple times.",
				})
				break
			}
		}
	}

	// RT006: Excessive filesystem / parsing primops
	if s != nil {
		ioOps := s.PrimOps["readDir"] + s.PrimOps["readFile"] + s.PrimOps["fromJSON"] + s.PrimOps["fromTOML"] + s.PrimOps["pathExists"]
		if ioOps >= 200 {
			out = append(out, Anomaly{
				Code:       "RT006",
				Severity:   "medium",
				Title:      "High filesystem/parsing primop volume during evaluation",
				Evidence:   fmt.Sprintf("readDir=%d, readFile=%d, pathExists=%d, fromJSON=%d, fromTOML=%d", s.PrimOps["readDir"], s.PrimOps["readFile"], s.PrimOps["pathExists"], s.PrimOps["fromJSON"], s.PrimOps["fromTOML"]),
				Suggestion: "Hoist constant `readFile`/`fromJSON`/`readDir` calls outside lambdas and avoid scanning repository roots.",
			})
		}
	}

	// RT007: Import From Derivation (IFD) detected
	if r.CallTrace != nil && len(r.CallTrace.IFDEvents) > 0 {
		out = append(out, Anomaly{
			Code:       "RT007",
			Severity:   "high",
			Title:      "Import From Derivation (IFD) executed during evaluation",
			Evidence:   fmt.Sprintf("%d IFD event(s) observed (e.g. %s)", len(r.CallTrace.IFDEvents), r.CallTrace.IFDEvents[0]),
			Suggestion: "Eliminate IFD by computing in pure Nix, committing generated artifacts, or deferring to build time.",
		})
	}

	// RT008: High dynamic `with` lookup volume
	if s != nil && s.NrLookups >= 50_000 && s.NrExprs > 0 && float64(s.NrLookups)/float64(s.NrExprs) >= 0.25 {
		out = append(out, Anomaly{
			Code:       "RT008",
			Severity:   "low",
			Title:      "High dynamic attribute lookup volume (`nrLookups`)",
			Evidence:   fmt.Sprintf("%d dynamic lookups across %d expressions", s.NrLookups, s.NrExprs),
			Suggestion: "Replace wide/nested `with` scopes in hot code with lexical `let inherit (...) ...; in` bindings.",
		})
	}

	// RT009: Massive thunk creation
	if s != nil && s.NrThunks >= 1_000_000 {
		out = append(out, Anomaly{
			Code:       "RT009",
			Severity:   "medium",
			Title:      "Very high thunk allocation count",
			Evidence:   fmt.Sprintf("%d thunks allocated (values %.1f MiB, envs %.1f MiB)", s.NrThunks, bytesToMiB(s.Values.Bytes), bytesToMiB(s.Envs.Bytes)),
			Suggestion: "Replace pure-Nix recursion (`lib.foldr`, `lib.flatten`, recursive helpers) with native builtins (`foldl'`, `concatMap`, `mapAttrs`).",
		})
	}

	// RT010: Single dominant hotspot in flamegraph
	if r.Flamegraph != nil && r.Flamegraph.TotalSamples >= 20 {
		if len(r.Flamegraph.UserHotspots) > 0 && r.Flamegraph.UserHotspots[0].BoundaryPct >= 40.0 {
			h := r.Flamegraph.UserHotspots[0]
			out = append(out, Anomaly{
				Code:       "RT010",
				Severity:   "high",
				Title:      "Dominant user-code hotspot",
				Evidence:   fmt.Sprintf("`%s` accounts for %.1f%% of evaluation samples (incl %.1f%%, self %.1f%%)", h.Display, h.BoundaryPct, h.InclPct, h.SelfPct),
				Suggestion: "Focus optimization effort here first — inspect its callees and apply static lint suggestions.",
			})
		} else if len(r.Flamegraph.TopSelf) > 0 && r.Flamegraph.TopSelf[0].SelfPct >= 30.0 {
			h := r.Flamegraph.TopSelf[0]
			out = append(out, Anomaly{
				Code:       "RT010",
				Severity:   "medium",
				Title:      "Concentrated self-time hotspot",
				Evidence:   fmt.Sprintf("`%s` accounts for %.1f%% of leaf samples (incl %.1f%%)", h.Display, h.SelfPct, h.InclPct),
				Suggestion: "Optimize this function or reduce how often callers invoke it.",
			})
		}
	}

	for i := range out {
		if out[i].DocsURL == "" && out[i].Code != "" {
			out[i].DocsURL = AnomalyDocURL(out[i].Code)
		}
	}
	return out
}

func dominantAllocCategory(s *NixStats) (string, float64) {
	total := s.Values.Bytes + s.Envs.Bytes + s.Sets.Bytes + s.List.Bytes + s.Symbols.Bytes
	if total == 0 {
		return "unknown", 0
	}
	buckets := []struct {
		name  string
		bytes int64
	}{
		{"values", s.Values.Bytes},
		{"envs", s.Envs.Bytes},
		{"sets", s.Sets.Bytes},
		{"lists", s.List.Bytes},
		{"symbols", s.Symbols.Bytes},
	}
	best := buckets[0]
	for _, b := range buckets[1:] {
		if b.bytes > best.bytes {
			best = b
		}
	}
	return best.name, 100.0 * float64(best.bytes) / float64(total)
}

func bytesToMiB(b int64) float64 {
	return float64(b) / (1024.0 * 1024.0)
}
