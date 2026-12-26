package egraph

import (
	"math"
	"sort"
	"strings"
)

// Evaluator cost model targets.
const (
	TargetNix  = "nix"
	TargetIets = "iets"
	TargetBoth = "both"
)

// Cost represents the empirically calibrated Nix C++ evaluator cost of an expression.
// Lower is better.
//
// Calibrated directly against Nix 2.35 (`NIX_SHOW_STATS=1`):
//   - Asymptotic quadratic/superlinear patterns carry massive penalties (5,000–50,000)
//   - Intermediate collection allocations (`map`, `filter`, `reverseList`, `unique`, `sort`,
//     `concatLists`, `attrNames`, `filterAttrs`) carry O(N) Value + List/Set penalties (180–500)
//   - Lambda / Env frame overhead carries +90 (preventing regressions like `map (x: f (g x)) xs`
//     when `f` and `g` cannot beta-reduce, while rewarding beta-reduced fusion!)
//   - Unreduced beta-redexes `(x: body) arg` carry +300 so beta-reduction strictly wins
//   - AST node count provides a clean simplicity tie-breaker (+1..+5).
type Cost struct {
	Total float64
	Nodes int
}

const infCost = 1e15

// NixCostModel computes empirically calibrated Nix/iets evaluator costs for E-Nodes.
//
// Calibrated against Determinate Nix 2.35 (Boehm GC + C++ Env frames) and iets 0.4.1
// (bump-arena with no GC + flatter closure environments):
//   - TargetNix:  AllocScale=1.0, LambdaEnvCost=85, LetEnvCost=35, AppCallCost=12
//   - TargetIets: AllocScale=1.8, LambdaEnvCost=45, LetEnvCost=22, AppCallCost=8
//   - TargetBoth: AllocScale=1.4, LambdaEnvCost=65, LetEnvCost=28, AppCallCost=10
type NixCostModel struct {
	// Target identifies the calibrated evaluator ("nix", "iets", or "both").
	Target string
	// PreferBuiltins encourages replacing lib.* wrappers with C++ / native builtins.* primops.
	PreferBuiltins bool
	// AllocScale scales intermediate list/attrset allocation penalties.
	AllocScale float64
	// LambdaEnvCost is the cost of a lambda / Env frame allocation.
	LambdaEnvCost float64
	// LetEnvCost is the cost of a let Env frame allocation.
	LetEnvCost float64
	// AppCallCost is the per-application call overhead.
	AppCallCost float64
}

// DefaultCostModel returns the calibrated Nix 2.35 evaluator cost model.
func DefaultCostModel() NixCostModel {
	return CostModelForTarget(TargetNix)
}

// CostModelForTarget returns a NixCostModel calibrated for "nix", "iets", or "both".
// Unknown or empty target names default to TargetNix.
func CostModelForTarget(target string) NixCostModel {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case TargetIets:
		return NixCostModel{
			Target:         TargetIets,
			PreferBuiltins: true,
			AllocScale:     1.8,
			LambdaEnvCost:  45.0,
			LetEnvCost:     22.0,
			AppCallCost:    8.0,
		}
	case TargetBoth:
		return NixCostModel{
			Target:         TargetBoth,
			PreferBuiltins: true,
			AllocScale:     1.4,
			LambdaEnvCost:  65.0,
			LetEnvCost:     28.0,
			AppCallCost:    10.0,
		}
	default:
		return NixCostModel{
			Target:         TargetNix,
			PreferBuiltins: true,
			AllocScale:     1.0,
			LambdaEnvCost:  85.0,
			LetEnvCost:     35.0,
			AppCallCost:    12.0,
		}
	}
}

func (cm NixCostModel) allocScale() float64 {
	if cm.AllocScale > 0 {
		return cm.AllocScale
	}
	return 1.0
}

func (cm NixCostModel) lambdaEnvCost() float64 {
	if cm.LambdaEnvCost > 0 {
		return cm.LambdaEnvCost
	}
	return 85.0
}

func (cm NixCostModel) letEnvCost() float64 {
	if cm.LetEnvCost > 0 {
		return cm.LetEnvCost
	}
	return 35.0
}

func (cm NixCostModel) appCallCost() float64 {
	if cm.AppCallCost > 0 {
		return cm.AppCallCost
	}
	return 12.0
}

