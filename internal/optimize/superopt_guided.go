package optimize

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/superopt"
)

// HotSuperopt links a hot user file/line from the runtime profile to an E-Graph
// superoptimization discovered via superopt.Run, ranked by RuntimePct * (OriginalCost - BestCost).
type HotSuperopt struct {
	Optimization superopt.Optimization `json:"optimization"`
	HotFrame     string                `json:"hot_frame"`
	RuntimePct   float64               `json:"runtime_pct"`
	Correlation  string                `json:"correlation"` // "line_match" or "file_hot"
	CostDrop     float64               `json:"cost_drop"`
	ImpactScore  float64               `json:"impact_score"` // RuntimePct * (OriginalCost - BestCost)
}

type lineHeatEntry struct {
	line int
	pct  float64
	disp string
}

// resolveSuperoptTarget chooses the E-Graph cost model target ("nix", "iets", or "both").
func resolveSuperoptTarget(requested, evaluator string) string {
	t := strings.ToLower(strings.TrimSpace(requested))
	if t == "" {
		if strings.ToLower(strings.TrimSpace(evaluator)) == egraph.TargetIets {
			t = egraph.TargetIets
		} else {
			t = egraph.TargetNix
		}
	}
	return egraph.CostModelForTarget(t).Target
}

// analyzeProfileGuidedSuperopt runs E-Graph superoptimization over hot user files and/or
// inline --expr, then correlates and ranks discovered rewrites by RuntimePct * CostDrop.
func analyzeProfileGuidedSuperopt(
	ctx context.Context,
	targets []string,
	inlineExpr string,
	costTarget string,
	fileHeat map[string]float64,
	lineHeats map[string][]lineHeatEntry,
) []HotSuperopt {
	var allOpts []superopt.Optimization

	// 1. Run superopt across user files discovered from the profile (and explicit LintPaths).
	var hotFiles []string
	for _, p := range targets {
		if st, err := os.Stat(p); err != nil {
			continue
		} else if !st.IsDir() && fileHeat[canonicalFile(p)] <= 0 {
			// Skip cold single files that did not appear in runtime hotspots.
			continue
		}
		hotFiles = append(hotFiles, p)
	}
	if len(hotFiles) > 0 {
		srep, err := superopt.Run(ctx, superopt.Options{
			Paths:  hotFiles,
			Target: costTarget,
		})
		if err == nil && srep != nil {
			allOpts = append(allOpts, srep.Optimizations...)
		}
	}

	// 2. Also superoptimize inline `--expr` if provided and present in the profile heat map.
	if strings.TrimSpace(inlineExpr) != "" && fileHeat["<expr>"] > 0 {
		exprOpts := runSuperoptOnInlineExpr(ctx, inlineExpr, costTarget)
		allOpts = append(allOpts, exprOpts...)
	}

	return correlateSuperoptCandidates(allOpts, fileHeat, lineHeats)
}

// runSuperoptOnInlineExpr runs full AST subtree superoptimization on an inline Nix expression
// by evaluating it through a temporary .nix file (preserving exact line/col spans), falling
// back to direct Expr mode if the root expression itself is a bare candidate.
func runSuperoptOnInlineExpr(ctx context.Context, expr, costTarget string) []superopt.Optimization {
	tmpDir, err := os.MkdirTemp("", "nixperf-opt-superopt-*")
	if err == nil {
		defer os.RemoveAll(tmpDir)
		tmpFile := filepath.Join(tmpDir, "expr.nix")
		if writeErr := os.WriteFile(tmpFile, []byte(expr), 0o600); writeErr == nil {
			if srep, runErr := superopt.Run(ctx, superopt.Options{
				Paths:  []string{tmpFile},
				Target: costTarget,
			}); runErr == nil && srep != nil && len(srep.Optimizations) > 0 {
				out := make([]superopt.Optimization, len(srep.Optimizations))
				copy(out, srep.Optimizations)
				for i := range out {
					out[i].File = "<expr>"
				}
				return out
			}
		}
	}
	srep, err := superopt.Run(ctx, superopt.Options{
		Expr:   expr,
		Target: costTarget,
	})
	if err != nil || srep == nil {
		return nil
	}
	return srep.Optimizations
}

// correlateSuperoptCandidates links discovered superoptimizations to runtime profile heat
// and ranks them descending by ImpactScore = RuntimePct * (OriginalCost - BestCost).
func correlateSuperoptCandidates(
	opts []superopt.Optimization,
	fileHeat map[string]float64,
	lineHeats map[string][]lineHeatEntry,
) []HotSuperopt {
	if len(opts) == 0 {
		return nil
	}
	var out []HotSuperopt
	for _, opt := range opts {
		costDrop := opt.OriginalCost - opt.BestCost
		if costDrop <= 0 {
			continue
		}
		key := canonicalFile(opt.File)
		endLine := opt.Line + strings.Count(opt.Original, "\n")

		bestPct := 0.0
		bestFrame := ""
		corrType := ""

		// Exact line/span match (within [opt.Line-1, endLine+1]) first.
		for _, lh := range lineHeats[key] {
			if lh.line >= opt.Line-1 && lh.line <= endLine+1 && lh.pct > bestPct {
				bestPct = lh.pct
				bestFrame = lh.disp
				corrType = "line_match"
			}
		}
		// Fallback to hot-file correlation when the file itself is hot in the profile.
		if corrType == "" && fileHeat[key] > 0 {
			bestPct = fileHeat[key]
			if key == "<expr>" {
				bestFrame = "<expr> (hot expr)"
			} else {
				bestFrame = filepath.Base(opt.File) + " (hot file)"
			}
			corrType = "file_hot"
		}
		if corrType == "" || bestPct <= 0 {
			continue
		}

		out = append(out, HotSuperopt{
			Optimization: opt,
			HotFrame:     bestFrame,
			RuntimePct:   bestPct,
			Correlation:  corrType,
			CostDrop:     costDrop,
			ImpactScore:  bestPct * costDrop,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ImpactScore != out[j].ImpactScore {
			return out[i].ImpactScore > out[j].ImpactScore
		}
		if (out[i].Correlation == "line_match") != (out[j].Correlation == "line_match") {
			return out[i].Correlation == "line_match"
		}
		if out[i].RuntimePct != out[j].RuntimePct {
			return out[i].RuntimePct > out[j].RuntimePct
		}
		if out[i].CostDrop != out[j].CostDrop {
			return out[i].CostDrop > out[j].CostDrop
		}
		if out[i].Optimization.File != out[j].Optimization.File {
			return out[i].Optimization.File < out[j].Optimization.File
		}
		return out[i].Optimization.Line < out[j].Optimization.Line
	})
	return out
}
