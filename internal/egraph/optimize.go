package egraph

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// OptimizeExpr parses and optimizes a Nix expression string using Equality Saturation.
func OptimizeExpr(expr string, cfg SaturateConfig) (*OptimizeResult, error) {
	return OptimizeExprForTarget(expr, cfg, cfg.Target, 3)
}

// OptimizeExprWithTopK optimizes a Nix expression string and returns up to topK Pareto candidates.
func OptimizeExprWithTopK(expr string, cfg SaturateConfig, topK int) (*OptimizeResult, error) {
	return OptimizeExprForTarget(expr, cfg, cfg.Target, topK)
}

// OptimizeExprForTarget optimizes a Nix expression string using the cost model calibrated
// for the given evaluator target ("nix", "iets", or "both").
func OptimizeExprForTarget(expr string, cfg SaturateConfig, target string, topK int) (*OptimizeResult, error) {
	src := []byte(expr)
	parsed := nixparse.ParseBytes("<egraph>", src)
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		return nil, fmt.Errorf("parse error: %d errors", len(parsed.Errors))
	}
	if target == "" {
		target = cfg.Target
	}
	return OptimizeNixExprWithCostModel(parsed.Root, src, nil, cfg, CostModelForTarget(target), topK)
}

// OptimizeNixExpr runs Equality Saturation over a nixparse.Expr subtree using the default Nix cost model.
func OptimizeNixExpr(expr nixparse.Expr, src []byte, shadowed map[string]bool, cfg SaturateConfig, topK int) (*OptimizeResult, error) {
	return OptimizeNixExprWithCostModel(expr, src, shadowed, cfg, CostModelForTarget(cfg.Target), topK)
}

// OptimizeNixExprWithCostModel runs Equality Saturation over a nixparse.Expr subtree with a specific cost model.
// It computes the calibrated cost before and after saturation (plus CSE / let-floating),
// and verifies that the extracted candidate parses cleanly as valid Nix syntax.
func OptimizeNixExprWithCostModel(expr nixparse.Expr, src []byte, shadowed map[string]bool, cfg SaturateConfig, cm NixCostModel, topK int) (*OptimizeResult, error) {
	if expr == nil {
		return nil, fmt.Errorf("nil expression")
	}
	sp := expr.GetSpan()
	origText := ""
	if sp.Start >= 0 && sp.End <= len(src) && sp.Start < sp.End {
		origText = strings.TrimSpace(string(src[sp.Start:sp.End]))
	}

	g := New()
	if cfg.MaxNodes > 0 {
		g.MaxNodes = cfg.MaxNodes
	}
	root := g.LowerExpr(expr, src, shadowed)
	if root == InvalidClass {
		return nil, fmt.Errorf("failed to lower expression")
	}

	_, origCost := g.ExtractBest(root, cm)

	stats := g.Saturate(cfg)
	// Run CSE deduplication & loop-invariant let-floating over the saturated E-Graph.
	if g.DeduplicateCSE(root, cm) {
		stats.Classes = len(g.classes)
		stats.Nodes = g.NodeCount
		stats.RulesFired = g.FiredRules
	}

	bestTree, bestCost := g.ExtractBest(root, cm)
	if bestTree == nil {
		return &OptimizeResult{
			Original:     origText,
			Optimized:    origText,
			OriginalCost: origCost,
			BestCost:     origCost,
			Improved:     false,
			Stats:        stats,
		}, nil
	}

	bestCode := bestTree.Render()
	// Verify round-trip syntactic validity before accepting any rewrite!
	reparsed := nixparse.ParseBytes("<egraph-out>", []byte(bestCode))
	if len(reparsed.Errors) > 0 || reparsed.Root == nil {
		return &OptimizeResult{
			Original:     origText,
			Optimized:    origText,
			OriginalCost: origCost,
			BestCost:     origCost,
			Improved:     false,
			Stats:        stats,
		}, nil
	}

	// Claim improvement if calibrated cost drops by >= 15.0, OR if an explicit rewrite rule
	// fired and cut cost by >= 25% (so small constant folds like `1 + 2` -> `3` are accepted
	// while purely cosmetic reformatting like `map` -> `builtins.map` has 0 cost drop).
	costDrop := origCost - bestCost
	improved := (costDrop >= 15.0 || (len(stats.RulesFired) > 0 && costDrop > 1e-6 && origCost > 0 && costDrop/origCost >= 0.25)) &&
		normalizeWS(bestCode) != normalizeWS(origText)

	cands := g.ExtractTopK(root, cm, topK)
	var validCands []Candidate
	for _, c := range cands {
		rp := nixparse.ParseBytes("<egraph-cand>", []byte(c.Code))
		if len(rp.Errors) == 0 && rp.Root != nil {
			validCands = append(validCands, c)
		}
	}

	outCode := origText
	if improved {
		outCode = bestCode
	}
	return &OptimizeResult{
		Original:     origText,
		Optimized:    outCode,
		OriginalCost: origCost,
		BestCost:     bestCost,
		Improved:     improved,
		Candidates:   validCands,
		Stats:        stats,
	}, nil
}

func normalizeWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
