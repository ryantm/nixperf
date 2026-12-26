package egraph

import (
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// CandidateMode selects the breadth of AST candidate filtering before E-Graph saturation.
type CandidateMode int

const (
	// CandidateModeSuperopt selects broad collection, fold, concat-chain,
	// comparison, and small let-block expressions suitable for superopt and autotune.
	CandidateModeSuperopt CandidateMode = iota
	// CandidateModeLintMultiStep selects only multi-stage / E-Graph-exclusive
	// compound shapes (pipe, map-of-filter, map-of-map, concatMap-optional,
	// mapAttrs fusion/elimination, 2+-stage quantifier pipelines) so whole-repo
	// linting stays fast and avoids overlapping single-step AST rules.
	CandidateModeLintMultiStep
)

// CandidateOptions parameterizes IsOptimizeCandidate and cost-drop gating.
type CandidateOptions struct {
	// Mode selects between broad superopt matching and strict multi-step lint matching.
	Mode CandidateMode
	// IncludeLetBlocks allows small let-in blocks whose body is a candidate (used in Superopt mode).
	IncludeLetBlocks bool
	// MaxLetBindings caps let-binding count when IncludeLetBlocks is true (defaults to 6 when <= 0).
	MaxLetBindings int
	// IncludeConcatChains allows 3+ way `++` list concatenation chains (used in Superopt mode).
	IncludeConcatChains bool
	// MinCostDrop is the minimum calibrated cost drop required to accept a rewrite.
	// When <= 0, EffectiveMinCostDrop returns the mode default (50.0 for Superopt, 120.0 for LintMultiStep).
	MinCostDrop float64
}

// DefaultSuperoptCandidateOptions returns the standard candidate options for superopt / autotune.
func DefaultSuperoptCandidateOptions() CandidateOptions {
	return CandidateOptions{
		Mode:                CandidateModeSuperopt,
		IncludeLetBlocks:    true,
		MaxLetBindings:      6,
		IncludeConcatChains: true,
		MinCostDrop:         50.0,
	}
}

// DefaultLintCandidateOptions returns the standard candidate options for lint PERF239.
func DefaultLintCandidateOptions() CandidateOptions {
	return CandidateOptions{
		Mode:        CandidateModeLintMultiStep,
		MinCostDrop: 120.0,
	}
}

// EffectiveMinCostDrop returns opts.MinCostDrop if positive, or the mode default otherwise.
func (opts CandidateOptions) EffectiveMinCostDrop() float64 {
	if opts.MinCostDrop > 0 {
		return opts.MinCostDrop
	}
	if opts.Mode == CandidateModeLintMultiStep {
		return 120.0
	}
	return 50.0
}

// MeetsCostDrop reports whether res is a valid improvement meeting opts.EffectiveMinCostDrop().
func MeetsCostDrop(res *OptimizeResult, opts CandidateOptions) bool {
	if res == nil || !res.Improved {
		return false
	}
	return (res.OriginalCost - res.BestCost) >= opts.EffectiveMinCostDrop()
}

// IsOptimizeCandidate is a fast AST pre-filter that determines whether expr
// can plausibly benefit from E-Graph equality saturation under opts.
func IsOptimizeCandidate(expr nixparse.Expr, opts CandidateOptions) bool {
	if expr == nil {
		return false
	}
	e := nixparse.UnwrapParen(expr)
	if opts.Mode == CandidateModeLintMultiStep {
		return isLintMultiStepCandidate(e)
	}
	return isSuperoptCandidateExpr(e, opts)
}

func isLintMultiStepCandidate(e nixparse.Expr) bool {
	switch n := e.(type) {
	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		path, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return false
		}
		switch shortCallName(path) {
		case "pipe":
			return len(args) == 2
		case "map":
			if len(args) == 2 {
				// `map (x: x.k) (filter ...)` or `map (x: ...) (map (y: ...) xs)`
				if innerFn, innerArgs := flattenStaticCall(args[1]); (innerFn == "filter" || innerFn == "map") && len(innerArgs) == 2 {
					return isSimpleLambda(args[0]) && isSimpleLambda(innerArgs[0])
				}
			}
		case "concatMap":
			if len(args) == 2 && isSimpleLambda(args[0]) {
				// `concatMap (x: lib.optional (x ? k) x.k) xs` or `concatMap (x: if x ? k then [ x.k ] else []) xs`
				lam := nixparse.UnwrapParen(args[0]).(*nixparse.LambdaExpr)
				body := nixparse.UnwrapParen(lam.Body)
				if _, isIf := body.(*nixparse.IfExpr); isIf {
					return true
				}
				if ifn, iargs := flattenStaticCall(body); ifn == "optional" && len(iargs) == 2 {
					return true
				}
			}
		case "mapAttrs":
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticCall(args[1]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return isSimpleLambda(args[0]) && isSimpleLambda(innerArgs[0])
				}
			}
		case "attrNames":
			if len(args) == 1 {
				if innerFn, innerArgs := flattenStaticCall(args[0]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return true
				}
			}
		case "hasAttr":
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticCall(args[1]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return true
				}
			}
		case "elem", "any", "all":
			// Only trigger on 2+ nested transforms (e.g. `elem x (unique (reverseList (filter ...)))`)
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticCall(args[1]); isCollectionTransformName(innerFn) && len(innerArgs) >= 1 {
					lastArg := innerArgs[len(innerArgs)-1]
					if inner2, _ := flattenStaticCall(lastArg); isCollectionTransformName(inner2) {
						return true
					}
				}
			}
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokEq || n.Op == nixparse.TokNeq || n.Op == nixparse.TokGt || n.Op == nixparse.TokGeq {
			// `length (filter p (reverseList/map ...)) > 0` or `lib.pipe ... > 0`
			if fn, args := flattenStaticCall(n.Left); fn == "pipe" && len(args) == 2 {
				return true
			}
			if fn, args := flattenStaticCall(n.Left); fn == "length" && len(args) == 1 {
				if f2, a2 := flattenStaticCall(args[0]); f2 == "filter" && len(a2) == 2 {
					if f3, _ := flattenStaticCall(a2[1]); isCollectionTransformName(f3) {
						return true
					}
				}
			}
		}
	}
	return false
}