// NodeLocalCost computes the local evaluation cost of node n (excluding children's costs,
// except inspecting immediate child shape/class metadata for higher-order combinator patterns).
func (cm NixCostModel) NodeLocalCost(g *EGraph, n ENode) float64 {
	alloc := cm.allocScale()
	switch n.Op {
	case OpInt, OpFloat, OpBool, OpNull, OpString, OpPath:
		return 1
	case OpIdent:
		return 2
	case OpOpaque:
		return 10
	case OpBuiltin:
		return cm.builtinBaseCost(n.Label)
	case OpUnary:
		return 4
	case OpBin:
		switch n.Label {
		case "++":
			// Penalize nested left-associative ++ chains (O(k*N) copying).
			if g.isConcatClass(n.Children[0]) {
				return 350 * alloc
			}
			return 45 * alloc
		case "//":
			return 60 * alloc
		case "+", "-", "*", "/":
			return 5
		case "&&", "||", "->":
			return 4
		case "==", "!=", "<", "<=", ">", ">=":
			return 5
		default:
			return 6
		}
	case OpIf:
		return 10
	case OpSelect, OpHasAttr:
		return 5
	case OpSelectOr, OpSelectDyn, OpHasAttrDyn:
		return 8
	case OpSelectDynOr:
		return 10
	case OpList:
		return (4 + float64(len(n.Children))*2) * alloc
	case OpAttr:
		return (8 + float64(len(n.Children))*3) * alloc
	case OpLam:
		// Lambda allocates an Env frame + Closure Value; penalize loop-invariant lets/collection
		// calls trapped inside a lambda body so let-floating / LICM wins cleanly.
		cost := cm.lambdaEnvCost()
		if len(n.Children) == 1 && g.hasInvariantWorkInsideLam(n.Children[0], n.Label) {
			cost += 120 * alloc
		}
		return cost
	case OpLet:
		// Let allocates an Env frame; single-use linear let-inlining eliminates this frame + enables fusion.
		return cm.letEnvCost()
	case OpApp:
		cost := cm.appCallCost()
		// Unreduced beta-redex `(x: body) arg`: strongly prefer beta-reduction (or beta-to-let)!
		if g.hasOp(n.Children[0], OpLam) {
			cost += 300
		}
		// Small tie-breaker preferring outer `let v = e; in f a` over nested `f (let v = e; in a)`.
		if g.hasOp(n.Children[0], OpLet) || g.hasOp(n.Children[1], OpLet) {
			cost += 2
		}
		// Inspect full curried builtin application for asymptotic & intermediate-allocation costs.
		if fnName, args := g.decomposeAppSimple(n); fnName != "" {
			cost += cm.combinatorCost(g, fnName, args)
		}
		return cost
	default:
		return 10
	}
}

func (cm NixCostModel) builtinBaseCost(name string) float64 {
	alloc := cm.allocScale()
	switch name {
	// O(1) / short-circuiting C++ primops (no intermediate collection allocation)
	case "hasAttr", "length", "head", "tail", "elemAt", "isList", "isAttrs", "isString", "isInt", "isBool", "isNull", "toString":
		return 12
	// Short-circuiting C++ quantifiers (no intermediate list allocation)
	case "any", "all", "elem":
		return 30
	// Single-pass C++ projection/filtering primops
	case "catAttrs", "intersectAttrs", "removeAttrs":
		return 30 * alloc
	// Single-pass C++ collection constructors
	case "concatStringsSep", "concatMap", "attrValues", "genList", "listToAttrs", "mapAttrs":
		return 110 * alloc
	// Intermediate list/set allocating combinators
	case "map", "filter", "concatLists", "attrNames", "groupBy", "partition":
		return 170 * alloc
	// Nix-level lib wrappers (allocate extra Nix closure Envs + intermediate collections)
	case "reverseList", "optional", "optionals", "mapAttrsToList", "concatMapStrings", "concatMapStringsSep", "mergeAttrsList":
		return 260 * alloc
	case "count", "pipe", "id", "const", "flip", "compose":
		return 260
	case "filterAttrs", "flatten":
		return 340 * alloc
	case "sort", "unique":
		return 550 * alloc
	case "foldl'":
		return 180
	case "foldl", "foldr":
		// Non-strict foldl / recursive foldr in Nix allocate O(N) thunk chains / stack frames!
		return 650 * alloc
	default:
		return 120
	}
}

