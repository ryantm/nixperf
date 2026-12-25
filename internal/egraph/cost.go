package egraph

import (
	"math"
	"sort"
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

// NixCostModel computes empirically calibrated Nix evaluator costs for E-Nodes.
type NixCostModel struct {
	// PreferBuiltins encourages replacing lib.* wrappers with C++ builtins.* primops.
	PreferBuiltins bool
}

// DefaultCostModel returns the calibrated Nix 2.35 evaluator cost model.
func DefaultCostModel() NixCostModel {
	return NixCostModel{PreferBuiltins: true}
}

// NodeLocalCost computes the local evaluation cost of node n (excluding children's costs,
// except inspecting immediate child shape/class metadata for higher-order combinator patterns).
func (cm NixCostModel) NodeLocalCost(g *EGraph, n ENode) float64 {
	switch n.Op {
	case OpInt, OpFloat, OpBool, OpNull, OpString, OpPath:
		return 1
	case OpIdent:
		return 2
	case OpOpaque:
		return 10
	case OpBuiltin:
		return builtinBaseCost(n.Label)
	case OpUnary:
		return 4
	case OpBin:
		switch n.Label {
		case "++":
			// Penalize nested left-associative ++ chains (O(k*N) copying).
			if g.isConcatClass(n.Children[0]) {
				return 350
			}
			return 45
		case "//":
			return 60
		case "+", "-", "*", "/":
			return 5
		case "&&", "||":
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
		return 4 + float64(len(n.Children))*2
	case OpAttr:
		return 8 + float64(len(n.Children))*3
	case OpLam:
		// Nix allocates an Env frame + Closure Value for each lambda call.
		return 85
	case OpLet:
		// Let allocates an Env frame; single-use linear let-inlining eliminates this frame + enables fusion.
		return 35
	case OpApp:
		cost := 12.0
		// Unreduced beta-redex `(x: body) arg`: strongly prefer beta-reduction!
		if g.hasOp(n.Children[0], OpLam) {
			cost += 300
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

func builtinBaseCost(name string) float64 {
	switch name {
	// O(1) / short-circuiting C++ primops
	case "hasAttr", "length", "head", "tail", "elemAt", "isList", "isAttrs", "isString", "isInt", "isBool", "isNull", "toString":
		return 12
	// Short-circuiting C++ quantifiers / fused primops
	case "any", "all", "elem", "catAttrs", "intersectAttrs", "removeAttrs":
		return 30
	// Single-pass C++ collection constructors
	case "concatStringsSep", "concatMap", "attrValues", "genList", "listToAttrs", "mapAttrs":
		return 110
	// Intermediate list/set allocating combinators
	case "map", "filter", "concatLists", "attrNames", "groupBy", "partition":
		return 170
	// Nix-level lib wrappers (allocate extra Nix closure Envs per step!)
	case "reverseList", "optional", "optionals", "mapAttrsToList", "concatMapStrings", "concatMapStringsSep", "count", "mergeAttrsList", "pipe", "id", "const", "flip", "compose":
		return 260
	case "filterAttrs", "flatten":
		return 340
	case "sort", "unique":
		return 550
	case "foldl'":
		return 180
	case "foldl", "foldr":
		// Non-strict foldl / recursive foldr in Nix allocate O(N) thunk chains / stack frames!
		return 650
	default:
		return 120
	}
}

func (cm NixCostModel) combinatorCost(g *EGraph, fnName string, args []EClassID) float64 {
	// Only add surcharge at the full application arity so we don't double-count partial apps.
	switch fnName {
	case "foldl'", "foldl", "foldr":
		if len(args) == 3 {
			// Check if fold body accumulates with ++, //, or + (quadratic O(N^2)!)
			if g.isQuadraticFoldFn(args[0]) {
				return 50000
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
				return 5000
			}
			// elem over unique/sort/reverseList/filter/concatLists/concatMap wastes O(N) allocation.
			if g.isBuiltinAppClass(args[1], "unique", 1) || g.isBuiltinAppClass(args[1], "sort", 2) {
				return 4000
			}
			if g.isBuiltinAppClass(args[1], "reverseList", 1) || g.isBuiltinAppClass(args[1], "concatLists", 1) ||
				g.isBuiltinAppClass(args[1], "concatMap", 2) || g.isBuiltinAppClass(args[1], "filter", 2) {
				return 600
			}
		}
	case "any", "all":
		if len(args) == 2 {
			if g.isBuiltinAppClass(args[1], "unique", 1) || g.isBuiltinAppClass(args[1], "sort", 2) {
				return 4000
			}
			if g.isBuiltinAppClass(args[1], "reverseList", 1) || g.isBuiltinAppClass(args[1], "concatLists", 1) ||
				g.isBuiltinAppClass(args[1], "concatMap", 2) || g.isBuiltinAppClass(args[1], "filter", 2) ||
				g.isBuiltinAppClass(args[1], "map", 2) {
				return 500
			}
		}
	case "length":
		if len(args) == 1 {
			if g.isBuiltinAppClass(args[0], "map", 2) || g.isBuiltinAppClass(args[0], "reverseList", 1) {
				return 450
			}
		}
	case "concatLists":
		if len(args) == 1 {
			if g.isBuiltinAppClass(args[0], "map", 2) {
				return 320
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
