package egraph

import (
	"fmt"
	"sort"
)

// DeduplicateCSE performs two provably-sound lazy-Nix sharing transformations over
// the saturated E-Graph rooted at `root`:
//  1. Loop-Invariant Code Motion (`licm-let-float`): hoists maximal expensive invariant
//     sub-expressions (not depending on any enclosing lambda/let parameter) out of lambdas
//     into a top-level lazy `let` thunk.
//  2. Common Subexpression Elimination (`cse-dedup`): factors repeated expensive pure
//     sub-expressions occurring >= 2 times into a shared `let` binding when the calibrated
//     cost model strictly prefers sharing over recomputation.
//
// Returns true if at least one new equivalence was unioned into `root`.
func (g *EGraph) DeduplicateCSE(root EClassID, cm NixCostModel) bool {
	root = g.Find(root)
	if root == InvalidClass || g.NodeCount >= g.MaxNodes {
		return false
	}

	changed := false

	// Pass 1: Hoist loop-invariant expensive sub-expressions out of lambdas (up to 3 hoists).
	for step := 0; step < 3 && g.NodeCount < g.MaxNodes; step++ {
		if !g.hoistOneLoopInvariant(root, cm) {
			break
		}
		root = g.Find(root)
		changed = true
	}

	// Pass 2: Deduplicate repeated pure sub-expressions (up to 4 CSE bindings).
	for step := 0; step < 4 && g.NodeCount < g.MaxNodes; step++ {
		if !g.dedupOneCommonSubexpr(root, cm) {
			break
		}
		root = g.Find(root)
		changed = true
	}

	return changed
}

func (g *EGraph) dedupOneCommonSubexpr(root EClassID, cm NixCostModel) bool {
	best := g.ComputeBestCosts(cm)
	if _, ok := best[root]; !ok {
		return false
	}

	counts := make(map[EClassID]int)
	minDepth := make(map[EClassID]int)
	allBinders := make(map[string]bool)

	var walk func(id EClassID, bound map[string]bool, visiting map[EClassID]bool, depth int)
	walk = func(id EClassID, bound map[string]bool, visiting map[EClassID]bool, depth int) {
		id = g.Find(id)
		if id == InvalidClass || visiting[id] || depth > 40 {
			return
		}
		cb, ok := best[id]
		if !ok {
			return
		}
		visiting[id] = true
		defer delete(visiting, id)

		if id != root && !g.isCheapAtom(id) && cb.cost >= 42.0 && !g.isPartialBuiltinApp(cb.node) {
			if !fvsOverlapBound(g.ClassFreeVars(id), bound) {
				counts[id]++
				if d, exists := minDepth[id]; !exists || depth < d {
					minDepth[id] = depth
				}
			}
		}

		n := cb.node
		switch n.Op {
		case OpLam:
			if len(n.Children) == 1 {
				allBinders[n.Label] = true
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				walk(n.Children[0], nextBound, visiting, depth+1)
			}
		case OpLet:
			if len(n.Children) == 2 {
				allBinders[n.Label] = true
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				walk(n.Children[0], nextBound, visiting, depth+1)
				walk(n.Children[1], nextBound, visiting, depth+1)
			}
		default:
			for _, ch := range n.Children {
				walk(ch, bound, visiting, depth+1)
			}
		}
	}

	walk(root, map[string]bool{}, map[EClassID]bool{}, 0)

	// Deterministic candidate selection maximizing net calibrated cost savings.
	candIDs := make([]EClassID, 0, len(counts))
	for cid, cnt := range counts {
		if cnt >= 2 {
			candIDs = append(candIDs, cid)
		}
	}
	sort.Slice(candIDs, func(i, j int) bool { return candIDs[i] < candIDs[j] })

	bestSub := InvalidClass
	bestSavings := 0.0
	bestDepth := 1 << 30
	letOverhead := cm.letEnvCost()

	for _, cid := range candIDs {
		cnt := counts[cid]
		savings := float64(cnt-1)*best[cid].cost - (letOverhead + float64(cnt)*2.0)
		if savings <= 5.0 {
			continue
		}
		d := minDepth[cid]
		if bestSub == InvalidClass || savings > bestSavings+1e-6 || (savings >= bestSavings-1e-6 && d < bestDepth) {
			bestSub = cid
			bestSavings = savings
			bestDepth = d
		}
	}
	if bestSub == InvalidClass {
		return false
	}

	cseVar := g.freshVarAvoiding("cse", allBinders)
	subFV := g.ClassFreeVars(bestSub)
	identClass := g.mkIdent(cseVar)

	replaced, replCount := g.replaceInBestTree(root, best, bestSub, subFV, identClass, map[string]bool{}, map[EClassID]bool{}, 0)
	if replaced == InvalidClass || replCount < 2 {
		return false
	}
	letClass := g.Add(ENode{Op: OpLet, Label: cseVar, Children: []EClassID{bestSub, replaced}})
	merged := g.UnionWithRule(root, letClass, "cse-dedup", 0, fmt.Sprintf("share repeated pure sub-expression via `let %s` (%d uses)", cseVar, replCount))
	g.Rebuild()
	return merged
}