func (cm NixCostModel) combinatorCost(g *EGraph, fnName string, args []EClassID) float64 {
	alloc := cm.allocScale()
	// Only add surcharge at the full application arity so we don't double-count partial apps.
	switch fnName {
	case "foldl'", "foldl", "foldr":
		if len(args) == 3 {
			// Check if fold body accumulates with ++, //, or + (quadratic O(N^2)!)
			if g.isQuadraticFoldFn(args[0]) {
				return 50000 * alloc
			}
			// Foldl' with || or && doesn't short-circuit (unlike builtins.any / builtins.all).
			if g.isBoolAccumFoldFn(args[0]) {
				return 1200
			}
		}
	case "elem":
		if len(args) == 2 {
			// elem x (attrNames s) is O(N) vs O(log N) hasAttr!
			if g.isBuiltinAppClass(args[1], "attrNames", 1) {
				return 5000 * alloc
			}
			// elem over unique/sort/reverseList/filter/concatLists/concatMap wastes O(N) allocation.
			if g.isBuiltinAppClass(args[1], "unique", 1) || g.isBuiltinAppClass(args[1], "sort", 2) {
				return 4000 * alloc
			}
			if g.isBuiltinAppClass(args[1], "reverseList", 1) || g.isBuiltinAppClass(args[1], "concatLists", 1) ||
				g.isBuiltinAppClass(args[1], "concatMap", 2) || g.isBuiltinAppClass(args[1], "filter", 2) {
				return 600 * alloc
			}
		}
	case "any", "all":
		if len(args) == 2 {
			if g.isBuiltinAppClass(args[1], "unique", 1) || g.isBuiltinAppClass(args[1], "sort", 2) {
				return 4000 * alloc
			}
			if g.isBuiltinAppClass(args[1], "reverseList", 1) || g.isBuiltinAppClass(args[1], "concatLists", 1) ||
				g.isBuiltinAppClass(args[1], "concatMap", 2) || g.isBuiltinAppClass(args[1], "filter", 2) ||
				g.isBuiltinAppClass(args[1], "map", 2) {
				return 500 * alloc
			}
		}
	case "length":
		if len(args) == 1 {
			if g.isBuiltinAppClass(args[0], "map", 2) || g.isBuiltinAppClass(args[0], "reverseList", 1) {
				return 450 * alloc
			}
		}
	case "head":
		if len(args) == 1 {
			if g.isBuiltinAppClass(args[0], "map", 2) {
				return 400 * alloc
			}
		}
	case "elemAt":
		if len(args) == 2 {
			if g.isBuiltinAppClass(args[0], "map", 2) {
				return 400 * alloc
			}
		}
	case "concatLists":
		if len(args) == 1 {
			if g.isBuiltinAppClass(args[0], "map", 2) {
				return 320 * alloc
			}
		}
	case "map":
		if len(args) == 2 {
			// Un-beta-reduced wrapper composition `map (x: f (g x)) xs` allocates an extra
			// Nix Env frame per element; on Nix (LambdaEnvCost=85) this outweighs one intermediate
			// list, whereas on iets (AllocScale=1.8, LambdaEnvCost=45) fusion still wins!
			if g.isWrapperCompositionLam(args[0]) {
				return 2.5 * cm.lambdaEnvCost()
			}
		}
	case "pipe":
		if len(args) == 2 {
			// Keep pipe surcharge modest so `lib.pipe` is only unfolded when unfolding unlocks
			// genuine fusion/deforestation/catamorphism savings rather than cosmetic nesting.
			return 20
		}
	}
	return 0
}

// isWrapperCompositionLam returns true if lamClass is ONLY an un-beta-reduced composition
// wrapper `x: f (g x)` calling non-builtin functions (no simpler beta-reduced body in class).
func (g *EGraph) isWrapperCompositionLam(lamClass EClassID) bool {
	ec := g.Class(lamClass)
	if ec == nil {
		return false
	}
	foundWrapper := false
	for _, n := range ec.Nodes {
		if n.Op != OpLam || len(n.Children) != 1 {
			continue
		}
		param := n.Label
		bodyEC := g.Class(n.Children[0])
		if bodyEC == nil {
			continue
		}
		bodyIsWrapper := false
		bodyHasNonWrapper := false
		for _, bn := range bodyEC.Nodes {
			if g.isOpaqueAppChainOnParam(bn, param) {
				bodyIsWrapper = true
			} else {
				bodyHasNonWrapper = true
			}
		}
		if bodyIsWrapper && !bodyHasNonWrapper {
			foundWrapper = true
		} else {
			return false
		}
	}
	return foundWrapper
}

func (g *EGraph) isOpaqueAppChainOnParam(n ENode, param string) bool {
	if n.Op != OpApp || len(n.Children) != 2 {
		return false
	}
	// Outer fn must be an opaque ident/expr (not a builtin or lambda)
	if g.hasOp(n.Children[0], OpBuiltin) || g.hasOp(n.Children[0], OpLam) {
		return false
	}
	innerEC := g.Class(n.Children[1])
	if innerEC == nil {
		return false
	}
	for _, in := range innerEC.Nodes {
		if in.Op == OpApp && len(in.Children) == 2 {
			if !g.hasOp(in.Children[0], OpBuiltin) && !g.hasOp(in.Children[0], OpLam) && g.isIdentClass(in.Children[1], param) {
				return true
			}
		}
	}
	return false
}

