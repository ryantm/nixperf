package superopt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
)

// Options configures E-Graph superoptimization over expressions or files.
type Options struct {
	Expr          string // single Nix expression to superoptimize
	Prelude       string // optional `let ... in` or prelude bindings for live -verify/-bench (auto-synthesized if empty)
	Target        string // evaluator cost model target: "nix" (default), "iets", or "both"
	Paths         []string
	Excludes      []string
	MaxIterations int
	MaxNodes      int
	MinCostDrop   float64 // minimum calibrated cost reduction to report (default 50.0)
	TopK          int     // number of Pareto candidates per site (default 3)
	Verify        bool    // run live nix-instantiate / iets semantic equivalence check & NIX_SHOW_STATS benchmark
	Fix           bool    // apply safe non-overlapping superoptimizations in place
	FixDryRun     bool    // preview unified diffs without modifying files
	ShowDiff      bool
	Explain       bool // include algebraic derivation trace
}

// BenchComparison holds live Nix / iets evaluator verification and allocation metrics.
type BenchComparison struct {
	Verified           bool    `json:"verified"`
	EquivalenceErr     string  `json:"equivalence_err,omitempty"`
	IetsVerified       bool    `json:"iets_verified,omitempty"`
	IetsEquivalenceErr string  `json:"iets_equivalence_err,omitempty"`
	SynthesizedPrelude bool    `json:"synthesized_prelude,omitempty"`
	OrigValues         int64   `json:"orig_values"`
	OptValues          int64   `json:"opt_values"`
	ValuesDeltaPct     float64 `json:"values_delta_pct"`
	OrigEnvs           int64   `json:"orig_envs"`
	OptEnvs            int64   `json:"opt_envs"`
	EnvsDeltaPct       float64 `json:"envs_delta_pct"`
	OrigCalls          int64   `json:"orig_calls"`
	OptCalls           int64   `json:"opt_calls"`
	CallsDeltaPct      float64 `json:"calls_delta_pct"`
	OrigListElems      int64   `json:"orig_list_elems"`
	OptListElems       int64   `json:"opt_list_elems"`
	ListDeltaPct       float64 `json:"list_delta_pct"`
	OrigGCBytes        int64   `json:"orig_gc_bytes"`
	OptGCBytes         int64   `json:"opt_gc_bytes"`
	GCDeltaPct         float64 `json:"gc_delta_pct"`
}

// Optimization represents one discovered E-Graph superoptimization site.
type Optimization struct {
	File         string                 `json:"file"`
	Line         int                    `json:"line"`
	Col          int                    `json:"col"`
	Start        int                    `json:"start"`
	End          int                    `json:"end"`
	Original     string                 `json:"original"`
	Optimized    string                 `json:"optimized"`
	OriginalCost float64                `json:"original_cost"`
	BestCost     float64                `json:"best_cost"`
	CostSavedPct float64                `json:"cost_saved_pct"`
	RulesFired   []egraph.AppliedRule   `json:"rules_fired,omitempty"`
	Candidates   []egraph.Candidate     `json:"candidates,omitempty"`
	Stats        egraph.SaturationStats `json:"stats"`
	Benchmark    *BenchComparison       `json:"benchmark,omitempty"`
}

// Report summarizes a superoptimization run.
type Report struct {
	Target        string         `json:"target,omitempty"`
	FilesScanned  int            `json:"files_scanned"`
	SitesExplored int            `json:"sites_explored"`
	Optimizations []Optimization `json:"optimizations"`
	AppliedFixes  int            `json:"applied_fixes"`
	Diffs         []string       `json:"diffs,omitempty"`
	DurationMs    float64        `json:"duration_ms"`
}

