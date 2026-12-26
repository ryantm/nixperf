package compare

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/report"
	"github.com/ryantm/nixperf/internal/stats"
)

// DuelOptions configures a head-to-head differential benchmark of the same Nix evaluation
// across Determinate/upstream `nix` and `iets`.
type DuelOptions struct {
	Expr          string        // --expr
	File          string        // --file
	Installable   string        // flake installable, e.g. .#attr
	ExtraNixArgs  []string      // shared extra flags
	NixExtraArgs  []string      // extra flags passed only to `nix`
	IetsExtraArgs []string      // extra flags passed only to `iets`
	UseEvalCache  bool          // default false (disables eval cache on both evaluators)
	Impure        bool          // pass --impure to both evaluators
	Runs          int           // measured runs per evaluator (default 3)
	Warmup        int           // warmup runs per evaluator (default 0)
	Freq          int           // sampling Hz for nix (default 99); iets uses max(Freq, 999)
	TopN          int           // hotspots to include (default 15)
	ProfileMode   string        // iets profile mode: "eval" (default) or "alloc"
	WorkDir       string        // working directory (default cwd)
	Timeout       time.Duration // optional overall timeout
}

// ArenaVsGCComparison contrasts upstream Nix Boehm GC allocation against `iets` bump-arena allocation.
type ArenaVsGCComparison struct {
	NixGCTotalBytes      int64   `json:"nix_gc_total_bytes"`
	NixGCTimeMs          float64 `json:"nix_gc_time_ms"`
	NixGCCycles          int64   `json:"nix_gc_cycles"`
	IetsArenaBytes       int64   `json:"iets_arena_bytes"`
	IetsArenaMappedBytes int64   `json:"iets_arena_mapped_bytes"`
	IetsCompileMs        float64 `json:"iets_compile_ms"`
	ArenaToGCRatio       float64 `json:"arena_to_gc_ratio"` // iets arena / nix gc total
}

// ThunkCallComparison contrasts thunk allocations and function call counts between `nix` and `iets`.
type ThunkCallComparison struct {
	NixThunks         int64   `json:"nix_thunks"`
	IetsThunks        int64   `json:"iets_thunks"`
	ThunkRatio        float64 `json:"thunk_ratio"` // iets / nix
	NixFunctionCalls  int64   `json:"nix_function_calls"`
	IetsFunctionCalls int64   `json:"iets_function_calls"`
	CallRatio         float64 `json:"call_ratio"` // iets / nix
}

// DuelResult captures the side-by-side `nix` vs `iets` differential benchmark report.
type DuelResult struct {
	SchemaVersion    string                 `json:"schema_version"`
	Timestamp        string                 `json:"timestamp"`
	Target           string                 `json:"target"`
	Runs             int                    `json:"runs"`
	Winner           string                 `json:"winner"`         // "iets", "nix", "tie", or "mismatch"
	SpeedupFactor    float64                `json:"speedup_factor"` // nix.WallMs / iets.WallMs (>1 => iets faster)
	WallDeltaMs      float64                `json:"wall_delta_ms"`  // iets.WallMs - nix.WallMs
	RSSDeltaMiB      float64                `json:"rss_delta_mib"`  // iets RSS - nix RSS (MiB)
	RSSRatio         float64                `json:"rss_ratio"`      // iets RSS / nix RSS
	ArenaVsGC        ArenaVsGCComparison    `json:"arena_vs_gc"`
	ThunkCallDiff    ThunkCallComparison    `json:"thunk_call_diff"`
	OutputEquivalent bool                   `json:"output_equivalent"`
	OutputNote       string                 `json:"output_note"`
	NixExitCode      int                    `json:"nix_exit_code"`
	IetsExitCode     int                    `json:"iets_exit_code"`
	NixStderr        string                 `json:"nix_stderr,omitempty"`
	IetsStderr       string                 `json:"iets_stderr,omitempty"`
	EvalFailed       bool                   `json:"eval_failed,omitempty"`
	WallStats        *stats.StatDiff        `json:"wall_stats,omitempty"`
	RSSStats         *stats.StatDiff        `json:"rss_stats,omitempty"`
	NixProfile       *profile.ProfileResult `json:"nix_profile"`
	IetsProfile      *profile.ProfileResult `json:"iets_profile"`
	Comparison       *Result                `json:"comparison"`
}