// hasInvariantWorkInsideLam returns true if bodyClass directly contains a loop-invariant `OpLet`
// or an expensive loop-invariant collection-allocating expression that does not depend on `param`.
func (g *EGraph) hasInvariantWorkInsideLam(bodyClass EClassID, param string) bool {
	visited := make(map[EClassID]bool)
	return g.hasInvariantWorkRec(g.Find(bodyClass), param, visited, 0)
}

func (g *EGraph) hasInvariantWorkRec(id EClassID, param string, visited map[EClassID]bool, depth int) bool {
	if depth > 10 || id == InvalidClass || visited[id] {
		return false
	}
	visited[id] = true
	ec := g.classes[id]
	if ec == nil {
		return false
	}
	// Check only the original/cheapest representative (Nodes[0]) to keep cost computation deterministic.
	for _, n := range ec.Nodes {
		switch n.Op {
		case OpLet:
			if len(n.Children) == 2 && n.Label != param && !g.ClassFreeVars(n.Children[0])[param] {
				return true
			}
		case OpApp:
			if fnName, args := g.decomposeAppSimple(n); fnName != "" && isExpensiveAllocBuiltin(fnName, len(args)) {
				if !g.ClassFreeVars(id)[param] {
					return true
				}
			}
			for _, ch := range n.Children {
				if g.hasInvariantWorkRec(g.Find(ch), param, visited, depth+1) {
					return true
				}
			}
		case OpBin, OpUnary, OpIf, OpList, OpAttr, OpSelect, OpSelectOr, OpSelectDyn, OpSelectDynOr, OpHasAttr, OpHasAttrDyn:
			for _, ch := range n.Children {
				if g.hasInvariantWorkRec(g.Find(ch), param, visited, depth+1) {
					return true
				}
			}
		}
		break
	}
	return false
}

func isExpensiveAllocBuiltin(fnName string, arity int) bool {
	switch fnName {
	case "filter", "map", "concatMap", "genList", "catAttrs", "sort", "mapAttrs", "filterAttrs",
		"intersectAttrs", "removeAttrs", "concatStringsSep", "concatMapStrings", "mapAttrsToList":
		return arity == 2
	case "concatLists", "attrNames", "attrValues", "reverseList", "unique", "flatten", "listToAttrs", "mergeAttrsList":
		return arity == 1
	case "foldl'", "foldl", "foldr", "concatMapStringsSep":
		return arity == 3
	}
	return false
}

func (g *EGraph) hasOp(id EClassID, op OpKind) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == op {
			return true
		}
	}
	return false
}

func (g *EGraph) isConcatClass(id EClassID) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpBin && n.Label == "++" {
			return true
		}
	}
	return false
}

func (g *EGraph) isBuiltinAppClass(id EClassID, builtin string, arity int) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpApp {
			if fn, args := g.decomposeAppSimple(n); fn == builtin && len(args) == arity {
				return true
			}
		}
	}
	return false
}