// Run executes E-Graph superoptimization over either an inline expression or file paths.
func Run(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()
	cm := egraph.CostModelForTarget(opts.Target)
	cfg := egraph.DefaultSaturateConfig()
	cfg.Target = cm.Target
	if opts.MaxIterations > 0 {
		cfg.MaxIterations = opts.MaxIterations
	}
	if opts.MaxNodes > 0 {
		cfg.MaxNodes = opts.MaxNodes
	}
	if opts.MinCostDrop <= 0 {
		opts.MinCostDrop = 50.0
	}
	if opts.TopK <= 0 {
		opts.TopK = 3
	}

	rep := &Report{Target: cm.Target}

	if opts.Expr != "" {
		rep.FilesScanned = 1
		rep.SitesExplored = 1
		res, err := egraph.OptimizeExprForTarget(opts.Expr, cfg, cm.Target, opts.TopK)
		if err != nil {
			return nil, err
		}
		if res.Improved && (res.OriginalCost-res.BestCost) >= opts.MinCostDrop {
			savedPct := 0.0
			if res.OriginalCost > 0 {
				savedPct = 100.0 * (res.OriginalCost - res.BestCost) / res.OriginalCost
			}
			opt := Optimization{
				File:         "<expr>",
				Line:         1,
				Col:          1,
				Start:        0,
				End:          len(opts.Expr),
				Original:     res.Original,
				Optimized:    res.Optimized,
				OriginalCost: res.OriginalCost,
				BestCost:     res.BestCost,
				CostSavedPct: savedPct,
				RulesFired:   res.Stats.RulesFired,
				Candidates:   res.Candidates,
				Stats:        res.Stats,
			}
			if opts.Verify {
				prelude := opts.Prelude
				synthesized := false
				if strings.TrimSpace(prelude) == "" {
					prelude = SynthesizePrelude(opt.Original)
					synthesized = prelude != ""
				}
				opt.Benchmark = verifyAndBenchmark(ctx, prelude, opt.Original, opt.Optimized, cm.Target)
				if opt.Benchmark != nil {
					opt.Benchmark.SynthesizedPrelude = synthesized
				}
			}
			rep.Optimizations = append(rep.Optimizations, opt)
		}
		rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
		return rep, nil
	}

	paths := opts.Paths
	if len(paths) == 0 {
		paths = []string{"."}
	}
	files, err := lint.CollectNixFiles(paths, opts.Excludes, 0)
	if err != nil {
		return nil, err
	}
	rep.FilesScanned = len(files)

	for _, fpath := range files {
		src, err := os.ReadFile(fpath)
		if err != nil {
			continue
		}
		parsed := nixparse.ParseBytes(fpath, src)
		if len(parsed.Errors) > 0 || parsed.Root == nil {
			continue
		}
		fileOpts, explored := superoptimizeParsedFile(parsed, cfg, opts.MinCostDrop, opts.TopK)
		rep.SitesExplored += explored
		if len(fileOpts) == 0 {
			continue
		}
		rep.Optimizations = append(rep.Optimizations, fileOpts...)

		if opts.Fix || opts.FixDryRun || opts.ShowDiff {
			newSrc, applied := applySuperoptEdits(src, fileOpts)
			if applied > 0 {
				// Round-trip parse verification before accepting!
				check := nixparse.ParseBytes(fpath, newSrc)
				if len(check.Errors) == 0 && check.Root != nil {
					if opts.ShowDiff || opts.FixDryRun {
						rep.Diffs = append(rep.Diffs, lint.UnifiedDiff(fpath, src, newSrc))
					}
					if opts.Fix && !opts.FixDryRun {
						if err := os.WriteFile(fpath, newSrc, 0o644); err == nil {
							rep.AppliedFixes += applied
						}
					}
				}
			}
		}
	}

	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

// superoptimizeParsedFile walks the AST top-down with lexical scope tracking, saturates
// algebraic/collection candidate subtrees, and skips descendants of already-optimized spans.
func superoptimizeParsedFile(f *nixparse.File, cfg egraph.SaturateConfig, minDrop float64, topK int) ([]Optimization, int) {
	var out []Optimization
	explored := 0

	var walk func(e nixparse.Expr, shadowed map[string]bool)
	walk = func(e nixparse.Expr, shadowed map[string]bool) {
		if e == nil {
			return
		}
		e = nixparse.UnwrapParen(e)

		if isSuperoptCandidate(e) {
			explored++
			res, err := egraph.OptimizeNixExpr(e, f.Src, shadowed, cfg, topK)
			if err == nil && res.Improved && (res.OriginalCost-res.BestCost) >= minDrop && len(res.Stats.RulesFired) > 0 {
				sp := e.GetSpan()
				pos := f.Lines.LineCol(sp.Start)
				ln, col := pos.Line, pos.Col
				savedPct := 0.0
				if res.OriginalCost > 0 {
					savedPct = 100.0 * (res.OriginalCost - res.BestCost) / res.OriginalCost
				}
				out = append(out, Optimization{
					File:         f.Path,
					Line:         ln,
					Col:          col,
					Start:        sp.Start,
					End:          sp.End,
					Original:     res.Original,
					Optimized:    res.Optimized,
					OriginalCost: res.OriginalCost,
					BestCost:     res.BestCost,
					CostSavedPct: savedPct,
					RulesFired:   res.Stats.RulesFired,
					Candidates:   res.Candidates,
					Stats:        res.Stats,
				})
				// Do not recurse into an already-optimized outer span (avoids overlapping edits!).
				return
			}
		}

		// Recurse with proper lexical shadowing!
		switch n := e.(type) {
		case *nixparse.LambdaExpr:
			next := copyShadow(shadowed)
			if n.Param != "" {
				next[n.Param] = true
			}
			for _, fm := range n.Formals {
				// Standard Nixpkgs module/package formal `{ lib, ... }:` introduces nixpkgs `lib`,
				// rather than shadowing it with an unrelated value.
				if fm.Name != "lib" {
					next[fm.Name] = true
				}
				if fm.Default != nil {
					walk(fm.Default, next)
				}
			}
			walk(n.Body, next)
		case *nixparse.LetExpr:
			next := copyShadow(shadowed)
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
						next[nb.Path[0].Static] = true
					}
				case *nixparse.InheritBinding:
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic {
							next[seg.Static] = true
						}
					}
				}
			}
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					walk(nb.Value, next)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next)
					}
				}
			}
			walk(n.Body, next)
		case *nixparse.AttrSetExpr:
			next := shadowed
			if n.Rec {
				next = copyShadow(shadowed)
				for _, b := range n.Bindings {
					if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
						next[ab.Path[0].Static] = true
					}
				}
			}
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					walk(nb.Value, next)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next)
					}
				}
			}
		case *nixparse.AppExpr:
			walk(n.Fn, shadowed)
			walk(n.Arg, shadowed)
		case *nixparse.BinaryExpr:
			walk(n.Left, shadowed)
			walk(n.Right, shadowed)
		case *nixparse.UnaryExpr:
			walk(n.Expr, shadowed)
		case *nixparse.IfExpr:
			walk(n.Cond, shadowed)
			walk(n.Then, shadowed)
			walk(n.Else, shadowed)
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, shadowed)
			}
		case *nixparse.SelectExpr:
			walk(n.Target, shadowed)
			if n.Default != nil {
				walk(n.Default, shadowed)
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, shadowed)
			walk(n.Body, shadowed)
		case *nixparse.AssertExpr:
			walk(n.Cond, shadowed)
			walk(n.Body, shadowed)
		}
	}

	walk(f.Root, map[string]bool{})
	return out, explored
}

