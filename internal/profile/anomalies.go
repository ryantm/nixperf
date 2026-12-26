package profile

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var reRecursionDepth = regexp.MustCompile(`\[x(\d+)\]`)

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
	isNixOS := r.NixOSModules != nil && r.NixOSModules.Detected
	hasPrimopCounts := r.Evaluator != "iets" && r.IetsStats == nil

	// RT001: Quadratic attrset update pressure (//)
	if s != nil && s.NrOpUpdates > 0 {
		ratio := d.OpUpdateCopyRatio
		minUpdates := nixosScaleInt64(isNixOS, 200, 2_000)
		minRatio := nixosScaleFloat(isNixOS, 25.0, 60.0)
		minCopied := nixosScaleInt64(isNixOS, 100_000, 20_000_000)
		if (s.NrOpUpdates >= minUpdates && ratio >= minRatio) || s.NrOpUpdateValuesCopied >= minCopied {
			sev := "medium"
			if ratio >= nixosScaleFloat(isNixOS, 80.0, 120.0) || s.NrOpUpdateValuesCopied >= nixosScaleInt64(isNixOS, 1_000_000, 50_000_000) {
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
		minConcats := nixosScaleInt64(isNixOS, 200, 2_000)
		highConcats := nixosScaleInt64(isNixOS, 3_000, 500_000)
		minListBytes := nixosScaleInt64(isNixOS, 16*1024*1024, 64*1024*1024)
		if (s.List.Concats >= minConcats && d.AvgListConcatElements >= 50) || s.List.Concats >= highConcats || s.List.Bytes >= minListBytes {
			sev := "medium"
			if s.List.Bytes >= nixosScaleInt64(isNixOS, 64*1024*1024, 256*1024*1024) || (s.List.Concats >= nixosScaleInt64(isNixOS, 500, 5_000) && d.AvgListConcatElements >= 200) {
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
	rssThresh := nixosScaleInt64(isNixOS, 512*1024*1024, 2*1024*1024*1024)
	gcAllocThresh := nixosScaleInt64(isNixOS, 512*1024*1024, 4*1024*1024*1024)
	if pm.PeakRSSBytes >= rssThresh || (s != nil && s.GC.TotalBytes >= gcAllocThresh) {
		churn := 0.0
		if pm.PeakRSSBytes > 0 && s != nil {
			churn = float64(s.GC.TotalBytes) / float64(pm.PeakRSSBytes)
		}
		sev := "medium"
		if pm.PeakRSSBytes >= nixosScaleInt64(isNixOS, 2*1024*1024*1024, 4*1024*1024*1024) {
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
		if impCnt := s.PrimOps["import"]; impCnt >= nixosScaleInt64(isNixOS, 300, 20_000) {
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
			if (lower == "extend" || lower == "appendoverlays" || lower == "makeextensible") && fn.Count >= nixosScaleInt64(isNixOS, 5, 10) {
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
		if ioOps >= nixosScaleInt64(isNixOS, 200, 5_000) {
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
	if s != nil && s.NrLookups >= nixosScaleInt64(isNixOS, 50_000, 10_000_000) && s.NrExprs > 0 && float64(s.NrLookups)/float64(s.NrExprs) >= nixosScaleFloat(isNixOS, 0.25, 2.0) {
		out = append(out, Anomaly{
			Code:       "RT008",
			Severity:   "low",
			Title:      "High dynamic attribute lookup volume (`nrLookups`)",
			Evidence:   fmt.Sprintf("%d dynamic lookups across %d expressions", s.NrLookups, s.NrExprs),
			Suggestion: "Replace wide/nested `with` scopes in hot code with lexical `let inherit (...) ...; in` bindings.",
		})
	}

	// RT009: Massive thunk creation
	if s != nil && s.NrThunks >= nixosScaleInt64(isNixOS, 1_000_000, 15_000_000) {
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

	// RT011: High regex / string-scan primop volume (`match`, `split`, `replaceStrings`)
	if s != nil {
		reOps := s.PrimOps["match"] + s.PrimOps["split"]
		repOps := s.PrimOps["replaceStrings"]
		if reOps >= nixosScaleInt64(isNixOS, 5_000, 100_000) || repOps >= nixosScaleInt64(isNixOS, 10_000, 150_000) {
			sev := "medium"
			if reOps >= nixosScaleInt64(isNixOS, 25_000, 250_000) || repOps >= nixosScaleInt64(isNixOS, 50_000, 400_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT011",
				Severity:   sev,
				Title:      "High regex / string-scanning primop volume",
				Evidence:   fmt.Sprintf("match=%d, split=%d, replaceStrings=%d", s.PrimOps["match"], s.PrimOps["split"], repOps),
				Suggestion: "Keep regex patterns static (for `RegexCache`), avoid `lib.splitString` in hot loops (double-pass regex), and prefer `hasPrefix`/`substring` or single-pass `builtins.match`.",
			})
		}
	}

	// RT012: Excessive `builtins.tryEval` exception unwinding
	if s != nil && s.PrimOps["tryEval"] >= nixosScaleInt64(isNixOS, 500, 5_000) {
		sev := "medium"
		if s.PrimOps["tryEval"] >= nixosScaleInt64(isNixOS, 5_000, 25_000) {
			sev = "high"
		}
		out = append(out, Anomaly{
			Code:       "RT012",
			Severity:   sev,
			Title:      "Excessive `builtins.tryEval` calls during evaluation",
			Evidence:   fmt.Sprintf("`builtins.tryEval` invoked %d times", s.PrimOps["tryEval"]),
			Suggestion: "Replace exception-driven control flow with `?`, `or`, `builtins.isAttrs`, or explicit flags to avoid C++ exception unwinding and Boehm GC finalizer registration.",
		})
	}

	// RT013: Hot `builtins.deepSeq` graph forcing
	if s != nil {
		dsCalls := s.PrimOps["deepSeq"]
		dsFlamePct := 0.0
		if r.Flamegraph != nil && r.Flamegraph.TotalSamples >= 20 {
			for _, h := range r.Flamegraph.TopInclusive {
				if strings.Contains(h.Display, "primop deepSeq") || strings.Contains(h.Display, "primop:deepSeq") {
					if h.InclPct > dsFlamePct {
						dsFlamePct = h.InclPct
					}
				}
			}
		}
		if dsCalls >= nixosScaleInt64(isNixOS, 1_000, 5_000) || dsFlamePct >= nixosScaleFloat(isNixOS, 5.0, 10.0) {
			sev := "medium"
			if dsCalls >= nixosScaleInt64(isNixOS, 10_000, 25_000) || dsFlamePct >= 20.0 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT013",
				Severity:   sev,
				Title:      "Heavy `builtins.deepSeq` graph forcing",
				Evidence:   fmt.Sprintf("`builtins.deepSeq` invoked %d times (flamegraph share %.1f%%)", dsCalls, dsFlamePct),
				Suggestion: "`forceValueDeep` re-walks the entire graph with a fresh `std::set` on every call. Move `deepSeq` out of loops/folds and use targeted `builtins.seq`.",
			})
		}
	}

	// RT014: High linear `elem` or attrset-rebuild (`listToAttrs`/`attrNames`) primop churn
	if s != nil {
		elemOps := s.PrimOps["elem"]
		ltaOps := s.PrimOps["listToAttrs"]
		anOps := s.PrimOps["attrNames"]
		setsShare := 0.0
		if d.StructuredBytesTotal > 0 {
			setsShare = float64(s.Sets.Bytes) / float64(d.StructuredBytesTotal)
		}
		if elemOps >= nixosScaleInt64(isNixOS, 10_000, 100_000) || ((ltaOps >= nixosScaleInt64(isNixOS, 5_000, 100_000) || anOps >= nixosScaleInt64(isNixOS, 10_000, 150_000)) && setsShare >= nixosScaleFloat(isNixOS, 0.30, 0.45)) {
			sev := "medium"
			if elemOps >= nixosScaleInt64(isNixOS, 50_000, 250_000) || ltaOps >= nixosScaleInt64(isNixOS, 25_000, 250_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT014",
				Severity:   sev,
				Title:      "High linear `elem` or attrset-rebuild primop churn",
				Evidence:   fmt.Sprintf("elem=%d, listToAttrs=%d, attrNames=%d (sets %.1f%% of structured bytes)", elemOps, ltaOps, anOps, setsShare*100),
				Suggestion: "Pre-index repeatedly searched lists into attrsets (`set ? ${x}`) and replace pure-Nix `filterAttrs`/`mapAttrs'`/`genAttrs` rebuilds with native `builtins.mapAttrs`/`removeAttrs`/`intersectAttrs`.",
			})
		}
	}

	// RT015: Non-GC'd Symbol Table bloat
	if s != nil {
		symShare := 0.0
		if d.StructuredBytesTotal > 0 {
			symShare = float64(s.Symbols.Bytes) / float64(d.StructuredBytesTotal)
		}
		if s.Symbols.Number >= nixosScaleInt64(isNixOS, 100_000, 500_000) || s.Symbols.Bytes >= nixosScaleInt64(isNixOS, 16*1024*1024, 64*1024*1024) || (s.Symbols.Bytes >= nixosScaleInt64(isNixOS, 4*1024*1024, 16*1024*1024) && symShare >= 0.15) {
			sev := "medium"
			if s.Symbols.Bytes >= nixosScaleInt64(isNixOS, 64*1024*1024, 128*1024*1024) || s.Symbols.Number >= nixosScaleInt64(isNixOS, 500_000, 1_500_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT015",
				Severity:   sev,
				Title:      "High non-GC'd SymbolTable memory growth",
				Evidence:   fmt.Sprintf("%d interned symbols consuming %.1f MiB (%.1f%% of structured bytes)", s.Symbols.Number, bytesToMiB(s.Symbols.Bytes), symShare*100),
				Suggestion: "Nix's `SymbolTable` is never garbage-collected. Avoid keying attrsets (`groupBy`, `listToAttrs`, `?`) by huge raw strings or unbounded dynamic paths; use compact keys or hashes.",
			})
		}
	}

	// RT016: Closure `Env` dominance & high pure-Nix dispatch ratio
	if s != nil {
		envShare := 0.0
		if d.StructuredBytesTotal > 0 {
			envShare = float64(s.Envs.Bytes) / float64(d.StructuredBytesTotal)
		}
		primDenom := s.NrPrimOpCalls
		if primDenom <= 0 {
			primDenom = 1
		}
		fnRatio := float64(s.NrFunctionCalls) / float64(primDenom)
		highEnvs := s.Envs.Bytes >= nixosScaleInt64(isNixOS, 16*1024*1024, 128*1024*1024) && envShare >= nixosScaleFloat(isNixOS, 0.35, 0.40)
		// `iets` only counts `primop_app` thunk allocations rather than total primop invocations,
		// so only apply the pure-Nix dispatch ratio check when full primop counts are available.
		highFnRatio := hasPrimopCounts && s.NrFunctionCalls >= nixosScaleInt64(isNixOS, 500_000, 5_000_000) && fnRatio >= nixosScaleFloat(isNixOS, 8.0, 15.0)
		if highEnvs || highFnRatio {
			sev := "medium"
			if (highEnvs && s.Envs.Bytes >= nixosScaleInt64(isNixOS, 64*1024*1024, 256*1024*1024)) || (highFnRatio && fnRatio >= nixosScaleFloat(isNixOS, 15.0, 25.0)) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT016",
				Severity:   sev,
				Title:      "High closure `Env` allocation or pure-Nix function dispatch overhead",
				Evidence:   fmt.Sprintf("envs %.1f MiB (%.1f%% share, %d envs); %d Nix calls vs %d primops (%.1fx ratio)", bytesToMiB(s.Envs.Bytes), envShare*100, s.Envs.Number, s.NrFunctionCalls, s.NrPrimOpCalls, fnRatio),
				Suggestion: "Replace curried pure-Nix wrappers (`lib.foldl`, `lib.forEach`, `lib.nameValuePair`, `lib.count`, inline `(a: b: a < b)`) with direct C++ builtins and eta-reduced callbacks.",
			})
		}
	}

	// RT017: Wall-vs-CPU I/O stall, high Sys CPU, or eval-time fetching
	if pm.UserCPUMs+pm.SysCPUMs > 0 || (s != nil && (s.PrimOps["fetchTarball"]+s.PrimOps["fetchGit"]+s.PrimOps["fetchTree"]) > 0) {
		hasIFD := r.CallTrace != nil && len(r.CallTrace.IFDEvents) > 0
		totalCPU := pm.UserCPUMs + pm.SysCPUMs
		fetchOps := int64(0)
		if s != nil {
			fetchOps = s.PrimOps["fetchTarball"] + s.PrimOps["fetchGit"] + s.PrimOps["fetchTree"]
		}
		ioStall := !hasIFD && r.WallMs >= 500 && totalCPU/r.WallMs < 0.50
		highSys := pm.SysCPUMs >= 100 && totalCPU > 0 && pm.SysCPUMs/totalCPU >= 0.30
		if ioStall || highSys || fetchOps >= nixosScaleInt64(isNixOS, 5, 30) {
			sev := "medium"
			if fetchOps >= nixosScaleInt64(isNixOS, 10, 60) || (ioStall && r.WallMs >= 3000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT017",
				Severity:   sev,
				Title:      "Evaluation I/O stall, high kernel Sys CPU, or eval-time fetching",
				Evidence:   fmt.Sprintf("wall=%.0f ms, user=%.0f ms, sys=%.0f ms, fetchPrimOps=%d", r.WallMs, pm.UserCPUMs, pm.SysCPUMs, fetchOps),
				Suggestion: "Avoid unfiltered `./.` store copies, pin `fetchTarball` hashes, pass `shallow = true` to `fetchGit`, and narrow `readDir`/`listFilesRecursive` paths.",
			})
		}
	}

	// RT018: Concentrated single-site attribute lookup (`Derived.TopAttributes`)
	if s != nil && len(d.TopAttributes) > 0 {
		top := d.TopAttributes[0]
		if !isUnactionableLookupDisplay(top.Display) {
			share := 0.0
			if s.NrLookups > 0 {
				share = float64(top.Count) / float64(s.NrLookups)
			}
			if top.Count >= nixosScaleInt64(isNixOS, 25_000, 150_000) || (top.Scope == "user" && top.Count >= nixosScaleInt64(isNixOS, 5_000, 25_000) && share >= 0.05) {
				sev := "medium"
				if top.Count >= nixosScaleInt64(isNixOS, 100_000, 500_000) {
					sev = "high"
				}
				out = append(out, Anomaly{
					Code:       "RT018",
					Severity:   sev,
					Title:      "Concentrated single-site attribute lookup hotspot",
					Evidence:   fmt.Sprintf("`%s` executed %d lookups (%.1f%% of all `nrLookups`)", top.Display, top.Count, share*100),
					Suggestion: "Hoist repeated `lib.*` or `with`-scoped attribute accesses at this location into an enclosing `let inherit (...) ...; in` binding.",
				})
			}
		}
	}

	// RT019: Deep pure-Nix recursion detected in flamegraph call paths (`[xN]`)
	if r.Flamegraph != nil && r.Flamegraph.TotalSamples >= 20 {
		maxDepth := 0
		var worstPath CallPathEntry
		for _, cp := range r.Flamegraph.TopCallPaths {
			if cp.Pct < 5.0 {
				continue
			}
			for _, m := range reRecursionDepth.FindAllStringSubmatch(cp.Path, -1) {
				if depth, err := strconv.Atoi(m[1]); err == nil && depth > maxDepth {
					maxDepth = depth
					worstPath = cp
				}
			}
		}
		if maxDepth >= 32 {
			sev := "medium"
			if maxDepth >= 200 || (worstPath.Pct >= 25.0 && maxDepth >= 64) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT019",
				Severity:   sev,
				Title:      "Deep pure-Nix recursion stack detected in flamegraph",
				Evidence:   fmt.Sprintf("recursive call depth `[x%d]` accounted for %.1f%% of samples (%s)", maxDepth, worstPath.Pct, worstPath.Path),
				Suggestion: "Replace deep pure-Nix recursion (`lib.foldr`, recursive `tail`/`init`/`drop`, `lib.flatten`) with native C++ builtins (`builtins.foldl'`, `builtins.genList`, `builtins.concatMap`) or index-based iteration.",
			})
		}
	}

	// RT020: Parallel-eval fiber thunk contention (`waitingTime` / `nrThunksAwaited`)
	if s != nil && s.NrFibersSpawned > 0 && s.WaitingTime >= 0.1 {
		cpuSec := s.Time.CPU
		if cpuSec <= 0 && s.CPUTime > 0 {
			cpuSec = s.CPUTime
		}
		denom := cpuSec
		if denom < 0.001 {
			denom = 0.001
		}
		waitRatio := s.WaitingTime / denom
		if waitRatio >= 0.20 || s.NrThunksAwaited >= 1_000 {
			sev := "medium"
			if waitRatio >= 0.50 || s.WaitingTime >= 1.0 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT020",
				Severity:   sev,
				Title:      "Parallel-eval fiber thunk contention detected",
				Evidence:   fmt.Sprintf("%.0f ms spent waiting on %d blackholed thunks across %d fibers (max %d live; wait/CPU %.0f%%)", s.WaitingTime*1000.0, s.NrThunksAwaited, s.NrFibersSpawned, s.MaxLiveFibers, waitRatio*100.0),
				Suggestion: "Decouple shared hot thunks (monolithic `pkgs` imports, shared module option merges) so parallel evaluation fibers (`eval-cores > 1`) do not serialize on a single thunk.",
			})
		}
	}

	// RT021: High `builtins.derivationStrict` instantiation churn
	if s != nil && s.PrimOps["derivationStrict"] >= nixosScaleInt64(isNixOS, 200, 25_000) {
		drvOps := s.PrimOps["derivationStrict"]
		sev := "medium"
		if drvOps >= nixosScaleInt64(isNixOS, 1_000, 50_000) {
			sev = "high"
		}
		out = append(out, Anomaly{
			Code:       "RT021",
			Severity:   sev,
			Title:      "High `derivationStrict` instantiation volume during evaluation",
			Evidence:   fmt.Sprintf("`builtins.derivationStrict` invoked %d times", drvOps),
			Suggestion: "Avoid forcing entire package sets (`types.attrsOf types.package`, strict `mapAttrs` over `pkgs`) and avoid creating per-item `writeText`/`runCommand` derivations inside loops when one combined derivation suffices.",
		})
	}

	// RT022: Heavy `builtins.sort` / `compareVersions` / `genericClosure` algorithmic primop volume
	if s != nil {
		sortOps := s.PrimOps["sort"]
		cmpOps := s.PrimOps["compareVersions"]
		gcOps := s.PrimOps["genericClosure"]
		if sortOps >= nixosScaleInt64(isNixOS, 2_000, 10_000) || cmpOps >= nixosScaleInt64(isNixOS, 5_000, 25_000) || gcOps >= nixosScaleInt64(isNixOS, 200, 15_000) {
			sev := "medium"
			if sortOps >= nixosScaleInt64(isNixOS, 10_000, 30_000) || cmpOps >= nixosScaleInt64(isNixOS, 25_000, 75_000) || gcOps >= nixosScaleInt64(isNixOS, 1_000, 40_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT022",
				Severity:   sev,
				Title:      "Heavy `sort`, `compareVersions`, or `genericClosure` primop volume",
				Evidence:   fmt.Sprintf("sort=%d, compareVersions=%d, genericClosure=%d", sortOps, cmpOps, gcOps),
				Suggestion: "Hoist invariant sorts out of loops, pass `builtins.lessThan` directly to `builtins.sort` for the C++ fast path (`PERF101`), and use Schwarzian decorate-sort-undecorate (`PERF088`) when comparators parse strings or versions.",
			})
		}
	}

	// RT023: Heavy string serialization / joining churn (`toJSON`, `concatStringsSep`, `toString`)
	if s != nil {
		jsonOps := s.PrimOps["toJSON"]
		catOps := s.PrimOps["concatStringsSep"]
		tsOps := s.PrimOps["toString"]
		if jsonOps >= nixosScaleInt64(isNixOS, 1_000, 10_000) || catOps >= nixosScaleInt64(isNixOS, 10_000, 50_000) || tsOps >= nixosScaleInt64(isNixOS, 20_000, 250_000) {
			sev := "medium"
			if jsonOps >= nixosScaleInt64(isNixOS, 5_000, 25_000) || catOps >= nixosScaleInt64(isNixOS, 50_000, 150_000) || tsOps >= nixosScaleInt64(isNixOS, 100_000, 500_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT023",
				Severity:   sev,
				Title:      "High string-serialization / joining primop volume (`toJSON`/`concatStringsSep`/`toString`)",
				Evidence:   fmt.Sprintf("toJSON=%d, concatStringsSep=%d, toString=%d", jsonOps, catOps, tsOps),
				Suggestion: "Avoid repeated `toJSON`/`toString` inside loops, replace small literal `concatStringsSep` calls with string interpolation (`PERF099`), and batch string assembly at outer boundaries.",
			})
		}
	}

	// RT024: Heavy store-path copying / hashing volume (`path`, `filterSource`, `hashFile`, `hashString`)
	if s != nil {
		copyOps := s.PrimOps["path"] + s.PrimOps["filterSource"] + s.PrimOps["hashFile"]
		hashStrOps := s.PrimOps["hashString"]
		if copyOps >= nixosScaleInt64(isNixOS, 50, 500) || hashStrOps >= nixosScaleInt64(isNixOS, 5_000, 50_000) {
			sev := "medium"
			if copyOps >= nixosScaleInt64(isNixOS, 200, 1_500) || hashStrOps >= nixosScaleInt64(isNixOS, 25_000, 150_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT024",
				Severity:   sev,
				Title:      "High store-copying or cryptographic hashing volume during evaluation",
				Evidence:   fmt.Sprintf("path=%d, filterSource=%d, hashFile=%d, hashString=%d", s.PrimOps["path"], s.PrimOps["filterSource"], s.PrimOps["hashFile"], hashStrOps),
				Suggestion: "Consolidate source filtering into a single `lib.fileset.toSource` root, hoist `builtins.path`/`filterSource` out of loops, and avoid re-hashing unchanged inputs.",
			})
		}
	}

	// RT025: Uncached `builtins.scopedImport` or impure `builtins.getFlake` / `builtins.exec`
	if s != nil {
		scopedOps := s.PrimOps["scopedImport"]
		flakeOps := s.PrimOps["getFlake"]
		execOps := s.PrimOps["exec"]
		if scopedOps >= 5 || flakeOps >= 1 || execOps >= 1 {
			sev := "medium"
			if scopedOps >= 50 || flakeOps >= 3 || execOps >= 1 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT025",
				Severity:   sev,
				Title:      "Uncached `scopedImport` or impure `getFlake`/`exec` primop executed at eval time",
				Evidence:   fmt.Sprintf("scopedImport=%d, getFlake=%d, exec=%d", scopedOps, flakeOps, execOps),
				Suggestion: "Replace `builtins.scopedImport` with standard cached `import` (`PERF108`), move `builtins.getFlake` into pinned `flake.nix` inputs (`PERF210`), and eliminate `builtins.exec` subprocesses during eval.",
			})
		}
	}

	// RT026: NixOS module-system merge / `mkIf` push-down amplification
	if s != nil {
		zipOps := s.PrimOps["zipAttrsWith"]
		errCtxOps := s.PrimOps["addErrorContext"]
		var modPushCalls int64
		for _, fn := range d.TopFunctions {
			if fn.Name == "mkIf" || fn.Name == "pushDownContent" || fn.Name == "mergeDefinitions" {
				if fn.Count > modPushCalls {
					modPushCalls = fn.Count
				}
			}
		}
		if zipOps >= nixosScaleInt64(isNixOS, 2_000, 100_000) || errCtxOps >= nixosScaleInt64(isNixOS, 5_000, 300_000) || modPushCalls >= nixosScaleInt64(isNixOS, 15_000, 150_000) {
			sev := "medium"
			if zipOps >= nixosScaleInt64(isNixOS, 10_000, 250_000) || errCtxOps >= nixosScaleInt64(isNixOS, 25_000, 600_000) || modPushCalls >= nixosScaleInt64(isNixOS, 50_000, 350_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT026",
				Severity:   sev,
				Title:      "Heavy NixOS module-system option merging / `mkIf` push-down amplification",
				Evidence:   fmt.Sprintf("zipAttrsWith=%d, addErrorContext=%d, peakModuleMergeFnCalls=%d", zipOps, errCtxOps, modPushCalls),
				Suggestion: "Switch strict `types.attrsOf` to `lib.types.lazyAttrsOf` (`PERF070`), flatten nested `mkMerge` (`PERF084`), collapse nested `mkIf` (`PERF116`), and avoid wrapping deeply nested multi-level `config` attrset trees in a single outer `lib.mkIf` (which forces `pushDownContent` to walk every intermediate level).",
			})
		}
	}

	// RT027: High indexed/head-tail list traversal volume (`elemAt`/`head`/`tail`)
	if s != nil {
		elemAtOps := s.PrimOps["elemAt"]
		tailOps := s.PrimOps["tail"]
		headOps := s.PrimOps["head"]
		lenOps := s.PrimOps["length"]
		if elemAtOps >= nixosScaleInt64(isNixOS, 20_000, 250_000) || tailOps >= nixosScaleInt64(isNixOS, 10_000, 50_000) || (headOps >= nixosScaleInt64(isNixOS, 15_000, 400_000) && lenOps >= nixosScaleInt64(isNixOS, 15_000, 400_000)) {
			sev := "medium"
			if elemAtOps >= nixosScaleInt64(isNixOS, 100_000, 600_000) || tailOps >= nixosScaleInt64(isNixOS, 50_000, 150_000) || (headOps >= nixosScaleInt64(isNixOS, 75_000, 1_000_000) && lenOps >= nixosScaleInt64(isNixOS, 75_000, 1_000_000)) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT027",
				Severity:   sev,
				Title:      "High indexed or head/tail list-traversal primop volume (`elemAt`/`head`/`tail`)",
				Evidence:   fmt.Sprintf("elemAt=%d, head=%d, tail=%d, length=%d", elemAtOps, headOps, tailOps, lenOps),
				Suggestion: "Replace `genList`/`elemAt`/`lib.range` index loops (`PERF040`, `PERF062`) and recursive `head`/`tail` pure-Nix scans (`lib.foldr`, `lib.reverseList`, `lib.sublist`) with native `builtins.map`, `builtins.filter`, `builtins.foldl'`, or `builtins.concatMap`.",
			})
		}
	}

	// RT028: High `removeAttrs` / `functionArgs` / `intersectAttrs` introspection & pruning churn
	if s != nil {
		remOps := s.PrimOps["removeAttrs"]
		fnArgsOps := s.PrimOps["functionArgs"]
		interOps := s.PrimOps["intersectAttrs"]
		if remOps >= nixosScaleInt64(isNixOS, 5_000, 250_000) || fnArgsOps >= nixosScaleInt64(isNixOS, 5_000, 100_000) || interOps >= nixosScaleInt64(isNixOS, 5_000, 100_000) {
			sev := "medium"
			if remOps >= nixosScaleInt64(isNixOS, 25_000, 600_000) || fnArgsOps >= nixosScaleInt64(isNixOS, 25_000, 250_000) || interOps >= nixosScaleInt64(isNixOS, 25_000, 250_000) {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT028",
				Severity:   sev,
				Title:      "High `removeAttrs`/`functionArgs`/`intersectAttrs` introspection & attrset pruning volume",
				Evidence:   fmt.Sprintf("removeAttrs=%d, functionArgs=%d, intersectAttrs=%d", remOps, fnArgsOps, interOps),
				Suggestion: "Collapse chained `builtins.removeAttrs` calls (`PERF137`), avoid repeated `callPackage`/module-arg introspection inside loops, and pass explicit attrsets rather than filtering `functionArgs` repeatedly.",
			})
		}
	}

	// RT029: Excessive `iets` store-add NAR volume (from `IETS_EVENTS=store`)
	if is := r.IetsStats; is != nil {
		var maxTree IetsStoreAdd
		for _, sa := range is.StoreAdds {
			if sa.Kind == "tree" && sa.Size > maxTree.Size {
				maxTree = sa
			}
		}
		if is.TotalStoreAddBytes >= 50*1024*1024 || maxTree.Size >= 20*1024*1024 {
			sev := "medium"
			if is.TotalStoreAddBytes >= 200*1024*1024 || maxTree.Size >= 100*1024*1024 {
				sev = "high"
			}
			ev := fmt.Sprintf("total store-add NAR volume %.1f MiB across %d event(s)", bytesToMiB(is.TotalStoreAddBytes), len(is.StoreAdds))
			if maxTree.Size > 0 {
				ev += fmt.Sprintf("; largest tree add %.1f MiB from `%s` at `%s`", bytesToMiB(maxTree.Size), maxTree.From, maxTree.At)
			}
			out = append(out, Anomaly{
				Code:       "RT029",
				Severity:   sev,
				Title:      "Excessive `iets` `store-add` NAR volume copied into the Nix store",
				Evidence:   ev,
				Suggestion: "Filter source trees with `lib.fileset.toSource` or `builtins.path { filter = ...; }` to exclude `.git/`, build outputs, and unused assets before copying into the store (`PERF016`, `PERF122`).",
			})
		}
	}

	// RT030: High `iets` IR compile overhead
	if is := r.IetsStats; is != nil && r.WallMs >= 50.0 && is.CompileMs > 0 {
		compileShare := is.CompileMs / r.WallMs
		if compileShare >= 0.25 {
			sev := "medium"
			if compileShare >= 0.50 || is.CompileMs >= 500.0 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT030",
				Severity:   sev,
				Title:      "High `iets` IR compilation overhead relative to total wall time",
				Evidence:   fmt.Sprintf("IR compile took %.1f ms (%.1f%% of %.1f ms wall time; %d files, IR size %s)", is.CompileMs, compileShare*100.0, r.WallMs, is.Files, fmtInt(is.IRSize)),
				Suggestion: "Enable `iets`'s compiled IR cache (omit `--no-cache` / `--no-ir-cache`, or persist `--cache-dir` across runs) and reduce the number of Nix source files imported on the hot path.",
			})
		}
	}

	// RT031: `iets` bump-arena memory bloat with high list/concat or attr-update share
	if is := r.IetsStats; is != nil && is.ArenaBytes >= nixosScaleInt64(isNixOS, 512*1024*1024, 1536*1024*1024) {
		var listBytes, concatBytes, updBytes int64
		for _, k := range []string{"list_lit", "list_map", "list_gen", "list_concat", "list_other"} {
			listBytes += is.Buckets[k].Bytes
		}
		concatBytes = is.Buckets["list_concat"].Bytes
		updBytes = is.Buckets["attrs_upd"].Bytes
		arenaF := float64(is.ArenaBytes)
		listShare := float64(listBytes) / arenaF
		concatShare := float64(concatBytes) / arenaF
		updShare := float64(updBytes) / arenaF
		combinedShare := float64(listBytes+updBytes) / arenaF
		if listShare >= 0.25 || concatShare >= 0.15 || updShare >= 0.15 || combinedShare >= 0.30 {
			sev := "medium"
			if is.ArenaBytes >= 1024*1024*1024 || listShare >= 0.50 || updShare >= 0.40 {
				sev = "high"
			}
			out = append(out, Anomaly{
				Code:       "RT031",
				Severity:   sev,
				Title:      "`iets` bump-arena memory bloat from list/concat or attr-update allocations",
				Evidence:   fmt.Sprintf("arena allocated %.1f MiB (mapped %.1f MiB); lists=%.1f MiB (%.1f%%, `list_concat`=%.1f MiB), `attrs_upd`=%.1f MiB (%.1f%%)", bytesToMiB(is.ArenaBytes), bytesToMiB(is.ArenaMappedBytes), bytesToMiB(listBytes), listShare*100.0, bytesToMiB(concatBytes), bytesToMiB(updBytes), updShare*100.0),
				Suggestion: "`iets` uses a bump-allocator arena with no mid-eval GC, so every intermediate list or `//` attrset stays resident until exit. Deforest intermediate lists (`concatMap`/`genList`/fused passes instead of `foldl' ++`) and replace `//` folds with `builtins.listToAttrs` or `lib.mergeAttrsList` to cut peak RSS directly.",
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

func nixosScaleInt64(isNixOS bool, normal, nixos int64) int64 {
	if isNixOS {
		return nixos
	}
	return normal
}

func nixosScaleFloat(isNixOS bool, normal, nixos float64) float64 {
	if isNixOS {
		return nixos
	}
	return normal
}

func isUnactionableLookupDisplay(disp string) bool {
	disp = strings.TrimSpace(disp)
	return disp == "" ||
		disp == "<expr>:0:0" ||
		strings.HasPrefix(disp, "<expr>:0:") ||
		strings.HasPrefix(disp, "«none»") ||
		strings.HasPrefix(disp, "«unknown»")
}