func (g *EGraph) isQuadraticFoldFn(fnClass EClassID) bool {
	ec := g.Class(fnClass)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpLam && len(n.Children) == 1 {
			acc := n.Label
			inner := g.Class(n.Children[0])
			if inner == nil {
				continue
			}
			for _, n2 := range inner.Nodes {
				if n2.Op == OpLam && len(n2.Children) == 1 {
					body := g.Class(n2.Children[0])
					if body == nil {
						continue
					}
					for _, bn := range body.Nodes {
						if bn.Op == OpBin && (bn.Label == "++" || bn.Label == "//" || bn.Label == "+") {
							if g.isIdentClass(bn.Children[0], acc) || g.isIdentClass(bn.Children[1], acc) {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func (g *EGraph) isBoolAccumFoldFn(fnClass EClassID) bool {
	ec := g.Class(fnClass)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpLam && len(n.Children) == 1 {
			acc := n.Label
			inner := g.Class(n.Children[0])
			if inner == nil {
				continue
			}
			for _, n2 := range inner.Nodes {
				if n2.Op == OpLam && len(n2.Children) == 1 {
					body := g.Class(n2.Children[0])
					if body == nil {
						continue
					}
					for _, bn := range body.Nodes {
						if bn.Op == OpBin && (bn.Label == "||" || bn.Label == "&&") {
							if g.isIdentClass(bn.Children[0], acc) {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func (g *EGraph) isIdentClass(id EClassID, name string) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpIdent && n.Label == name {
			return true
		}
	}
	return false
}

type classBest struct {
	cost float64
	node ENode
	ok   bool
}

// ComputeBestCosts runs iterative fixed-point bottom-up cost minimization across all E-Classes.
// Safely handles cyclic E-Graphs by initializing all classes to +Inf and relaxing monotonically.
func (g *EGraph) ComputeBestCosts(cm NixCostModel) map[EClassID]classBest {
	best := make(map[EClassID]classBest, len(g.classes))
	ids := g.ClassIDs()

	changed := true
	for pass := 0; pass < 64 && changed; pass++ {
		changed = false
		for _, id := range ids {
			ec := g.classes[id]
			if ec == nil {
				continue
			}
			cur := best[id]
			if !cur.ok {
				cur.cost = infCost
			}
			for _, n := range ec.Nodes {
				c := cm.NodeLocalCost(g, n)
				valid := true
				for _, ch := range n.Children {
					cb := best[g.Find(ch)]
					if !cb.ok {
						valid = false
						break
					}
					c += cb.cost
				}
				if !valid {
					continue
				}
				if !cur.ok || c+1e-9 < cur.cost {
					cur = classBest{cost: c, node: n, ok: true}
					best[id] = cur
					changed = true
				}
			}
		}
	}
	return best
}

// ExtractBest extracts the minimum-cost acyclic ExprTree for root along with its calibrated cost.
func (g *EGraph) ExtractBest(root EClassID, cm NixCostModel) (*ExprTree, float64) {
	root = g.Find(root)
	best := g.ComputeBestCosts(cm)
	rb, ok := best[root]
	if !ok {
		return nil, math.Inf(1)
	}
	visited := make(map[EClassID]bool)
	tree := g.buildTree(root, best, visited)
	return tree, rb.cost
}

func (g *EGraph) buildTree(id EClassID, best map[EClassID]classBest, visited map[EClassID]bool) *ExprTree {
	id = g.Find(id)
	if visited[id] {
		return nil
	}
	cb, ok := best[id]
	if !ok {
		return nil
	}
	visited[id] = true
	defer delete(visited, id)

	n := cb.node
	children := make([]*ExprTree, len(n.Children))
	for i, ch := range n.Children {
		sub := g.buildTree(ch, best, visited)
		if sub == nil {
			// Cycle broken: fall back to any non-cyclic leaf/node in ch.
			sub = g.fallbackAcyclic(ch, visited)
			if sub == nil {
				return nil
			}
		}
		children[i] = sub
	}
	return &ExprTree{Op: n.Op, Label: n.Label, Children: children}
}

func (g *EGraph) fallbackAcyclic(id EClassID, visited map[EClassID]bool) *ExprTree {
	id = g.Find(id)
	ec := g.Class(id)
	if ec == nil {
		return nil
	}
	for _, n := range ec.Nodes {
		if len(n.Children) == 0 {
			return &ExprTree{Op: n.Op, Label: n.Label}
		}
	}
	return nil
}

// Candidate represents an extracted equivalent Nix expression and its calibrated cost.
type Candidate struct {
	Code string  `json:"code"`
	Cost float64 `json:"cost"`
}

// ExtractTopK extracts up to k distinct lowest-cost equivalent Nix expressions for root.
func (g *EGraph) ExtractTopK(root EClassID, cm NixCostModel, k int) []Candidate {
	if k <= 0 {
		k = 1
	}
	root = g.Find(root)
	best := g.ComputeBestCosts(cm)
	ec := g.Class(root)
	if ec == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []Candidate

	for _, n := range ec.Nodes {
		c := cm.NodeLocalCost(g, n)
		valid := true
		for _, ch := range n.Children {
			cb, ok := best[g.Find(ch)]
			if !ok {
				valid = false
				break
			}
			c += cb.cost
		}
		if !valid {
			continue
		}
		visited := map[EClassID]bool{root: true}
		children := make([]*ExprTree, len(n.Children))
		okTree := true
		for i, ch := range n.Children {
			sub := g.buildTree(ch, best, visited)
			if sub == nil {
				okTree = false
				break
			}
			children[i] = sub
		}
		if !okTree {
			continue
		}
		tree := &ExprTree{Op: n.Op, Label: n.Label, Children: children}
		code := tree.Render()
		if !seen[code] {
			seen[code] = true
			out = append(out, Candidate{Code: code, Cost: c})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost < out[j].Cost
		}
		return len(out[i].Code) < len(out[j].Code)
	})
	if len(out) > k {
		out = out[:k]
	}
	return out
}