// isSuperoptCandidate is an ultra-fast O(1) AST trigger so we only invoke the E-Graph on
// expressions that can plausibly participate in algebraic/collection/fold/let optimizations.
func isSuperoptCandidate(e nixparse.Expr) bool {
	switch n := e.(type) {
	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		if len(args) == 0 {
			return false
		}
		path, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return false
		}
		switch path {
		case "map", "builtins.map", "filter", "builtins.filter",
			"builtins.concatLists", "lib.concatLists", "lib.lists.concatLists",
			"builtins.concatMap", "lib.concatMap", "lib.lists.concatMap",
			"builtins.foldl'", "lib.foldl'", "lib.foldl", "lib.lists.foldl", "lib.foldr", "lib.lists.foldr",
			"builtins.elem", "lib.elem", "lib.lists.elem",
			"builtins.any", "lib.any", "lib.lists.any",
			"builtins.all", "lib.all", "lib.lists.all",
			"builtins.length", "lib.length",
			"builtins.head", "lib.head",
			"builtins.tail", "lib.tail",
			"builtins.elemAt", "lib.elemAt",
			"builtins.attrNames", "lib.attrNames",
			"builtins.attrValues", "lib.attrValues",
			"builtins.hasAttr", "lib.hasAttr",
			"builtins.mapAttrs", "lib.mapAttrs",
			"builtins.listToAttrs", "lib.listToAttrs",
			"lib.filterAttrs", "lib.attrsets.filterAttrs",
			"lib.mapAttrsToList", "lib.attrsets.mapAttrsToList",
			"lib.reverseList", "lib.lists.reverseList",
			"lib.pipe", "lib.trivial.pipe",
			"lib.concatMapStrings", "lib.concatMapStringsSep":
			return true
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokConcat {
			// Check for 3+ way concat chain
			if lb, ok := nixparse.UnwrapParen(n.Left).(*nixparse.BinaryExpr); ok && lb.Op == nixparse.TokConcat {
				return true
			}
			if rb, ok := nixparse.UnwrapParen(n.Right).(*nixparse.BinaryExpr); ok && rb.Op == nixparse.TokConcat {
				return true
			}
		}
		if n.Op == nixparse.TokEq || n.Op == nixparse.TokNeq || n.Op == nixparse.TokGt || n.Op == nixparse.TokLt || n.Op == nixparse.TokGeq || n.Op == nixparse.TokLeq {
			if isSuperoptCandidate(n.Left) || isSuperoptCandidate(n.Right) {
				return true
			}
		}
	case *nixparse.LetExpr:
		// Small acyclic let blocks whose body is a collection expression
		if len(n.Bindings) >= 1 && len(n.Bindings) <= 6 && isSuperoptCandidate(n.Body) {
			return true
		}
	}
	return false
}