func (g *EGraph) hoistOneLoopInvariant(root EClassID, cm NixCostModel) bool {
	best := g.ComputeBestCosts(cm)
	if _, ok := best[root]; !ok {
		return false
	}

	allBinders := make(map[string]bool)
	candidates := make(map[EClassID]float64)

	var scanInv func(id EClassID, bound map[string]bool, visiting map[EClassID]bool, inLam bool, depth int)
	scanInv = func(id EClassID, bound map[string]bool, visiting map[EClassID]bool, inLam bool, depth int) {
		id = g.Find(id)
		if id == InvalidClass || visiting[id] || depth > 40 {
			return
		}
		cb, ok := best[id]
		if !ok {
			return
		}
		visiting[id] = true
		defer delete(visiting, id)

		// If we are inside a lambda, check whether this node is a maximal hoistable
		// invariant expression containing an expensive collection-allocating op.
		if inLam && id != root && !g.isCheapAtom(id) && cb.cost >= 100.0 && !g.isPartialBuiltinApp(cb.node) {
			if !fvsOverlapBound(g.ClassFreeVars(id), bound) && g.bestTreeHasExpensiveAlloc(id, best, map[EClassID]bool{}, 0) {
				if prev, exists := candidates[id]; !exists || cb.cost > prev {
					candidates[id] = cb.cost
				}
				return // maximal invariant subtree found; don't hoist inner fragments separately
			}
		}

		n := cb.node
		switch n.Op {
		case OpLam:
			if len(n.Children) == 1 {
				allBinders[n.Label] = true
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				scanInv(n.Children[0], nextBound, visiting, true, depth+1)
			}
		case OpLet:
			if len(n.Children) == 2 {
				allBinders[n.Label] = true
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				scanInv(n.Children[0], nextBound, visiting, inLam, depth+1)
				scanInv(n.Children[1], nextBound, visiting, inLam, depth+1)
			}
		default:
			for _, ch := range n.Children {
				scanInv(ch, bound, visiting, inLam, depth+1)
			}
		}
	}

	scanInv(root, map[string]bool{}, map[EClassID]bool{}, false, 0)
	if len(candidates) == 0 {
		return false
	}

	candIDs := make([]EClassID, 0, len(candidates))
	for cid := range candidates {
		candIDs = append(candIDs, cid)
	}
	sort.Slice(candIDs, func(i, j int) bool {
		if candidates[candIDs[i]] != candidates[candIDs[j]] {
			return candidates[candIDs[i]] > candidates[candIDs[j]]
		}
		return candIDs[i] < candIDs[j]
	})

	invID := candIDs[0]
	invVar := g.freshVarAvoiding("inv", allBinders)
	invFV := g.ClassFreeVars(invID)
	identClass := g.mkIdent(invVar)

	replaced, replCount := g.replaceInBestTree(root, best, invID, invFV, identClass, map[string]bool{}, map[EClassID]bool{}, 0)
	if replaced == InvalidClass || replCount == 0 {
		return false
	}
	letClass := g.Add(ENode{Op: OpLet, Label: invVar, Children: []EClassID{invID, replaced}})
	merged := g.UnionWithRule(root, letClass, "licm-let-float", 0, fmt.Sprintf("hoist loop-invariant expression out of lambda via `let %s`", invVar))
	g.Rebuild()
	return merged
}