func isSuperoptCandidateExpr(e nixparse.Expr, opts CandidateOptions) bool {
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
		return superoptCandidatePaths[path]
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokConcat && opts.IncludeConcatChains {
			if lb, ok := nixparse.UnwrapParen(n.Left).(*nixparse.BinaryExpr); ok && lb.Op == nixparse.TokConcat {
				return true
			}
			if rb, ok := nixparse.UnwrapParen(n.Right).(*nixparse.BinaryExpr); ok && rb.Op == nixparse.TokConcat {
				return true
			}
		}
		if n.Op == nixparse.TokEq || n.Op == nixparse.TokNeq || n.Op == nixparse.TokGt ||
			n.Op == nixparse.TokLt || n.Op == nixparse.TokGeq || n.Op == nixparse.TokLeq {
			if IsOptimizeCandidate(n.Left, opts) || IsOptimizeCandidate(n.Right, opts) {
				return true
			}
		}
	case *nixparse.LetExpr:
		if opts.IncludeLetBlocks {
			maxBinds := opts.MaxLetBindings
			if maxBinds <= 0 {
				maxBinds = 6
			}
			if len(n.Bindings) >= 1 && len(n.Bindings) <= maxBinds && IsOptimizeCandidate(n.Body, opts) {
				return true
			}
		}
	}
	return false
}

var superoptCandidatePaths = map[string]bool{
	"map": true, "builtins.map": true,
	"builtins.filter": true, "lib.filter": true, "lib.lists.filter": true,
	"builtins.concatLists": true, "lib.concatLists": true, "lib.lists.concatLists": true,
	"builtins.concatMap": true, "lib.concatMap": true, "lib.lists.concatMap": true,
	"builtins.foldl'": true, "lib.foldl'": true, "lib.foldl": true, "lib.lists.foldl": true, "lib.foldr": true, "lib.lists.foldr": true,
	"builtins.elem": true, "lib.elem": true, "lib.lists.elem": true,
	"builtins.any": true, "lib.any": true, "lib.lists.any": true,
	"builtins.all": true, "lib.all": true, "lib.lists.all": true,
	"builtins.length": true, "lib.length": true,
	"builtins.head": true, "lib.head": true,
	"builtins.tail": true, "lib.tail": true,
	"builtins.elemAt": true, "lib.elemAt": true,
	"builtins.attrNames": true, "lib.attrNames": true,
	"builtins.attrValues": true, "lib.attrValues": true,
	"builtins.hasAttr": true, "lib.hasAttr": true,
	"builtins.mapAttrs": true, "lib.mapAttrs": true,
	"builtins.listToAttrs": true, "lib.listToAttrs": true,
	"lib.filterAttrs": true, "lib.attrsets.filterAttrs": true,
	"lib.mapAttrsToList": true, "lib.attrsets.mapAttrsToList": true,
	"lib.reverseList": true, "lib.lists.reverseList": true,
	"lib.pipe": true, "lib.trivial.pipe": true,
	"lib.concatMapStrings": true, "lib.concatMapStringsSep": true,
}

func flattenStaticCall(e nixparse.Expr) (string, []nixparse.Expr) {
	u := nixparse.UnwrapParen(e)
	app, ok := u.(*nixparse.AppExpr)
	if !ok {
		return "", nil
	}
	fn, args := nixparse.FlattenApp(app)
	p, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return "", nil
	}
	return shortCallName(p), args
}

func shortCallName(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}
	return path
}

func isSimpleLambda(e nixparse.Expr) bool {
	lam, ok := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	return ok && !lam.HasFormals && lam.Param != ""
}

func isCollectionTransformName(name string) bool {
	switch name {
	case "map", "filter", "reverseList", "unique", "sort", "concatLists", "concatMap", "mapAttrs":
		return true
	}
	return false
}