func copyShadow(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func applySuperoptEdits(src []byte, opts []Optimization) ([]byte, int) {
	sorted := make([]Optimization, len(opts))
	copy(sorted, opts)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start < sorted[j].Start })

	var b strings.Builder
	b.Grow(len(src) + 64)
	cursor := 0
	applied := 0
	for _, o := range sorted {
		if o.Start < cursor || o.End > len(src) || o.Start >= o.End {
			continue
		}
		b.Write(src[cursor:o.Start])
		b.WriteString(o.Optimized)
		cursor = o.End
		applied++
	}
	b.Write(src[cursor:])
	return []byte(b.String()), applied
}

func verifyAndBenchmark(ctx context.Context, prelude, orig, opt, target string) *BenchComparison {
	bc := &BenchComparison{}
	wrap := func(body string) string {
		if strings.TrimSpace(prelude) != "" {
			return prelude + "\n(" + body + ")"
		}
		return "(" + body + ")"
	}
	eqExpr := wrap("let __orig = (" + orig + "); __opt = (" + opt + "); in __orig == __opt")

	_, nixErr := exec.LookPath("nix-instantiate")
	_, ietsErr := exec.LookPath("iets")

	wantIets := target == egraph.TargetIets || target == egraph.TargetBoth
	if wantIets {
		if ietsErr != nil {
			bc.IetsEquivalenceErr = "iets not found on PATH"
		} else {
			out, err := exec.CommandContext(ctx, "iets", "eval", "--strict", "-E", eqExpr).Output()
			if err != nil {
				bc.IetsEquivalenceErr = fmt.Sprintf("iets eval failed: %v", err)
			} else if strings.TrimSpace(string(out)) != "true" {
				bc.IetsEquivalenceErr = fmt.Sprintf("iets semantic mismatch: orig == opt evaluated to %q", strings.TrimSpace(string(out)))
			} else {
				bc.IetsVerified = true
			}
		}
	}

	if nixErr != nil {
		if target == egraph.TargetIets && bc.IetsVerified {
			bc.Verified = true
			return bc
		}
		bc.EquivalenceErr = "nix-instantiate not found on PATH"
		return bc
	}

	// 1. Differential semantic equality check on Nix
	out, err := exec.CommandContext(ctx, "nix-instantiate", "--eval", "--strict", "-E", eqExpr).Output()
	if err != nil {
		bc.EquivalenceErr = fmt.Sprintf("eval failed: %v", err)
		return bc
	}
	if strings.TrimSpace(string(out)) != "true" {
		bc.EquivalenceErr = fmt.Sprintf("semantic mismatch: orig == opt evaluated to %q", strings.TrimSpace(string(out)))
		return bc
	}
	if target == egraph.TargetIets && ietsErr == nil && !bc.IetsVerified {
		bc.EquivalenceErr = bc.IetsEquivalenceErr
		return bc
	}
	if target == egraph.TargetBoth && ietsErr == nil && !bc.IetsVerified {
		bc.EquivalenceErr = bc.IetsEquivalenceErr
		return bc
	}
	bc.Verified = true

	// 2. Measure NIX_SHOW_STATS for orig vs opt
	stOrig, err1 := runNixStats(ctx, wrap(orig))
	stOpt, err2 := runNixStats(ctx, wrap(opt))
	if err1 != nil || err2 != nil || stOrig == nil || stOpt == nil {
		return bc
	}
	bc.OrigValues, bc.OptValues = stOrig.Values.Number, stOpt.Values.Number
	bc.ValuesDeltaPct = pctDelta(bc.OrigValues, bc.OptValues)
	bc.OrigEnvs, bc.OptEnvs = stOrig.Envs.Number, stOpt.Envs.Number
	bc.EnvsDeltaPct = pctDelta(bc.OrigEnvs, bc.OptEnvs)
	bc.OrigCalls, bc.OptCalls = stOrig.NrFunctionCalls, stOpt.NrFunctionCalls
	bc.CallsDeltaPct = pctDelta(bc.OrigCalls, bc.OptCalls)
	bc.OrigListElems, bc.OptListElems = stOrig.List.Elements, stOpt.List.Elements
	bc.ListDeltaPct = pctDelta(bc.OrigListElems, bc.OptListElems)
	bc.OrigGCBytes, bc.OptGCBytes = stOrig.GC.TotalBytes, stOpt.GC.TotalBytes
	bc.GCDeltaPct = pctDelta(bc.OrigGCBytes, bc.OptGCBytes)
	return bc
}