func (g *EGraph) replaceInBestTree(
	id EClassID,
	best map[EClassID]classBest,
	target EClassID,
	targetFV map[string]bool,
	repl EClassID,
	bound map[string]bool,
	visiting map[EClassID]bool,
	depth int,
) (EClassID, int) {
	if depth > 40 || g.NodeCount >= g.MaxNodes {
		return InvalidClass, 0
	}
	id = g.Find(id)
	if id == g.Find(target) && !fvsOverlapBound(targetFV, bound) {
		return repl, 1
	}
	if visiting[id] {
		return InvalidClass, 0
	}
	cb, ok := best[id]
	if !ok {
		return id, 0
	}
	n := cb.node
	if len(n.Children) == 0 {
		return id, 0
	}
	visiting[id] = true
	defer delete(visiting, id)

	nextBound := bound
	if n.Op == OpLam || n.Op == OpLet {
		nextBound = copyBoolMap(bound)
		nextBound[n.Label] = true
	}

	newChildren := make([]EClassID, len(n.Children))
	totalRepl := 0
	for i, ch := range n.Children {
		sc, cnt := g.replaceInBestTree(ch, best, target, targetFV, repl, nextBound, visiting, depth+1)
		if sc == InvalidClass {
			return InvalidClass, 0
		}
		newChildren[i] = sc
		totalRepl += cnt
	}
	if totalRepl == 0 {
		return id, 0
	}
	return g.Add(ENode{Op: n.Op, Label: n.Label, Children: newChildren}), totalRepl
}

func (g *EGraph) bestTreeHasExpensiveAlloc(id EClassID, best map[EClassID]classBest, visiting map[EClassID]bool, depth int) bool {
	if depth > 16 || visiting[id] {
		return false
	}
	id = g.Find(id)
	cb, ok := best[id]
	if !ok {
		return false
	}
	visiting[id] = true
	defer delete(visiting, id)

	n := cb.node
	if n.Op == OpApp {
		if fnName, args := g.decomposeAppSimple(n); fnName != "" && isExpensiveAllocBuiltin(fnName, len(args)) {
			return true
		}
	}
	for _, ch := range n.Children {
		if g.bestTreeHasExpensiveAlloc(ch, best, visiting, depth+1) {
			return true
		}
	}
	return false
}

func (g *EGraph) isPartialBuiltinApp(n ENode) bool {
	if n.Op != OpApp {
		return false
	}
	fnName, args := g.decomposeAppSimple(n)
	if fnName == "" {
		return false
	}
	want := builtinExpectedArity(fnName)
	return want > 0 && len(args) < want
}

func builtinExpectedArity(fnName string) int {
	switch fnName {
	case "length", "head", "tail", "attrNames", "attrValues", "toString",
		"isList", "isAttrs", "isString", "isInt", "isBool", "isNull",
		"reverseList", "concatLists", "listToAttrs", "unique", "flatten", "mergeAttrsList", "id":
		return 1
	case "map", "filter", "concatMap", "elem", "any", "all",
		"mapAttrs", "filterAttrs", "mapAttrsToList", "sort", "groupBy",
		"partition", "concatMapStrings", "count", "genList",
		"elemAt", "hasAttr", "catAttrs", "concatStringsSep", "intersectAttrs", "removeAttrs",
		"optional", "optionals", "pipe", "const":
		return 2
	case "concatMapStringsSep", "foldl'", "foldl", "foldr", "flip", "compose":
		return 3
	}
	return 0
}

func fvsOverlapBound(fvs, bound map[string]bool) bool {
	for v := range fvs {
		if bound[v] {
			return true
		}
	}
	return false
}

func (g *EGraph) freshVarAvoiding(hint string, avoid map[string]bool) string {
	for {
		cand := g.FreshVar(hint)
		if !avoid[cand] {
			return cand
		}
	}
}