// RunDuel runs the exact same Nix expression/file/installable on both `nix` and `iets`
// (median of Runs), verifies output value equivalence, and produces a differential report.
func RunDuel(ctx context.Context, opts DuelOptions) (*DuelResult, error) {
	if opts.Runs <= 0 {
		opts.Runs = 3
	}
	if opts.TopN <= 0 {
		opts.TopN = 15
	}
	nixFreq := opts.Freq
	if nixFreq <= 0 {
		nixFreq = 99
	}
	ietsFreq := opts.Freq
	if ietsFreq < 999 {
		ietsFreq = 999
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	// `nix eval` is strict by default and rejects `--strict`, while `iets eval` prints `<CODE>`
	// for lazy thunks unless `--strict` (or `--json`/`--raw`) is passed. Align them automatically.
	nixExtra := filterOutFlag(opts.ExtraNixArgs, "--strict")
	nixExtra = append(nixExtra, opts.NixExtraArgs...)
	ietsExtra := append([]string(nil), opts.ExtraNixArgs...)
	ietsExtra = append(ietsExtra, opts.IetsExtraArgs...)
	if !containsAnyFlag(ietsExtra, "--strict", "--json", "--raw") {
		ietsExtra = append(ietsExtra, "--strict")
	}

	nixOpts := profile.Options{
		Expr:         opts.Expr,
		File:         opts.File,
		Installable:  opts.Installable,
		ExtraNixArgs: nixExtra,
		Evaluator:    "nix",
		UseEvalCache: opts.UseEvalCache,
		Impure:       opts.Impure,
		Freq:         nixFreq,
		AutoResample: true,
		TraceIFD:     true,
		Runs:         opts.Runs,
		Warmup:       opts.Warmup,
		TopN:         opts.TopN,
		WorkDir:      opts.WorkDir,
	}
	ietsOpts := profile.Options{
		Expr:         opts.Expr,
		File:         opts.File,
		Installable:  opts.Installable,
		ExtraNixArgs: ietsExtra,
		Evaluator:    "iets",
		ProfileMode:  opts.ProfileMode,
		UseEvalCache: opts.UseEvalCache,
		Impure:       opts.Impure,
		Freq:         ietsFreq,
		AutoResample: false,
		Runs:         opts.Runs,
		Warmup:       opts.Warmup,
		TopN:         opts.TopN,
		WorkDir:      opts.WorkDir,
	}

	nixRes, err := profile.Run(ctx, nixOpts)
	if err != nil {
		return nil, fmt.Errorf("duel nix run failed: %w", err)
	}
	ietsRes, err := profile.Run(ctx, ietsOpts)
	if err != nil {
		return nil, fmt.Errorf("duel iets run failed: %w", err)
	}

	return BuildDuelResult(describeDuelTarget(opts), opts.Runs, nixRes, ietsRes), nil
}

// BuildDuelResult builds a DuelResult from already-collected `nix` and `iets` ProfileResults.
func BuildDuelResult(target string, runs int, nixRes, ietsRes *profile.ProfileResult) *DuelResult {
	if runs <= 0 {
		runs = 1
	}
	comp := Compare(nixRes, ietsRes, Thresholds{})

	equiv, outNote := checkOutputEquivalence(nixRes, ietsRes)
	nixExit, ietsExit := nixRes.ExitCode, ietsRes.ExitCode
	evalFailed := nixExit != 0 || ietsExit != 0
	var nixStderr, ietsStderr string
	if nixExit != 0 {
		nixStderr = strings.TrimSpace(nixRes.StderrPreview)
	}
	if ietsExit != 0 {
		ietsStderr = strings.TrimSpace(ietsRes.StderrPreview)
	}

	speedup := 0.0
	if !evalFailed && equiv && ietsRes.WallMs > 0 && nixRes.WallMs > 0 {
		speedup = nixRes.WallMs / ietsRes.WallMs
	}
	wallDelta := ietsRes.WallMs - nixRes.WallMs

	nixRSSMiB := float64(nixRes.Process.PeakRSSBytes) / (1024.0 * 1024.0)
	ietsRSSMiB := float64(ietsRes.Process.PeakRSSBytes) / (1024.0 * 1024.0)
	rssDelta := ietsRSSMiB - nixRSSMiB
	rssRatio := 1.0
	if nixRes.Process.PeakRSSBytes > 0 && ietsRes.Process.PeakRSSBytes > 0 {
		rssRatio = float64(ietsRes.Process.PeakRSSBytes) / float64(nixRes.Process.PeakRSSBytes)
	}

	arenaComp := ArenaVsGCComparison{
		NixGCTotalBytes: nixRes.Derived.GCTotalBytes,
		NixGCTimeMs:     nixRes.Derived.GCTimeMs,
		NixGCCycles:     nixRes.Derived.GCCycles,
	}
	if ietsRes.IetsStats != nil {
		arenaComp.IetsArenaBytes = ietsRes.IetsStats.ArenaBytes
		arenaComp.IetsArenaMappedBytes = ietsRes.IetsStats.ArenaMappedBytes
		arenaComp.IetsCompileMs = ietsRes.IetsStats.CompileMs
	} else {
		arenaComp.IetsArenaBytes = ietsRes.Derived.GCTotalBytes
	}
	if arenaComp.NixGCTotalBytes > 0 && arenaComp.IetsArenaBytes > 0 {
		arenaComp.ArenaToGCRatio = float64(arenaComp.IetsArenaBytes) / float64(arenaComp.NixGCTotalBytes)
	}

	tc := ThunkCallComparison{}
	if nixRes.NixStats != nil {
		tc.NixThunks = nixRes.NixStats.NrThunks
		tc.NixFunctionCalls = nixRes.NixStats.NrFunctionCalls
	}
	if ietsRes.IetsStats != nil {
		tc.IetsThunks = ietsRes.IetsStats.Thunks
		tc.IetsFunctionCalls = ietsRes.IetsStats.Calls
	} else if ietsRes.NixStats != nil {
		tc.IetsThunks = ietsRes.NixStats.NrThunks
		tc.IetsFunctionCalls = ietsRes.NixStats.NrFunctionCalls
	}
	if tc.NixThunks > 0 {
		tc.ThunkRatio = float64(tc.IetsThunks) / float64(tc.NixThunks)
	}
	if tc.NixFunctionCalls > 0 {
		tc.CallRatio = float64(tc.IetsFunctionCalls) / float64(tc.NixFunctionCalls)
	}

	winner := "tie"
	switch {
	case nixExit != ietsExit || !equiv:
		winner = "mismatch"
	case evalFailed:
		winner = "error"
	case speedup >= 1.05:
		winner = "iets"
	case speedup <= 0.95:
		winner = "nix"
	}

	var wallStats, rssStats *stats.StatDiff
	if !evalFailed && equiv && runs >= 2 && nixRes != nil && ietsRes != nil &&
		nixRes.MultiRun != nil && ietsRes.MultiRun != nil &&
		len(nixRes.MultiRun.IndividualRuns) >= 2 && len(ietsRes.MultiRun.IndividualRuns) >= 2 {
		nixWalls := make([]float64, len(nixRes.MultiRun.IndividualRuns))
		nixRSS := make([]float64, len(nixRes.MultiRun.IndividualRuns))
		for i, r := range nixRes.MultiRun.IndividualRuns {
			nixWalls[i] = r.WallMs
			nixRSS[i] = float64(r.PeakRSSBytes) / (1024.0 * 1024.0)
		}
		ietsWalls := make([]float64, len(ietsRes.MultiRun.IndividualRuns))
		ietsRSS := make([]float64, len(ietsRes.MultiRun.IndividualRuns))
		for i, r := range ietsRes.MultiRun.IndividualRuns {
			ietsWalls[i] = r.WallMs
			ietsRSS[i] = float64(r.PeakRSSBytes) / (1024.0 * 1024.0)
		}
		ws := stats.CompareSamples(nixWalls, ietsWalls)
		rs := stats.CompareSamples(nixRSS, ietsRSS)
		wallStats = &ws
		rssStats = &rs
	}

	return &DuelResult{
		SchemaVersion:    "1",
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
		Target:           target,
		Runs:             runs,
		Winner:           winner,
		SpeedupFactor:    speedup,
		WallDeltaMs:      wallDelta,
		RSSDeltaMiB:      rssDelta,
		RSSRatio:         rssRatio,
		ArenaVsGC:        arenaComp,
		ThunkCallDiff:    tc,
		OutputEquivalent: equiv,
		OutputNote:       outNote,
		NixExitCode:      nixExit,
		IetsExitCode:     ietsExit,
		NixStderr:        nixStderr,
		IetsStderr:       ietsStderr,
		EvalFailed:       evalFailed,
		WallStats:        wallStats,
		RSSStats:         rssStats,
		NixProfile:       nixRes,
		IetsProfile:      ietsRes,
		Comparison:       comp,
	}
}

func checkOutputEquivalence(nixRes, ietsRes *profile.ProfileResult) (bool, string) {
	if nixRes.ExitCode != ietsRes.ExitCode {
		return false, fmt.Sprintf("MISMATCH: exit codes differ (`nix`=%d vs `iets`=%d)", nixRes.ExitCode, ietsRes.ExitCode)
	}
	if nixRes.ExitCode != 0 {
		return false, fmt.Sprintf("FAILED: both evaluators exited with non-zero code %d", nixRes.ExitCode)
	}
	if nixRes.StdoutHash != "" && ietsRes.StdoutHash != "" {
		if nixRes.StdoutHash == ietsRes.StdoutHash {
			return true, fmt.Sprintf("Exact match (both exited 0; SHA-256 `%s`)", nixRes.StdoutHash[:min(12, len(nixRes.StdoutHash))])
		}
		return false, fmt.Sprintf("MISMATCH: normalized stdout diverged (`nix` preview: %q vs `iets` preview: %q)",
			nixRes.StdoutPreview, ietsRes.StdoutPreview)
	}
	if strings.TrimSpace(nixRes.StdoutPreview) == strings.TrimSpace(ietsRes.StdoutPreview) {
		return true, "Exact match (both exited 0; stdout previews identical)"
	}
	return false, fmt.Sprintf("MISMATCH: stdout diverged (`nix`: %q vs `iets`: %q)",
		nixRes.StdoutPreview, ietsRes.StdoutPreview)
}

// FormatDuelLLM renders a crisp Markdown differential benchmark report comparing `nix` vs `iets`.
func FormatDuelLLM(d *DuelResult) string {
	var b strings.Builder
	invalidSpeedup := d.EvalFailed || !d.OutputEquivalent
	badge := strings.ToUpper(d.Winner)
	if !invalidSpeedup {
		if d.Winner == "iets" && d.SpeedupFactor > 0 {
			badge = fmt.Sprintf("iets %.2fx faster", d.SpeedupFactor)
		} else if d.Winner == "nix" && d.SpeedupFactor > 0 {
			badge = fmt.Sprintf("nix %.2fx faster", 1.0/d.SpeedupFactor)
		}
	} else if d.EvalFailed && d.Winner != "mismatch" {
		badge = "EVAL ERROR"
	}
	fmt.Fprintf(&b, "# Cross-Evaluator Differential Benchmark (`nix` vs `iets`) — **%s**\n\n", badge)

	if d.Target != "" {
		fmt.Fprintf(&b, "- **Target**: `%s`\n", d.Target)
	}
	if d.NixProfile != nil && d.IetsProfile != nil {
		fmt.Fprintf(&b, "- **Evaluators**: `%s` vs `%s` (median of %d run(s))\n",
			d.NixProfile.NixVersion, d.IetsProfile.NixVersion, d.Runs)
	}
	eqTag := "PASS"
	if !d.OutputEquivalent || d.EvalFailed {
		eqTag = "FAIL"
	}
	fmt.Fprintf(&b, "- **Output Equivalence**: **%s** — %s\n\n", eqTag, d.OutputNote)

	if d.EvalFailed {
		b.WriteString("> **Evaluator Failure** — Speedup comparison suppressed because at least one evaluator exited non-zero.\n")
		if d.NixExitCode != 0 {
			fmt.Fprintf(&b, "> - **`nix` exit code**: `%d`\n", d.NixExitCode)
			if d.NixStderr != "" {
				fmt.Fprintf(&b, "> ```\n> %s\n> ```\n", strings.ReplaceAll(d.NixStderr, "\n", "\n> "))
			}
		}
		if d.IetsExitCode != 0 {
			fmt.Fprintf(&b, "> - **`iets` exit code**: `%d`\n", d.IetsExitCode)
			if d.IetsStderr != "" {
				fmt.Fprintf(&b, "> ```\n> %s\n> ```\n", strings.ReplaceAll(d.IetsStderr, "\n", "\n> "))
			}
		}
		b.WriteString("\n")
	}

	// 1. Headline side-by-side table
	b.WriteString("## 1. Headline Comparison (`nix` baseline vs `iets` candidate)\n\n")
	b.WriteString("| Metric | `nix` | `iets` | Delta / Ratio |\n")
	b.WriteString("| --- | ---: | ---: | ---: |\n")

	nixWall, ietsWall := 0.0, 0.0
	nixRSS, ietsRSS := 0.0, 0.0
	nixCPU, ietsCPU := 0.0, 0.0
	if d.NixProfile != nil {
		nixWall = d.NixProfile.WallMs
		nixRSS = float64(d.NixProfile.Process.PeakRSSBytes) / (1024.0 * 1024.0)
		nixCPU = d.NixProfile.Derived.EvalCPUMs
	}
	if d.IetsProfile != nil {
		ietsWall = d.IetsProfile.WallMs
		ietsRSS = float64(d.IetsProfile.Process.PeakRSSBytes) / (1024.0 * 1024.0)
		ietsCPU = d.IetsProfile.Derived.EvalCPUMs
	}
	if invalidSpeedup {
		fmt.Fprintf(&b, "| Wall Time | %.1f ms | %.1f ms | N/A (comparison invalid) |\n", nixWall, ietsWall)
	} else {
		wallExtra := ""
		if d.WallStats != nil {
			wallExtra = " · " + d.WallStats.FormatBenchstat()
		}
		fmt.Fprintf(&b, "| Wall Time | %.1f ms | %.1f ms | %+.1f ms (**%.2fx** speedup)%s |\n",
			nixWall, ietsWall, d.WallDeltaMs, d.SpeedupFactor, wallExtra)
	}
	fmt.Fprintf(&b, "| Eval CPU Time | %.1f ms | %.1f ms | %+.1f ms |\n",
		nixCPU, ietsCPU, ietsCPU-nixCPU)
	rssExtra := ""
	if d.RSSStats != nil {
		rssExtra = " · " + d.RSSStats.FormatBenchstat()
	}
	fmt.Fprintf(&b, "| Peak RSS | %.1f MiB | %.1f MiB | %+.1f MiB (%.2fx)%s |\n",
		nixRSS, ietsRSS, d.RSSDeltaMiB, d.RSSRatio, rssExtra)
	fmt.Fprintf(&b, "| Allocations (GC vs Bump Arena) | %.2f MiB (Boehm GC) | %.2f MiB (bump arena) | %.2fx |\n",
		float64(d.ArenaVsGC.NixGCTotalBytes)/(1024.0*1024.0),
		float64(d.ArenaVsGC.IetsArenaBytes)/(1024.0*1024.0),
		d.ArenaVsGC.ArenaToGCRatio)
	fmt.Fprintf(&b, "| Thunks Created | %d | %d | %.2fx |\n",
		d.ThunkCallDiff.NixThunks, d.ThunkCallDiff.IetsThunks, d.ThunkCallDiff.ThunkRatio)
	fmt.Fprintf(&b, "| Function Calls | %d | %d | %.2fx |\n",
		d.ThunkCallDiff.NixFunctionCalls, d.ThunkCallDiff.IetsFunctionCalls, d.ThunkCallDiff.CallRatio)
	b.WriteString("\n")

	if !invalidSpeedup && (d.WallStats != nil || d.RSSStats != nil) {
		b.WriteString("### Statistical Confidence\n\n")
		if d.WallStats != nil {
			sig := "not significant"
			if d.WallStats.Significant {
				sig = "statistically significant"
			}
			fmt.Fprintf(&b, "- **Wall Time**: %s · 95%% CI `[%+.1f%%, %+.1f%%]` (%s, %s)\n",
				d.WallStats.FormatBenchstat(), d.WallStats.CILowPct, d.WallStats.CIHighPct, d.WallStats.Test, sig)
		}
		if d.RSSStats != nil {
			sig := "not significant"
			if d.RSSStats.Significant {
				sig = "statistically significant"
			}
			fmt.Fprintf(&b, "- **Peak RSS**: %s · 95%% CI `[%+.1f%%, %+.1f%%]` (%s, %s)\n",
				d.RSSStats.FormatBenchstat(), d.RSSStats.CILowPct, d.RSSStats.CIHighPct, d.RSSStats.Test, sig)
		}
		b.WriteString("\n")
	}

	// 2. Allocator & Execution Model Breakdown
	b.WriteString("## 2. Boehm GC (`nix`) vs Bump Arena (`iets`)\n\n")
	fmt.Fprintf(&b, "- **`nix` Boehm GC**: %.2f MiB total allocated across %d GC cycle(s) (%.1f ms GC pause time)\n",
		float64(d.ArenaVsGC.NixGCTotalBytes)/(1024.0*1024.0), d.ArenaVsGC.NixGCCycles, d.ArenaVsGC.NixGCTimeMs)
	fmt.Fprintf(&b, "- **`iets` Bump Arena**: %.2f MiB allocated (%.1f MiB mapped), IR compile %.2f ms (no mid-eval GC)\n\n",
		float64(d.ArenaVsGC.IetsArenaBytes)/(1024.0*1024.0),
		float64(d.ArenaVsGC.IetsArenaMappedBytes)/(1024.0*1024.0),
		d.ArenaVsGC.IetsCompileMs)

	if d.IetsProfile != nil && d.IetsProfile.IetsStats != nil && len(d.IetsProfile.IetsStats.TopBuckets) > 0 {
		b.WriteString("### Top `iets` Arena Object Buckets\n\n")
		b.WriteString("| Kind | Count | Bytes | Share |\n")
		b.WriteString("| --- | ---: | ---: | ---: |\n")
		tot := float64(max(int64(1), d.IetsProfile.IetsStats.ArenaBytes))
		for _, bk := range d.IetsProfile.IetsStats.TopBuckets[:min(6, len(d.IetsProfile.IetsStats.TopBuckets))] {
			fmt.Fprintf(&b, "| `%s` | %d | %.2f MiB | %.1f%% |\n",
				bk.Kind, bk.Count, float64(bk.Bytes)/(1024.0*1024.0), 100.0*float64(bk.Bytes)/tot)
		}
		b.WriteString("\n")
	}

	// 3. Hotspot, Dominator, and Anomaly differences from compare.Compare
	if d.Comparison != nil {
		if len(d.Comparison.HotspotChanges) > 0 {
			b.WriteString("## 3. Hotspot Shifts (`nix` -> `iets`)\n\n")
			b.WriteString("| Function | `nix` | `iets` | Shift |\n")
			b.WriteString("| --- | ---: | ---: | ---: |\n")
			for _, h := range d.Comparison.HotspotChanges[:min(8, len(d.Comparison.HotspotChanges))] {
				fmt.Fprintf(&b, "| `%s` | %.1f%% | %.1f%% | %+.1f pp |\n",
					h.Display, h.BeforePct, h.AfterPct, h.DeltaPctPts)
			}
			b.WriteString("\n")
		}
		if len(d.Comparison.DominatorChanges) > 0 {
			b.WriteString("## 4. Dominator Choke-Point Shifts\n\n")
			b.WriteString("| Frame | `nix` Retained | `iets` Retained | Shift |\n")
			b.WriteString("| --- | ---: | ---: | ---: |\n")
			for _, h := range d.Comparison.DominatorChanges[:min(6, len(d.Comparison.DominatorChanges))] {
				fmt.Fprintf(&b, "| `%s` | %.1f%% | %.1f%% | %+.1f pp |\n",
					h.Display, h.BeforePct, h.AfterPct, h.DeltaPctPts)
			}
			b.WriteString("\n")
		}
		if len(d.Comparison.ResolvedAnomalies) > 0 || len(d.Comparison.NewAnomalies) > 0 || d.Comparison.SkippedIncomparableAnomalies > 0 {
			b.WriteString("## 5. Anomaly Differences\n\n")
			for _, a := range d.Comparison.ResolvedAnomalies {
				fmt.Fprintf(&b, "- **Only on `nix`**: %s\n", a)
			}
			for _, a := range d.Comparison.NewAnomalies {
				fmt.Fprintf(&b, "- **Only on `iets`**: %s\n", a)
			}
			if d.Comparison.SkippedIncomparableAnomalies > 0 {
				fmt.Fprintf(&b, "- *Note: %d evaluator-specific primop-counter anomaly(ies) omitted from cross-evaluator diff because `iets` does not emit per-primop counters.*\n",
					d.Comparison.SkippedIncomparableAnomalies)
			}
			b.WriteString("\n")
		}
	}

	return b.String()
}

// FormatDuelJSON serializes DuelResult as indented JSON.
func FormatDuelJSON(d *DuelResult) (string, error) {
	return report.MarshalJSON(d)
}

func filterOutFlag(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a == flag {
			continue
		}
		out = append(out, a)
	}
	return out
}

func containsAnyFlag(args []string, flags ...string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f {
				return true
			}
		}
	}
	return false
}

func describeDuelTarget(opts DuelOptions) string {
	switch {
	case opts.Installable != "":
		return opts.Installable
	case opts.File != "":
		return opts.File
	case opts.Expr != "":
		s := strings.TrimSpace(opts.Expr)
		if len(s) > 80 {
			return s[:80] + "..."
		}
		return s
	default:
		return "<unknown>"
	}
}
