package egraph

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// OptimizeExpr parses and optimizes a Nix expression string using Equality Saturation.
func OptimizeExpr(expr string, cfg SaturateConfig) (*OptimizeResult, error) {
	return OptimizeExprWithTopK(expr, cfg, 3)
}

// OptimizeExprWithTopK optimizes a Nix expression string and returns up to topK Pareto candidates.
func OptimizeExprWithTopK(expr string, cfg SaturateConfig, topK int) (*OptimizeResult, error) {
	src := []byte(expr)
	parsed := nixparse.ParseBytes("<egraph>", src)
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		return nil, fmt.Errorf("parse error: %d errors", len(parsed.Errors))
	}
	return OptimizeNixExpr(parsed.Root, src, nil, cfg, topK)
}

// OptimizeNixExpr runs Equality Saturation over a nixparse.Expr subtree.
// It computes the calibrated cost before and after saturation and verifies that
// the extracted candidate parses cleanly as valid Nix syntax.
func OptimizeNixExpr(expr nixparse.Expr, src []byte, shadowed map[string]bool, cfg SaturateConfig, topK int) (*OptimizeResult, error) {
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

	cm := DefaultCostModel()
	_, origCost := g.ExtractBest(root, cm)

	stats := g.Saturate(cfg)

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

	// Only claim improvement if calibrated cost strictly drops by a meaningful margin (>= 15.0,
	// avoiding purely cosmetic reformatting like `map` -> `builtins.map`).
	improved := (origCost - bestCost) >= 15.0 && normalizeWS(bestCode) != normalizeWS(origText)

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