func runNixStats(ctx context.Context, expr string) (*profile.NixStats, error) {
	tmpDir, err := os.MkdirTemp("", "nixperf-superopt-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	statsPath := filepath.Join(tmpDir, "stats.json")

	cmd := exec.CommandContext(ctx, "nix-instantiate", "--eval", "--strict", "-E", expr)
	cmd.Env = append(os.Environ(), "NIX_SHOW_STATS=1", "NIX_SHOW_STATS_PATH="+statsPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(statsPath)
	if err != nil {
		return nil, err
	}
	return profile.ParseNixStats(raw)
}

func pctDelta(before, after int64) float64 {
	if before == 0 {
		return 0
	}
	return 100.0 * float64(after-before) / float64(before)
}

// FormatLLM renders a concise, structured Markdown report for LLMs and developers.
func FormatLLM(rep *Report, explain bool) string {
	var b strings.Builder
	b.WriteString("# nixperf E-Graph Superoptimization Report\n\n")
	if rep.Target != "" {
		fmt.Fprintf(&b, "- **Target evaluator**: `%s` | **Files scanned**: %d | **Candidate sites explored**: %d | **Optimizations found**: %d | **Duration**: %.1f ms\n",
			rep.Target, rep.FilesScanned, rep.SitesExplored, len(rep.Optimizations), rep.DurationMs)
	} else {
		fmt.Fprintf(&b, "- **Files scanned**: %d | **Candidate sites explored**: %d | **Optimizations found**: %d | **Duration**: %.1f ms\n",
			rep.FilesScanned, rep.SitesExplored, len(rep.Optimizations), rep.DurationMs)
	}
	if rep.AppliedFixes > 0 {
		fmt.Fprintf(&b, "- **Applied fixes**: %d\n", rep.AppliedFixes)
	}
	b.WriteString("\n")

	if len(rep.Optimizations) == 0 {
		b.WriteString("No higher-efficiency equivalent expressions discovered within the E-Graph cost model.\n")
		return b.String()
	}

	for i, o := range rep.Optimizations {
		fmt.Fprintf(&b, "## %d. `%s:%d:%d` — Cost `%.0f` -> `%.0f` (**-%.1f%%**)\n\n",
			i+1, o.File, o.Line, o.Col, o.OriginalCost, o.BestCost, o.CostSavedPct)
		fmt.Fprintf(&b, "- **Before**: `%s`\n", o.Original)
		fmt.Fprintf(&b, "- **After**:  `%s`\n", o.Optimized)
		if explain && len(o.RulesFired) > 0 {
			names := make([]string, len(o.RulesFired))
			for j, r := range o.RulesFired {
				names[j] = r.Rule
			}
			fmt.Fprintf(&b, "- **Algebraic derivation** (%d iters, %d e-classes, %d e-nodes): `%s`\n",
				o.Stats.Iterations, o.Stats.Classes, o.Stats.Nodes, strings.Join(names, " -> "))
		}
		if o.Benchmark != nil {
			bc := o.Benchmark
			if bc.Verified {
				extra := ""
				if bc.IetsVerified {
					extra += " + iets PASS"
				}
				if bc.SynthesizedPrelude {
					extra += " (auto-synthesized prelude)"
				}
				fmt.Fprintf(&b, "- **Live Nix Verification**: PASS (`orig == opt` is `true`)%s\n", extra)
				if bc.OrigValues > 0 || bc.OrigCalls > 0 {
					fmt.Fprintf(&b, "  - Values: `%d` -> `%d` (%+.1f%%) | Envs: `%d` -> `%d` (%+.1f%%) | Calls: `%d` -> `%d` (%+.1f%%) | List elems: `%d` -> `%d` (%+.1f%%) | GC bytes: `%d` -> `%d` (%+.1f%%)\n",
						bc.OrigValues, bc.OptValues, bc.ValuesDeltaPct,
						bc.OrigEnvs, bc.OptEnvs, bc.EnvsDeltaPct,
						bc.OrigCalls, bc.OptCalls, bc.CallsDeltaPct,
						bc.OrigListElems, bc.OptListElems, bc.ListDeltaPct,
						bc.OrigGCBytes, bc.OptGCBytes, bc.GCDeltaPct)
				}
			} else {
				fmt.Fprintf(&b, "- **Live Nix Verification**: FAILED (%s)\n", bc.EquivalenceErr)
			}
		}
		b.WriteString("\n")
	}

	if len(rep.Diffs) > 0 {
		b.WriteString("## Unified Diffs\n\n```diff\n")
		for _, d := range rep.Diffs {
			b.WriteString(d)
		}
		b.WriteString("```\n")
	}
	return b.String()
}

// FormatText renders a compact CLI text summary.
func FormatText(rep *Report, explain bool) string {
	var b strings.Builder
	for _, o := range rep.Optimizations {
		fmt.Fprintf(&b, "%s:%d:%d: superopt cost %.0f -> %.0f (-%.1f%%)\n",
			o.File, o.Line, o.Col, o.OriginalCost, o.BestCost, o.CostSavedPct)
		fmt.Fprintf(&b, "  - %s\n  + %s\n", o.Original, o.Optimized)
		if explain && len(o.RulesFired) > 0 {
			names := make([]string, len(o.RulesFired))
			for j, r := range o.RulesFired {
				names[j] = r.Rule
			}
			fmt.Fprintf(&b, "  rules: %s\n", strings.Join(names, " -> "))
		}
		if o.Benchmark != nil && o.Benchmark.Verified {
			bc := o.Benchmark
			fmt.Fprintf(&b, "  verified: vals %+.1f%%, envs %+.1f%%, calls %+.1f%%, list %+.1f%%, gc %+.1f%%\n",
				bc.ValuesDeltaPct, bc.EnvsDeltaPct, bc.CallsDeltaPct, bc.ListDeltaPct, bc.GCDeltaPct)
		}
	}
	fmt.Fprintf(&b, "superopt: %d files scanned, %d sites explored, %d optimizations (%.1f ms)\n",
		rep.FilesScanned, rep.SitesExplored, len(rep.Optimizations), rep.DurationMs)
	for _, d := range rep.Diffs {
		b.WriteString(d)
	}
	return b.String()
}

// FormatJSON renders Report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
