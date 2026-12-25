package egraph

import (
	"fmt"
	"strings"
)

// SaturateConfig controls equality saturation resource limits.
type SaturateConfig struct {
	MaxIterations int
	MaxNodes      int
}

// DefaultSaturateConfig returns fast, bounded saturation settings suitable for both CLI and linting.
func DefaultSaturateConfig() SaturateConfig {
	return SaturateConfig{
		MaxIterations: 12,
		MaxNodes:      2500,
	}
}

// SaturationStats reports equality saturation progress.
type SaturationStats struct {
	Iterations int           `json:"iterations"`
	Classes    int           `json:"classes"`
	Nodes      int           `json:"nodes"`
	Saturated  bool          `json:"saturated"`
	RulesFired []AppliedRule `json:"rules_fired,omitempty"`
}

// Saturate runs equality saturation until a fixpoint is reached or limits are hit.
func (g *EGraph) Saturate(cfg SaturateConfig) SaturationStats {
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = 12
	}
	if cfg.MaxNodes > 0 {
		g.MaxNodes = cfg.MaxNodes
	}

	var stats SaturationStats
	for iter := 1; iter <= cfg.MaxIterations; iter++ {
		if g.NodeCount >= g.MaxNodes {
			break
		}
		merges := g.runRewritePass(iter)
		g.Rebuild()
		stats.Iterations = iter
		if merges == 0 {
			stats.Saturated = true
			break
		}
	}
	stats.Classes = len(g.classes)
	stats.Nodes = g.NodeCount
	stats.RulesFired = g.FiredRules
	return stats
}

type pendingMerge struct {
	a, b EClassID
	rule string
	desc string
}

// helper constructors for readable rewrite synthesis
func (g *EGraph) mkBuiltin(name string) EClassID {
	return g.Add(ENode{Op: OpBuiltin, Label: name})
}
func (g *EGraph) mkApp(fn, arg EClassID) EClassID {
	return g.Add(ENode{Op: OpApp, Children: []EClassID{fn, arg}})
}
func (g *EGraph) mkApp2(fn, a1, a2 EClassID) EClassID {
	return g.mkApp(g.mkApp(fn, a1), a2)
}
func (g *EGraph) mkApp3(fn, a1, a2, a3 EClassID) EClassID {
	return g.mkApp(g.mkApp2(fn, a1, a2), a3)
}
func (g *EGraph) mkLam(param string, body EClassID) EClassID {
	return g.Add(ENode{Op: OpLam, Label: param, Children: []EClassID{body}})
}
func (g *EGraph) mkBin(op string, l, r EClassID) EClassID {
	return g.Add(ENode{Op: OpBin, Label: op, Children: []EClassID{l, r}})
}
func (g *EGraph) mkUnary(op string, x EClassID) EClassID {
	return g.Add(ENode{Op: OpUnary, Label: op, Children: []EClassID{x}})
}
func (g *EGraph) mkIdent(name string) EClassID {
	return g.Add(ENode{Op: OpIdent, Label: name})
}

func (g *EGraph) runRewritePass(iter int) int {
	ids := g.ClassIDs()
	var merges []pendingMerge
	addMerge := func(a, b EClassID, rule, desc string) {
		if a == InvalidClass || b == InvalidClass {
			return
		}
		if g.Find(a) == g.Find(b) {
			return
		}
		merges = append(merges, pendingMerge{a: a, b: b, rule: rule, desc: desc})
	}

	for _, id := range ids {
		if g.NodeCount >= g.MaxNodes {
			break
		}
		ec := g.classes[id]
		if ec == nil {
			continue
		}
		// Snapshot nodes so new additions don't mutate the slice mid-iteration.
		nodes := make([]ENode, len(ec.Nodes))
		copy(nodes, ec.Nodes)

		for _, n := range nodes {
			if g.NodeCount >= g.MaxNodes {
				break
			}
			switch n.Op {
			case OpLet:
				g.applyLetRules(id, n, addMerge)
			case OpApp:
				g.applyAppRules(id, n, addMerge)
			case OpBin:
				g.applyBinRules(id, n, addMerge)
			case OpUnary:
				g.applyUnaryRules(id, n, addMerge)
			case OpIf:
				g.applyIfRules(id, n, addMerge)
			}
		}
	}

	mergedCount := 0
	for _, m := range merges {
		if g.UnionWithRule(m.a, m.b, m.rule, iter, m.desc) {
			mergedCount++
		}
	}
	return mergedCount
}

// --- 1. Let-Inlining & Dead Binding Elimination (Demand/Linearity) ---

func (g *EGraph) applyLetRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 2 {
		return
	}
	name := n.Label
	val, body := n.Children[0], n.Children[1]

	// Dead let binding: `let x = e; in body` -> `body` when x not free in body.
	if !g.ClassFreeVars(body)[name] {
		emit(id, body, "let-dead-elim", fmt.Sprintf("eliminate unused let binding `%s`", name))
		return
	}

	// Single-use linear let inlining (enables cross-binding deforestation & fusion!).
	// Only inline when occurrence count is strictly 1 (never duplicates work into lambdas or multiple sites!).
	uses := g.CountVarOccurrences(body, name)
	if uses == 1 {
		inlined := g.Subst(body, name, val)
		if inlined != InvalidClass {
			emit(id, inlined, "let-linear-inline", fmt.Sprintf("inline single-use binding `%s` to enable fusion", name))
		}
	}
}

// --- 2. Application, Beta-Reduction, Functor/Monad/Catamorphism/AttrSet/Fold Rules ---

func (g *EGraph) applyAppRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 2 {
		return
	}
	fnClass, argClass := n.Children[0], n.Children[1]

	// 2a. Capture-avoiding beta-reduction: `(x: body) arg` -> `body[x := arg]`
	// Safe to beta-reduce when `x` occurs <= 1 time in `body`, OR `arg` is cheap/atomic (ident, lit, builtin).
	if fnEC := g.Class(fnClass); fnEC != nil {
		for _, fnNode := range fnEC.Nodes {
			if fnNode.Op == OpLam && len(fnNode.Children) == 1 {
				uses := g.CountVarOccurrences(fnNode.Children[0], fnNode.Label)
				if uses == 0 || uses == 1 || g.isCheapAtom(argClass) {
					reduced := g.Subst(fnNode.Children[0], fnNode.Label, argClass)
					if reduced != InvalidClass {
						emit(id, reduced, "beta-reduce", fmt.Sprintf("beta-reduce application of `(%s: ...)`", fnNode.Label))
					}
				}
			}
		}
	}

	// Decompose curried builtin applications: `f a1 a2 ...`
	for _, app := range g.matchBuiltinApps(n) {
		switch app.fn {
		case "id":
			if len(app.args) == 1 {
				emit(id, app.args[0], "id-elim", "simplify `lib.id x` -> `x`")
			}
		case "const":
			if len(app.args) == 2 {
				emit(id, app.args[0], "const-elim", "simplify `lib.const a b` -> `a`")
			}
		case "flip":
			if len(app.args) == 3 {
				res := g.mkApp2(app.args[0], app.args[2], app.args[1])
				emit(id, res, "flip-eval", "simplify `lib.flip f a b` -> `f b a`")
			}
		case "compose":
			if len(app.args) == 3 {
				res := g.mkApp(app.args[0], g.mkApp(app.args[1], app.args[2]))
				emit(id, res, "compose-eval", "unfold `lib.compose f g x` -> `f (g x)`")
			}
		case "pipe":
			if len(app.args) == 2 {
				// Unfold `lib.pipe x [ f1 f2 ... ]` -> `fn (... (f2 (f1 x)))`
				for _, ln := range g.nodesOfOp(app.args[1], OpList) {
					cur := app.args[0]
					for _, stepFn := range ln.Children {
						cur = g.mkApp(stepFn, cur)
					}
					emit(id, cur, "pipe-unfold", "unfold `lib.pipe` list to enable pipeline fusion")
				}
			}
		case "optional":
			if len(app.args) == 2 {
				empty := g.Add(ENode{Op: OpList})
				single := g.Add(ENode{Op: OpList, Children: []EClassID{app.args[1]}})
				res := g.Add(ENode{Op: OpIf, Children: []EClassID{app.args[0], single, empty}})
				emit(id, res, "optional-unfold", "unfold `lib.optional c v` -> `if c then [ v ] else [ ]`")
			}
		case "optionals":
			if len(app.args) == 2 {
				empty := g.Add(ENode{Op: OpList})
				res := g.Add(ENode{Op: OpIf, Children: []EClassID{app.args[0], app.args[1], empty}})
				emit(id, res, "optionals-unfold", "unfold `lib.optionals c xs` -> `if c then xs else [ ]`")
			}
		case "attrNames":
			if len(app.args) == 1 {
				// attrNames (mapAttrs f s) == attrNames s (mapAttrs never changes keys!)
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "mapAttrs", 2) {
					res := g.mkApp(g.mkBuiltin("attrNames"), inner[1])
					emit(id, res, "attrNames-mapAttrs-elim", "eliminate unused `mapAttrs` inside `attrNames`")
				}
			}
		case "hasAttr":
			if len(app.args) == 2 {
				// hasAttr k (mapAttrs f s) == hasAttr k s
				for _, inner := range g.matchBuiltinAppClass(app.args[1], "mapAttrs", 2) {
					res := g.mkApp2(g.mkBuiltin("hasAttr"), app.args[0], inner[1])
					emit(id, res, "hasAttr-mapAttrs-elim", "eliminate unused `mapAttrs` inside `hasAttr`")
				}
			}
		case "attrValues":
			if len(app.args) == 1 {
				// attrValues (mapAttrs (_: v: body) s) == builtins.map (v: body) (builtins.attrValues s)
				// Eliminates intermediate attrset allocation AND halves curried lambda Env frames!
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "mapAttrs", 2) {
					if vParam, body, ok := g.matchIgnoreFirstArgLam(inner[0]); ok {
						vals := g.mkApp(g.mkBuiltin("attrValues"), inner[1])
						if g.isIdentClass(body, vParam) {
							emit(id, vals, "attrValues-mapAttrs-id", "eliminate identity `mapAttrs` inside `attrValues`")
						} else {
							res := g.mkApp2(g.mkBuiltin("map"), g.mkLam(vParam, body), vals)
							emit(id, res, "attrValues-mapAttrs-deforest", "deforest `attrValues (mapAttrs (_: v: ...) s)` -> `builtins.map (v: ...) (builtins.attrValues s)`")
						}
					}
				}
			}
		case "mapAttrs":
			if len(app.args) == 2 {
				f, s := app.args[0], app.args[1]
				// mapAttrs (_: v: v) s == s
				if vParam, body, ok := g.matchIgnoreFirstArgLam(f); ok && g.isIdentClass(body, vParam) {
					emit(id, s, "mapAttrs-id-elim", "eliminate identity `mapAttrs (_: v: v) s` -> `s`")
				}
				// mapAttrs f (mapAttrs g s) -> mapAttrs (k: v: f k (g k v)) s (when both f and g are 2-arg lambdas!)
				if g.isTwoArgLam(f) {
					for _, inner := range g.matchBuiltinAppClass(s, "mapAttrs", 2) {
						gFn, base := inner[0], inner[1]
						if g.isTwoArgLam(gFn) {
							kVar := g.FreshVar("k")
							vVar := g.FreshVar("v")
							kID, vID := g.mkIdent(kVar), g.mkIdent(vVar)
							fused := g.mkLam(kVar, g.mkLam(vVar, g.mkApp2(f, kID, g.mkApp2(gFn, kID, vID))))
							res := g.mkApp2(g.mkBuiltin("mapAttrs"), fused, base)
							emit(id, res, "mapAttrs-mapAttrs-fuse", "fuse `mapAttrs f (mapAttrs g s)` into single-pass `builtins.mapAttrs`")
						}
					}
				}
			}
		case "mapAttrsToList":
			if len(app.args) == 2 {
				f, s := app.args[0], app.args[1]
				// mapAttrsToList (k: _: k) s == builtins.attrNames s
				if kParam, body, ok := g.matchIgnoreSecondArgLam(f); ok && g.isIdentClass(body, kParam) {
					emit(id, g.mkApp(g.mkBuiltin("attrNames"), s), "mapAttrsToList-attrNames", "replace `mapAttrsToList (k: _: k) s` with `builtins.attrNames s`")
				}
				// mapAttrsToList (_: v: body) s == builtins.map (v: body) (builtins.attrValues s) (or just attrValues s)
				if vParam, body, ok := g.matchIgnoreFirstArgLam(f); ok {
					vals := g.mkApp(g.mkBuiltin("attrValues"), s)
					if g.isIdentClass(body, vParam) {
						emit(id, vals, "mapAttrsToList-attrValues", "replace `mapAttrsToList (_: v: v) s` with `builtins.attrValues s`")
					} else {
						res := g.mkApp2(g.mkBuiltin("map"), g.mkLam(vParam, body), vals)
						emit(id, res, "mapAttrsToList-map-attrValues", "replace key-ignoring `mapAttrsToList` with `builtins.map (v: ...) (builtins.attrValues s)`")
					}
				}
			}
		case "reverseList":
			if len(app.args) == 1 {
				// reverseList (reverseList xs) == xs
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "reverseList", 1) {
					emit(id, inner[0], "reverse-involution", "cancel `reverseList (reverseList xs)` -> `xs`")
				}
			}
		case "length":
			if len(app.args) == 1 {
				// length (map f xs) == length xs
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "map", 2) {
					res := g.mkApp(g.mkBuiltin("length"), inner[1])
					emit(id, res, "length-map-elim", "eliminate unused `map` inside `length`")
				}
				// length (reverseList xs) == length xs
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "reverseList", 1) {
					res := g.mkApp(g.mkBuiltin("length"), inner[0])
					emit(id, res, "length-reverse-elim", "eliminate unused `reverseList` inside `length`")
				}
				// length [ e1 ... ek ] == k
				for _, ln := range g.nodesOfOp(app.args[0], OpList) {
					res := g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", len(ln.Children))})
					emit(id, res, "length-list-const", "fold `length` of static list literal")
				}
			}
		case "concatLists":
			if len(app.args) == 1 {
				// concatLists (map f xs) == concatMap f xs
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "map", 2) {
					res := g.mkApp2(g.mkBuiltin("concatMap"), inner[0], inner[1])
					emit(id, res, "concatLists-map-fuse", "fuse `concatLists (map f xs)` -> `builtins.concatMap f xs`")
				}
				// concatLists (mapAttrsToList f s) == concatLists (attrValues (mapAttrs f s))
				// concatLists [ x ] == x (when x is known list)
				for _, ln := range g.nodesOfOp(app.args[0], OpList) {
					if len(ln.Children) == 0 {
						emit(id, g.Add(ENode{Op: OpList}), "concatLists-empty", "simplify `concatLists [ ]` -> `[ ]`")
					}
				}
			}
		case "concatStringsSep":
			if len(app.args) == 2 {
				// concatMapStringsSep sep f xs <-> concatStringsSep sep (map f xs)
				for _, inner := range g.matchBuiltinAppClass(app.args[1], "map", 2) {
					// Keep builtins.concatStringsSep sep (builtins.map f xs) — already optimal in C++.
					_ = inner
				}
			}
		case "concatMapStrings":
			if len(app.args) == 2 {
				// lib.concatMapStrings f xs == builtins.concatStringsSep "" (builtins.map f xs)
				emptyStr := g.Add(ENode{Op: OpString, Label: ""})
				mapped := g.mkApp2(g.mkBuiltin("map"), app.args[0], app.args[1])
				res := g.mkApp2(g.mkBuiltin("concatStringsSep"), emptyStr, mapped)
				emit(id, res, "concatMapStrings-builtin", "lower `lib.concatMapStrings` to `builtins.concatStringsSep \"\" (builtins.map ...)`")
			}
		case "concatMapStringsSep":
			if len(app.args) == 3 {
				mapped := g.mkApp2(g.mkBuiltin("map"), app.args[1], app.args[2])
				res := g.mkApp2(g.mkBuiltin("concatStringsSep"), app.args[0], mapped)
				emit(id, res, "concatMapStringsSep-builtin", "lower `lib.concatMapStringsSep` to `builtins.concatStringsSep sep (builtins.map ...)`")
			}
		case "map":
			if len(app.args) == 2 {
				f, xs := app.args[0], app.args[1]
				// map (x: x) xs == xs
				if g.isIdentityLam(f) {
					emit(id, xs, "map-id-elim", "eliminate identity `map (x: x) xs` -> `xs`")
				}
				// map f (map g xs) -> map (x: f (g x)) xs (ONLY when at least one of f or g is a lambda so beta-reduction can fuse!)
				if g.hasOp(f, OpLam) {
					for _, inner := range g.matchBuiltinAppClass(xs, "map", 2) {
						gFn, base := inner[0], inner[1]
						if g.hasOp(gFn, OpLam) {
							v := g.FreshVar("x")
							vID := g.mkIdent(v)
							composed := g.mkLam(v, g.mkApp(f, g.mkApp(gFn, vID)))
							res := g.mkApp2(g.mkBuiltin("map"), composed, base)
							emit(id, res, "map-map-fuse", "fuse `map f (map g xs)` -> `builtins.map (x: f (g x)) xs`")
						}
					}
				}
				// map f (filter p xs):
				// (a) Special case: map (x: x.k) (filter (x: x ? k) xs) == builtins.catAttrs "k" xs!
				// (b) General case when both f and p are inline lambdas: fuse to concatMap (x: if p x then [ f x ] else []) xs
				//     (empirically verified -20% to -33% calls/Envs across all selectivities!).
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					p, base := inner[0], inner[1]
					if attrK, ok := g.matchSelectLam(f); ok {
						if hasK, ok2 := g.matchHasAttrLam(p); ok2 && attrK == hasK {
							kStr := g.Add(ENode{Op: OpString, Label: attrK})
							res := g.mkApp2(g.mkBuiltin("catAttrs"), kStr, base)
							emit(id, res, "map-filter-catAttrs", fmt.Sprintf("fuse `map (x: x.%s) (filter (x: x ? %s) xs)` -> `builtins.catAttrs %q xs`", attrK, attrK, attrK))
						}
					}
					if g.hasOp(f, OpLam) && g.hasOp(p, OpLam) {
						v := g.FreshVar("x")
						vID := g.mkIdent(v)
						empty := g.Add(ENode{Op: OpList})
						single := g.Add(ENode{Op: OpList, Children: []EClassID{g.mkApp(f, vID)}})
						cond := g.mkApp(p, vID)
						fusedFn := g.mkLam(v, g.Add(ENode{Op: OpIf, Children: []EClassID{cond, single, empty}}))
						res := g.mkApp2(g.mkBuiltin("concatMap"), fusedFn, base)
						emit(id, res, "map-filter-concatMap-fuse", "fuse `map f (filter p xs)` into single-pass `builtins.concatMap`")
					}
				}
				// map (k: s.${k}) (attrNames s) == builtins.attrValues s
				for _, inner := range g.matchBuiltinAppClass(xs, "attrNames", 1) {
					sClass := inner[0]
					if g.isAttrSelectByParamLam(f, sClass) {
						res := g.mkApp(g.mkBuiltin("attrValues"), sClass)
						emit(id, res, "map-attrNames-attrValues", "simplify `map (k: s.${k}) (attrNames s)` -> `builtins.attrValues s`")
					}
				}
			}
		case "concatMap":
			if len(app.args) == 2 {
				f, xs := app.args[0], app.args[1]
				// concatMap (x: if x ? k then [ x.k ] else []) xs == builtins.catAttrs "k" xs
				if attrK, ok := g.matchConditionalSelectSingletonLam(f); ok {
					kStr := g.Add(ENode{Op: OpString, Label: attrK})
					res := g.mkApp2(g.mkBuiltin("catAttrs"), kStr, xs)
					emit(id, res, "concatMap-catAttrs", fmt.Sprintf("fuse `concatMap` attribute projection into `builtins.catAttrs %q`", attrK))
				}
				// concatMap (x: [ (body) ]) xs == builtins.map (x: body) xs
				if lamParam, elemClass, ok := g.matchSingletonListLam(f); ok {
					res := g.mkApp2(g.mkBuiltin("map"), g.mkLam(lamParam, elemClass), xs)
					emit(id, res, "concatMap-singleton-map", "simplify `concatMap (x: [ e ]) xs` -> `builtins.map (x: e) xs`")
				}
			}
		case "filter":
			if len(app.args) == 2 {
				p, xs := app.args[0], app.args[1]
				// filter p (filter q xs) == filter (x: q x && p x) xs
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					q, base := inner[0], inner[1]
					v := g.FreshVar("x")
					vID := g.mkIdent(v)
					fusedPred := g.mkLam(v, g.mkBin("&&", g.mkApp(q, vID), g.mkApp(p, vID)))
					res := g.mkApp2(g.mkBuiltin("filter"), fusedPred, base)
					emit(id, res, "filter-filter-fuse", "fuse `filter p (filter q xs)` -> `builtins.filter (x: q x && p x) xs`")
				}
			}
		case "elem":
			if len(app.args) == 2 {
				x, xs := app.args[0], app.args[1]
				// elem x (attrNames s) -> builtins.hasAttr x s (when x is known string expr)
				for _, inner := range g.matchBuiltinAppClass(xs, "attrNames", 1) {
					if g.Class(x) != nil && g.Class(x).Data.IsStringExpr {
						res := g.mkApp2(g.mkBuiltin("hasAttr"), x, inner[0])
						emit(id, res, "elem-attrNames-hasAttr", "replace O(N) `elem k (attrNames s)` with O(log N) `builtins.hasAttr k s`")
					}
				}
				// elem x (reverseList ys) == elem x ys
				for _, inner := range g.matchBuiltinAppClass(xs, "reverseList", 1) {
					res := g.mkApp2(g.mkBuiltin("elem"), x, inner[0])
					emit(id, res, "elem-reverse-elim", "eliminate `reverseList` inside `elem`")
				}
				// elem x (unique ys) == elem x ys
				for _, inner := range g.matchBuiltinAppClass(xs, "unique", 1) {
					res := g.mkApp2(g.mkBuiltin("elem"), x, inner[0])
					emit(id, res, "elem-unique-elim", "eliminate O(N^2) `unique` inside `elem`")
				}
				// elem x (sort cmp ys) == elem x ys
				for _, inner := range g.matchBuiltinAppClass(xs, "sort", 2) {
					res := g.mkApp2(g.mkBuiltin("elem"), x, inner[1])
					emit(id, res, "elem-sort-elim", "eliminate `sort` inside `elem`")
				}
				// elem x (concatLists xss) == any (elem x) xss (catamorphism fusion!)
				for _, inner := range g.matchBuiltinAppClass(xs, "concatLists", 1) {
					pred := g.mkApp(g.mkBuiltin("elem"), x)
					res := g.mkApp2(g.mkBuiltin("any"), pred, inner[0])
					emit(id, res, "cata-elem-concatLists", "fuse `elem x (concatLists xss)` -> `builtins.any (builtins.elem x) xss`")
				}
				// elem x (concatMap f ys) == any (y: elem x (f y)) ys
				for _, inner := range g.matchBuiltinAppClass(xs, "concatMap", 2) {
					v := g.FreshVar("y")
					vID := g.mkIdent(v)
					pred := g.mkLam(v, g.mkApp2(g.mkBuiltin("elem"), x, g.mkApp(inner[0], vID)))
					res := g.mkApp2(g.mkBuiltin("any"), pred, inner[1])
					emit(id, res, "cata-elem-concatMap", "fuse `elem x (concatMap f ys)` -> `builtins.any (y: builtins.elem x (f y)) ys`")
				}
				// elem x (filter p ys) == any (y: p y && y == x) ys
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					v := g.FreshVar("y")
					vID := g.mkIdent(v)
					pred := g.mkLam(v, g.mkBin("&&", g.mkApp(inner[0], vID), g.mkBin("==", vID, x)))
					res := g.mkApp2(g.mkBuiltin("any"), pred, inner[1])
					emit(id, res, "elem-filter-any", "fuse `elem x (filter p ys)` -> short-circuiting `builtins.any (y: p y && y == x) ys`")
				}
				// elem x (map f ys) == any (y: f y == x) ys (when f is a lambda so beta-reduction eliminates Env!)
				for _, inner := range g.matchBuiltinAppClass(xs, "map", 2) {
					if g.hasOp(inner[0], OpLam) {
						v := g.FreshVar("y")
						vID := g.mkIdent(v)
						pred := g.mkLam(v, g.mkBin("==", g.mkApp(inner[0], vID), x))
						res := g.mkApp2(g.mkBuiltin("any"), pred, inner[1])
						emit(id, res, "elem-map-any", "fuse `elem x (map f ys)` -> short-circuiting `builtins.any (y: f y == x) ys`")
					}
				}
			}
		case "any", "all":
			if len(app.args) == 2 {
				p, xs := app.args[0], app.args[1]
				for _, inner := range g.matchBuiltinAppClass(xs, "reverseList", 1) {
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), p, inner[0]), app.fn+"-reverse-elim", "eliminate `reverseList` inside `"+app.fn+"`")
				}
				for _, inner := range g.matchBuiltinAppClass(xs, "unique", 1) {
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), p, inner[0]), app.fn+"-unique-elim", "eliminate `unique` inside `"+app.fn+"`")
				}
				for _, inner := range g.matchBuiltinAppClass(xs, "sort", 2) {
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), p, inner[1]), app.fn+"-sort-elim", "eliminate `sort` inside `"+app.fn+"`")
				}
				// any/all p (concatLists xss) == any/all (any/all p) xss
				for _, inner := range g.matchBuiltinAppClass(xs, "concatLists", 1) {
					nested := g.mkApp(g.mkBuiltin(app.fn), p)
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), nested, inner[0]), "cata-"+app.fn+"-concatLists", "fuse `"+app.fn+" p (concatLists xss)`")
				}
				// any/all p (concatMap f ys) == any/all (y: any/all p (f y)) ys
				for _, inner := range g.matchBuiltinAppClass(xs, "concatMap", 2) {
					v := g.FreshVar("y")
					vID := g.mkIdent(v)
					pred := g.mkLam(v, g.mkApp2(g.mkBuiltin(app.fn), p, g.mkApp(inner[0], vID)))
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), pred, inner[1]), "cata-"+app.fn+"-concatMap", "fuse `"+app.fn+" p (concatMap f ys)`")
				}
				// any p (filter q ys) == any (y: q y && p y) ys
				// all p (filter q ys) == all (y: !(q y) || p y) ys
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					v := g.FreshVar("y")
					vID := g.mkIdent(v)
					var body EClassID
					if app.fn == "any" {
						body = g.mkBin("&&", g.mkApp(inner[0], vID), g.mkApp(p, vID))
					} else {
						body = g.mkBin("||", g.mkUnary("!", g.mkApp(inner[0], vID)), g.mkApp(p, vID))
					}
					emit(id, g.mkApp2(g.mkBuiltin(app.fn), g.mkLam(v, body), inner[1]), app.fn+"-filter-fuse", "fuse `"+app.fn+" p (filter q ys)` into short-circuiting single pass")
				}
				// any/all p (map f ys) == any/all (y: p (f y)) ys (when f or p is a lambda)
				for _, inner := range g.matchBuiltinAppClass(xs, "map", 2) {
					if g.hasOp(p, OpLam) || g.hasOp(inner[0], OpLam) {
						v := g.FreshVar("y")
						vID := g.mkIdent(v)
						pred := g.mkLam(v, g.mkApp(p, g.mkApp(inner[0], vID)))
						emit(id, g.mkApp2(g.mkBuiltin(app.fn), pred, inner[1]), app.fn+"-map-fuse", "fuse `"+app.fn+" p (map f ys)` into short-circuiting single pass")
					}
				}
			}
		case "filterAttrs":
			if len(app.args) == 2 {
				pred, sClass := app.args[0], app.args[1]
				// filterAttrs (k: _: hasAttr k t) s == builtins.intersectAttrs t s
				if tClass, negated, ok := g.matchFilterAttrsHasAttrLam(pred); ok {
					if !negated {
						res := g.mkApp2(g.mkBuiltin("intersectAttrs"), tClass, sClass)
						emit(id, res, "filterAttrs-intersectAttrs", "replace `filterAttrs (k: _: hasAttr k t) s` with `builtins.intersectAttrs t s`")
					} else {
						names := g.mkApp(g.mkBuiltin("attrNames"), tClass)
						res := g.mkApp2(g.mkBuiltin("removeAttrs"), sClass, names)
						emit(id, res, "filterAttrs-removeAttrs", "replace negated `filterAttrs` with `builtins.removeAttrs s (builtins.attrNames t)`")
					}
				}
				// filterAttrs (k: _: !(elem k ks)) s == builtins.removeAttrs s ks
				if ksClass, ok := g.matchFilterAttrsNotElemLam(pred); ok {
					res := g.mkApp2(g.mkBuiltin("removeAttrs"), sClass, ksClass)
					emit(id, res, "filterAttrs-not-elem-removeAttrs", "replace `filterAttrs (k: _: !(elem k ks)) s` with `builtins.removeAttrs s ks`")
				}
			}
		case "listToAttrs":
			if len(app.args) == 1 {
				// listToAttrs (map (k: { name = k; value = body; }) (attrNames s)) -> builtins.mapAttrs (k: v: body[s.${k} := v]) s
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "map", 2) {
					mapFn, ks := inner[0], inner[1]
					for _, anArgs := range g.matchBuiltinAppClass(ks, "attrNames", 1) {
						sClass := anArgs[0]
						if kParam, valExpr, ok := g.matchNameValueLam(mapFn); ok {
							vParam := g.FreshVar("v")
							vIdent := g.mkIdent(vParam)
							// Replace s.${kParam} inside valExpr with vIdent if present!
							selNode := g.Add(ENode{Op: OpSelectDyn, Children: []EClassID{sClass, g.mkIdent(kParam)}})
							if g.Find(selNode) == g.Find(valExpr) {
								// Exact `value = s.${k}` -> just `s`!
								emit(id, sClass, "listToAttrs-identity-attrNames", "eliminate round-trip `listToAttrs (map (k: { name = k; value = s.${k}; }) (attrNames s))` -> `s`")
							} else {
								_ = vIdent
								res := g.mkApp2(g.mkBuiltin("mapAttrs"), g.mkLam(kParam, g.mkLam("_", valExpr)), sClass)
								emit(id, res, "listToAttrs-map-attrNames-mapAttrs", "replace `listToAttrs (map ... (attrNames s))` with `builtins.mapAttrs`")
							}
						}
					}
				}
			}
		case "foldl'", "foldl":
			if len(app.args) == 3 {
				g.applyFoldRules(id, app.fn, app.args[0], app.args[1], app.args[2], emit)
			}
		case "foldr":
			if len(app.args) == 3 {
				g.applyFoldrRules(id, app.args[0], app.args[1], app.args[2], emit)
			}
		}
	}
}

func (g *EGraph) applyFoldRules(id EClassID, foldName string, fnClass, initClass, listClass EClassID, emit func(EClassID, EClassID, string, string)) {
	initData := g.Class(initClass)
	if initData == nil {
		return
	}
	for _, fnNode := range g.nodesOfOp(fnClass, OpLam) {
		acc := fnNode.Label
		for _, innerLam := range g.nodesOfOp(fnNode.Children[0], OpLam) {
			elem := innerLam.Label
			if elem == acc {
				continue
			}
			bodyClass := innerLam.Children[0]
			for _, bn := range g.Class(bodyClass).Nodes {
				if bn.Op != OpBin {
					continue
				}
				switch bn.Label {
				case "++":
					// foldl' (acc: x: acc ++ [ e ]) [] xs == builtins.map (x: e) xs
					// foldl' (acc: x: acc ++ expr) [] xs == builtins.concatMap (x: expr) xs
					if initData.Data.IsEmptyList && g.isIdentClass(bn.Children[0], acc) && !g.ClassFreeVars(bn.Children[1])[acc] {
						rhs := bn.Children[1]
						emittedMap := false
						for _, ln := range g.nodesOfOp(rhs, OpList) {
							if len(ln.Children) == 1 {
								res := g.mkApp2(g.mkBuiltin("map"), g.mkLam(elem, ln.Children[0]), listClass)
								emit(id, res, "fold-concat-singleton-map", "replace O(N^2) `"+foldName+" (acc: x: acc ++ [ e ]) [] xs` with O(N) `builtins.map`")
								emittedMap = true
							}
						}
						if !emittedMap {
							res := g.mkApp2(g.mkBuiltin("concatMap"), g.mkLam(elem, rhs), listClass)
							emit(id, res, "fold-concat-concatMap", "replace O(N^2) `"+foldName+" (acc: x: acc ++ f x) [] xs` with O(N) `builtins.concatMap`")
						}
					}
				case "+":
					// foldl' (acc: x: acc + x) "" xs == builtins.concatStringsSep "" xs
					if initData.Data.HasStringLit && initData.Data.StringLit == "" && g.isIdentClass(bn.Children[0], acc) && !g.ClassFreeVars(bn.Children[1])[acc] {
						emptyStr := g.Add(ENode{Op: OpString, Label: ""})
						if g.isIdentClass(bn.Children[1], elem) {
							res := g.mkApp2(g.mkBuiltin("concatStringsSep"), emptyStr, listClass)
							emit(id, res, "fold-str-concatStringsSep", "replace O(N^2) string `"+foldName+"` with O(N) `builtins.concatStringsSep \"\"`")
						} else {
							mapped := g.mkApp2(g.mkBuiltin("map"), g.mkLam(elem, bn.Children[1]), listClass)
							res := g.mkApp2(g.mkBuiltin("concatStringsSep"), emptyStr, mapped)
							emit(id, res, "fold-str-map-concatStringsSep", "replace O(N^2) string `"+foldName+"` with O(N) `builtins.concatStringsSep \"\" (builtins.map ...)`")
						}
					}
				case "||":
					// foldl' (acc: x: acc || p x) false xs == builtins.any (x: p x) xs
					if initData.Data.HasBoolLit && !initData.Data.BoolLit && g.isIdentClass(bn.Children[0], acc) && !g.ClassFreeVars(bn.Children[1])[acc] {
						res := g.mkApp2(g.mkBuiltin("any"), g.mkLam(elem, bn.Children[1]), listClass)
						emit(id, res, "fold-or-any", "replace non-short-circuiting `"+foldName+" ||` with `builtins.any`")
					}
				case "&&":
					// foldl' (acc: x: acc && p x) true xs == builtins.all (x: p x) xs
					if initData.Data.HasBoolLit && initData.Data.BoolLit && g.isIdentClass(bn.Children[0], acc) && !g.ClassFreeVars(bn.Children[1])[acc] {
						res := g.mkApp2(g.mkBuiltin("all"), g.mkLam(elem, bn.Children[1]), listClass)
						emit(id, res, "fold-and-all", "replace non-short-circuiting `"+foldName+" &&` with `builtins.all`")
					}
				case "//":
					// foldl' (acc: x: acc // f x) {} xs -> lib.mergeAttrsList (builtins.map (x: f x) xs) when lib in scope
					if g.HasLibScope && initData.Data.IsEmptyAttr && g.isIdentClass(bn.Children[0], acc) && !g.ClassFreeVars(bn.Children[1])[acc] {
						if g.isIdentClass(bn.Children[1], elem) {
							res := g.mkApp(g.mkBuiltin("mergeAttrsList"), listClass)
							emit(id, res, "fold-update-mergeAttrsList", "replace O(N^2) `"+foldName+" //` with O(N log N) `lib.mergeAttrsList`")
						} else {
							mapped := g.mkApp2(g.mkBuiltin("map"), g.mkLam(elem, bn.Children[1]), listClass)
							res := g.mkApp(g.mkBuiltin("mergeAttrsList"), mapped)
							emit(id, res, "fold-update-map-mergeAttrsList", "replace O(N^2) `"+foldName+" //` with O(N log N) `lib.mergeAttrsList (builtins.map ...)`")
						}
					}
				}
			}
		}
	}
}

func (g *EGraph) applyFoldrRules(id EClassID, fnClass, initClass, listClass EClassID, emit func(EClassID, EClassID, string, string)) {
	initData := g.Class(initClass)
	if initData == nil {
		return
	}
	for _, fnNode := range g.nodesOfOp(fnClass, OpLam) {
		elem := fnNode.Label
		for _, innerLam := range g.nodesOfOp(fnNode.Children[0], OpLam) {
			acc := innerLam.Label
			if elem == acc {
				continue
			}
			bodyClass := innerLam.Children[0]
			for _, bn := range g.Class(bodyClass).Nodes {
				if bn.Op != OpBin {
					continue
				}
				switch bn.Label {
				case "++":
					// foldr (x: acc: [ e ] ++ acc) [] xs == builtins.map (x: e) xs
					// foldr (x: acc: f x ++ acc) [] xs == builtins.concatMap (x: f x) xs
					if initData.Data.IsEmptyList && g.isIdentClass(bn.Children[1], acc) && !g.ClassFreeVars(bn.Children[0])[acc] {
						lhs := bn.Children[0]
						emittedMap := false
						for _, ln := range g.nodesOfOp(lhs, OpList) {
							if len(ln.Children) == 1 {
								res := g.mkApp2(g.mkBuiltin("map"), g.mkLam(elem, ln.Children[0]), listClass)
								emit(id, res, "foldr-concat-map", "replace `foldr (x: acc: [ e ] ++ acc) [] xs` with `builtins.map`")
								emittedMap = true
							}
						}
						if !emittedMap {
							res := g.mkApp2(g.mkBuiltin("concatMap"), g.mkLam(elem, lhs), listClass)
							emit(id, res, "foldr-concat-concatMap", "replace `foldr (x: acc: f x ++ acc) [] xs` with `builtins.concatMap`")
						}
					}
				case "+":
					if initData.Data.HasStringLit && initData.Data.StringLit == "" && g.isIdentClass(bn.Children[1], acc) && !g.ClassFreeVars(bn.Children[0])[acc] {
						emptyStr := g.Add(ENode{Op: OpString, Label: ""})
						if g.isIdentClass(bn.Children[0], elem) {
							emit(id, g.mkApp2(g.mkBuiltin("concatStringsSep"), emptyStr, listClass), "foldr-str-concatStringsSep", "replace `foldr +` with `builtins.concatStringsSep \"\"`")
						} else {
							mapped := g.mkApp2(g.mkBuiltin("map"), g.mkLam(elem, bn.Children[0]), listClass)
							emit(id, g.mkApp2(g.mkBuiltin("concatStringsSep"), emptyStr, mapped), "foldr-str-map-concatStringsSep", "replace `foldr +` with `builtins.concatStringsSep \"\" (builtins.map ...)`")
						}
					}
				}
			}
		}
	}
}

// --- 3. Binary Operator Algebraic Rules ---

func (g *EGraph) applyBinRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 2 {
		return
	}
	l, r := n.Children[0], n.Children[1]
	ld, rd := g.Class(l), g.Class(r)
	if ld == nil || rd == nil {
		return
	}

	switch n.Label {
	case "++":
		// xs ++ [] == xs, [] ++ xs == xs
		if rd.Data.IsEmptyList {
			emit(id, l, "concat-empty-right", "simplify `xs ++ [ ]` -> `xs`")
		}
		if ld.Data.IsEmptyList {
			emit(id, r, "concat-empty-left", "simplify `[ ] ++ xs` -> `xs`")
		}
		// Flatten left/right nested ++ chains of length >= 3 into `builtins.concatLists [ a b c ... ]`!
		chain := g.collectConcatChain(id, 12)
		if len(chain) >= 3 {
			listNode := g.Add(ENode{Op: OpList, Children: chain})
			res := g.mkApp(g.mkBuiltin("concatLists"), listNode)
			emit(id, res, "concat-chain-flatten", fmt.Sprintf("flatten %d-way `++` chain into single `builtins.concatLists`", len(chain)))
		}
	case "//":
		if rd.Data.IsEmptyAttr {
			emit(id, l, "update-empty-right", "simplify `a // { }` -> `a`")
		}
		if ld.Data.IsEmptyAttr {
			emit(id, r, "update-empty-left", "simplify `{ } // a` -> `a`")
		}
	case "==", "!=", ">", "<", ">=", "<=":
		// length (filter p xs) > 0  /  length (filter p xs) != 0  /  filter p xs != []  -> builtins.any p xs
		// length (filter p xs) == 0 /  filter p xs == []  -> !(builtins.any p xs)
		g.applyLengthFilterComparisonRules(id, n.Label, l, r, emit)
	case "&&":
		if ld.Data.HasBoolLit {
			if ld.Data.BoolLit {
				emit(id, r, "and-true-left", "simplify `true && x` -> `x`")
			} else {
				emit(id, l, "and-false-left", "simplify `false && x` -> `false`")
			}
		}
		if rd.Data.HasBoolLit && rd.Data.BoolLit {
			emit(id, l, "and-true-right", "simplify `x && true` -> `x`")
		}
		if g.Find(l) == g.Find(r) {
			emit(id, l, "and-idempotent", "simplify `x && x` -> `x`")
		}
	case "||":
		if ld.Data.HasBoolLit {
			if ld.Data.BoolLit {
				emit(id, l, "or-true-left", "simplify `true || x` -> `true`")
			} else {
				emit(id, r, "or-false-left", "simplify `false || x` -> `x`")
			}
		}
		if rd.Data.HasBoolLit && !rd.Data.BoolLit {
			emit(id, l, "or-false-right", "simplify `x || false` -> `x`")
		}
		if g.Find(l) == g.Find(r) {
			emit(id, l, "or-idempotent", "simplify `x || x` -> `x`")
		}
	}
}

func (g *EGraph) applyLengthFilterComparisonRules(id EClassID, op string, l, r EClassID, emit func(EClassID, EClassID, string, string)) {
	ld, rd := g.Class(l), g.Class(r)
	if ld == nil || rd == nil {
		return
	}
	// Pattern A: `length (filter p xs) > 0` / `!= 0` / `>= 1` -> `builtins.any p xs`
	// Pattern B: `length (filter p xs) == 0` / `<= 0` -> `!(builtins.any p xs)`
	emitAny := func(filterArgs []EClassID, negated bool, desc string) {
		anyExpr := g.mkApp2(g.mkBuiltin("any"), filterArgs[0], filterArgs[1])
		if negated {
			emit(id, g.mkUnary("!", anyExpr), "length-filter-not-any", desc)
		} else {
			emit(id, anyExpr, "length-filter-any", desc)
		}
	}

	// Left is length (filter p xs), right is int 0 or 1
	for _, lenArgs := range g.matchBuiltinAppClass(l, "length", 1) {
		for _, fArgs := range g.matchBuiltinAppClass(lenArgs[0], "filter", 2) {
			if rd.Data.HasIntLit {
				if (op == ">" && rd.Data.IntLit == 0) || (op == "!=" && rd.Data.IntLit == 0) || (op == ">=" && rd.Data.IntLit == 1) {
					emitAny(fArgs, false, "replace `length (filter p xs) > 0` with short-circuiting `builtins.any p xs`")
				} else if (op == "==" && rd.Data.IntLit == 0) || (op == "<=" && rd.Data.IntLit == 0) {
					emitAny(fArgs, true, "replace `length (filter p xs) == 0` with short-circuiting `!(builtins.any p xs)`")
				}
			}
		}
		// length (attrNames s) == 0 -> s == { }, length (attrNames s) > 0 -> s != { }
		for _, anArgs := range g.matchBuiltinAppClass(lenArgs[0], "attrNames", 1) {
			if rd.Data.HasIntLit && rd.Data.IntLit == 0 {
				emptyAttr := g.Add(ENode{Op: OpAttr})
				if op == "==" || op == "<=" {
					emit(id, g.mkBin("==", anArgs[0], emptyAttr), "length-attrNames-empty", "replace `length (attrNames s) == 0` with `s == { }`")
				} else if op == ">" || op == "!=" {
					emit(id, g.mkBin("!=", anArgs[0], emptyAttr), "length-attrNames-nonempty", "replace `length (attrNames s) > 0` with `s != { }`")
				}
			}
		}
	}

	// `filter p xs == []` / `filter p xs != []`
	for _, fArgs := range g.matchBuiltinAppClass(l, "filter", 2) {
		if rd.Data.IsEmptyList {
			if op == "==" {
				emitAny(fArgs, true, "replace `filter p xs == [ ]` with `!(builtins.any p xs)`")
			} else if op == "!=" {
				emitAny(fArgs, false, "replace `filter p xs != [ ]` with `builtins.any p xs`")
			}
		}
	}
	for _, fArgs := range g.matchBuiltinAppClass(r, "filter", 2) {
		if ld.Data.IsEmptyList {
			if op == "==" {
				emitAny(fArgs, true, "replace `[ ] == filter p xs` with `!(builtins.any p xs)`")
			} else if op == "!=" {
				emitAny(fArgs, false, "replace `[ ] != filter p xs` with `builtins.any p xs`")
			}
		}
	}

	// `attrNames s == []` -> `s == {}`
	for _, anArgs := range g.matchBuiltinAppClass(l, "attrNames", 1) {
		if rd.Data.IsEmptyList {
			emptyAttr := g.Add(ENode{Op: OpAttr})
			if op == "==" {
				emit(id, g.mkBin("==", anArgs[0], emptyAttr), "attrNames-empty", "replace `attrNames s == [ ]` with `s == { }`")
			} else if op == "!=" {
				emit(id, g.mkBin("!=", anArgs[0], emptyAttr), "attrNames-nonempty", "replace `attrNames s != [ ]` with `s != { }`")
			}
		}
	}
}

// --- 4. Unary & Conditional Simplifications ---

func (g *EGraph) applyUnaryRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 1 || n.Label != "!" {
		return
	}
	sub := n.Children[0]
	// !!x -> x
	for _, un := range g.nodesOfOp(sub, OpUnary) {
		if un.Label == "!" && len(un.Children) == 1 {
			emit(id, un.Children[0], "double-neg-elim", "simplify `!!x` -> `x`")
		}
	}
	// !true -> false, !false -> true
	if ec := g.Class(sub); ec != nil && ec.Data.HasBoolLit {
		if ec.Data.BoolLit {
			emit(id, g.Add(ENode{Op: OpBool, Label: "false"}), "not-true", "fold `!true` -> `false`")
		} else {
			emit(id, g.Add(ENode{Op: OpBool, Label: "true"}), "not-false", "fold `!false` -> `true`")
		}
	}
	// !(a == b) -> a != b, !(a != b) -> a == b
	for _, bn := range g.nodesOfOp(sub, OpBin) {
		if bn.Label == "==" {
			emit(id, g.mkBin("!=", bn.Children[0], bn.Children[1]), "not-eq", "simplify `!(a == b)` -> `a != b`")
		} else if bn.Label == "!=" {
			emit(id, g.mkBin("==", bn.Children[0], bn.Children[1]), "not-neq", "simplify `!(a != b)` -> `a == b`")
		}
	}
}

func (g *EGraph) applyIfRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 3 {
		return
	}
	c, t, e := n.Children[0], n.Children[1], n.Children[2]
	if cd := g.Class(c); cd != nil && cd.Data.HasBoolLit {
		if cd.Data.BoolLit {
			emit(id, t, "if-true", "fold `if true then t else e` -> `t`")
		} else {
			emit(id, e, "if-false", "fold `if false then t else e` -> `e`")
		}
	}
	if g.Find(t) == g.Find(e) {
		emit(id, t, "if-same-branch", "simplify `if c then x else x` -> `x`")
	}
	// if c then true else false -> c (only when c is known bool or comparison/unary !)
	if td, ed := g.Class(t), g.Class(e); td != nil && ed != nil && td.Data.HasBoolLit && ed.Data.HasBoolLit {
		if td.Data.BoolLit && !ed.Data.BoolLit {
			emit(id, c, "if-bool-id", "simplify `if c then true else false` -> `c`")
		} else if !td.Data.BoolLit && ed.Data.BoolLit {
			emit(id, g.mkUnary("!", c), "if-bool-not", "simplify `if c then false else true` -> `!c`")
		}
	}
}

// --- Pattern Matching Helpers ---

type builtinAppMatch struct {
	fn   string
	args []EClassID
}

func (g *EGraph) matchBuiltinApps(n ENode) []builtinAppMatch {
	if n.Op != OpApp || len(n.Children) != 2 {
		return nil
	}
	var out []builtinAppMatch
	var rec func(cur EClassID, revArgs []EClassID, depth int)
	rec = func(cur EClassID, revArgs []EClassID, depth int) {
		if depth > 4 {
			return
		}
		ec := g.Class(cur)
		if ec == nil {
			return
		}
		for _, cn := range ec.Nodes {
			if cn.Op == OpBuiltin {
				args := make([]EClassID, len(revArgs))
				for i := range revArgs {
					args[i] = revArgs[len(revArgs)-1-i]
				}
				out = append(out, builtinAppMatch{fn: cn.Label, args: args})
			} else if cn.Op == OpApp && len(cn.Children) == 2 {
				rec(cn.Children[0], append(revArgs, cn.Children[1]), depth+1)
			}
		}
	}
	rec(n.Children[0], []EClassID{n.Children[1]}, 0)
	return out
}

func (g *EGraph) matchBuiltinAppClass(id EClassID, wantFn string, wantArity int) [][]EClassID {
	ec := g.Class(id)
	if ec == nil {
		return nil
	}
	var out [][]EClassID
	for _, n := range ec.Nodes {
		if n.Op != OpApp {
			continue
		}
		for _, m := range g.matchBuiltinApps(n) {
			if m.fn == wantFn && len(m.args) == wantArity {
				out = append(out, m.args)
			}
		}
	}
	return out
}

func (g *EGraph) nodesOfOp(id EClassID, op OpKind) []ENode {
	ec := g.Class(id)
	if ec == nil {
		return nil
	}
	var out []ENode
	for _, n := range ec.Nodes {
		if n.Op == op {
			out = append(out, n)
		}
	}
	return out
}

func (g *EGraph) isCheapAtom(id EClassID) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		switch n.Op {
		case OpIdent, OpInt, OpFloat, OpBool, OpNull, OpString, OpPath, OpBuiltin:
			return true
		}
	}
	return false
}

func (g *EGraph) isIdentityLam(id EClassID) bool {
	for _, ln := range g.nodesOfOp(id, OpLam) {
		if g.isIdentClass(ln.Children[0], ln.Label) {
			return true
		}
	}
	return false
}

func (g *EGraph) isTwoArgLam(id EClassID) bool {
	for _, l1 := range g.nodesOfOp(id, OpLam) {
		if len(g.nodesOfOp(l1.Children[0], OpLam)) > 0 {
			return true
		}
	}
	return false
}

func (g *EGraph) matchIgnoreFirstArgLam(id EClassID) (string, EClassID, bool) {
	for _, l1 := range g.nodesOfOp(id, OpLam) {
		kParam := l1.Label
		for _, l2 := range g.nodesOfOp(l1.Children[0], OpLam) {
			vParam := l2.Label
			body := l2.Children[0]
			if kParam == vParam || !g.ClassFreeVars(body)[kParam] {
				return vParam, body, true
			}
		}
	}
	return "", InvalidClass, false
}

func (g *EGraph) matchIgnoreSecondArgLam(id EClassID) (string, EClassID, bool) {
	for _, l1 := range g.nodesOfOp(id, OpLam) {
		kParam := l1.Label
		for _, l2 := range g.nodesOfOp(l1.Children[0], OpLam) {
			vParam := l2.Label
			body := l2.Children[0]
			if vParam != kParam && !g.ClassFreeVars(body)[vParam] {
				return kParam, body, true
			}
		}
	}
	return "", InvalidClass, false
}

func (g *EGraph) matchSelectLam(id EClassID) (string, bool) {
	for _, ln := range g.nodesOfOp(id, OpLam) {
		param := ln.Label
		for _, sn := range g.nodesOfOp(ln.Children[0], OpSelect) {
			if g.isIdentClass(sn.Children[0], param) {
				return sn.Label, true
			}
		}
	}
	return "", false
}

func (g *EGraph) matchHasAttrLam(id EClassID) (string, bool) {
	for _, ln := range g.nodesOfOp(id, OpLam) {
		param := ln.Label
		for _, hn := range g.nodesOfOp(ln.Children[0], OpHasAttr) {
			if g.isIdentClass(hn.Children[0], param) {
				return hn.Label, true
			}
		}
		// Also match `x: builtins.hasAttr "k" x`
		for _, args := range g.matchBuiltinAppClass(ln.Children[0], "hasAttr", 2) {
			if kEC := g.Class(args[0]); kEC != nil && kEC.Data.HasStringLit && g.isIdentClass(args[1], param) {
				return kEC.Data.StringLit, true
			}
		}
	}
	return "", false
}

func (g *EGraph) matchConditionalSelectSingletonLam(id EClassID) (string, bool) {
	for _, ln := range g.nodesOfOp(id, OpLam) {
		param := ln.Label
		for _, ifn := range g.nodesOfOp(ln.Children[0], OpIf) {
			cond, thenC, elseC := ifn.Children[0], ifn.Children[1], ifn.Children[2]
			if ec := g.Class(elseC); ec == nil || !ec.Data.IsEmptyList {
				continue
			}
			// Check cond is `param ? k` or `hasAttr "k" param`
			attrK := ""
			for _, hn := range g.nodesOfOp(cond, OpHasAttr) {
				if g.isIdentClass(hn.Children[0], param) {
					attrK = hn.Label
					break
				}
			}
			if attrK == "" {
				for _, args := range g.matchBuiltinAppClass(cond, "hasAttr", 2) {
					if kEC := g.Class(args[0]); kEC != nil && kEC.Data.HasStringLit && g.isIdentClass(args[1], param) {
						attrK = kEC.Data.StringLit
						break
					}
				}
			}
			if attrK == "" {
				continue
			}
			// Check thenC is `[ param.<attrK> ]`
			for _, listN := range g.nodesOfOp(thenC, OpList) {
				if len(listN.Children) != 1 {
					continue
				}
				for _, sn := range g.nodesOfOp(listN.Children[0], OpSelect) {
					if sn.Label == attrK && g.isIdentClass(sn.Children[0], param) {
						return attrK, true
					}
				}
			}
		}
	}
	return "", false
}

func (g *EGraph) matchSingletonListLam(id EClassID) (string, EClassID, bool) {
	for _, ln := range g.nodesOfOp(id, OpLam) {
		for _, listN := range g.nodesOfOp(ln.Children[0], OpList) {
			if len(listN.Children) == 1 {
				return ln.Label, listN.Children[0], true
			}
		}
	}
	return "", InvalidClass, false
}

func (g *EGraph) isAttrSelectByParamLam(lamClass, sClass EClassID) bool {
	sClass = g.Find(sClass)
	for _, ln := range g.nodesOfOp(lamClass, OpLam) {
		param := ln.Label
		for _, sn := range g.nodesOfOp(ln.Children[0], OpSelectDyn) {
			if g.Find(sn.Children[0]) == sClass && g.isIdentClass(sn.Children[1], param) {
				return true
			}
		}
	}
	return false
}

func (g *EGraph) matchFilterAttrsHasAttrLam(predClass EClassID) (EClassID, bool, bool) {
	for _, lam1 := range g.nodesOfOp(predClass, OpLam) {
		kParam := lam1.Label
		for _, lam2 := range g.nodesOfOp(lam1.Children[0], OpLam) {
			vParam := lam2.Label
			body := lam2.Children[0]
			if g.ClassFreeVars(body)[vParam] {
				continue
			}
			// Direct `hasAttr k t` or `t ? ${k}`
			if t, ok := g.matchHasAttrOfParam(body, kParam); ok {
				return t, false, true
			}
			// Negated `!(hasAttr k t)` or `!(t ? ${k})`
			for _, un := range g.nodesOfOp(body, OpUnary) {
				if un.Label == "!" {
					if t, ok := g.matchHasAttrOfParam(un.Children[0], kParam); ok {
						return t, true, true
					}
				}
			}
		}
	}
	return InvalidClass, false, false
}

func (g *EGraph) matchHasAttrOfParam(body EClassID, kParam string) (EClassID, bool) {
	for _, args := range g.matchBuiltinAppClass(body, "hasAttr", 2) {
		if g.isIdentClass(args[0], kParam) && !g.ClassFreeVars(args[1])[kParam] {
			return args[1], true
		}
	}
	for _, hn := range g.nodesOfOp(body, OpHasAttrDyn) {
		if g.isIdentClass(hn.Children[1], kParam) && !g.ClassFreeVars(hn.Children[0])[kParam] {
			return hn.Children[0], true
		}
	}
	return InvalidClass, false
}

func (g *EGraph) matchFilterAttrsNotElemLam(predClass EClassID) (EClassID, bool) {
	for _, lam1 := range g.nodesOfOp(predClass, OpLam) {
		kParam := lam1.Label
		for _, lam2 := range g.nodesOfOp(lam1.Children[0], OpLam) {
			vParam := lam2.Label
			body := lam2.Children[0]
			if g.ClassFreeVars(body)[vParam] {
				continue
			}
			for _, un := range g.nodesOfOp(body, OpUnary) {
				if un.Label == "!" {
					for _, args := range g.matchBuiltinAppClass(un.Children[0], "elem", 2) {
						if g.isIdentClass(args[0], kParam) && !g.ClassFreeVars(args[1])[kParam] {
							return args[1], true
						}
					}
				}
			}
		}
	}
	return InvalidClass, false
}

func (g *EGraph) matchNameValueLam(lamClass EClassID) (string, EClassID, bool) {
	for _, ln := range g.nodesOfOp(lamClass, OpLam) {
		param := ln.Label
		for _, an := range g.nodesOfOp(ln.Children[0], OpAttr) {
			if an.Label == "name\x00value" && len(an.Children) == 2 {
				if g.isIdentClass(an.Children[0], param) {
					return param, an.Children[1], true
				}
			}
		}
	}
	return "", InvalidClass, false
}

func (g *EGraph) collectConcatChain(id EClassID, maxLen int) []EClassID {
	var out []EClassID
	var walk func(c EClassID, depth int)
	walk = func(c EClassID, depth int) {
		if len(out) > maxLen || depth > maxLen {
			return
		}
		ec := g.Class(c)
		if ec == nil {
			return
		}
		for _, n := range ec.Nodes {
			if n.Op == OpBin && n.Label == "++" {
				walk(n.Children[0], depth+1)
				walk(n.Children[1], depth+1)
				return
			}
		}
		out = append(out, g.Find(c))
	}
	walk(id, 0)
	if len(out) > maxLen {
		return nil
	}
	return out
}

// OptimizeResult holds the outcome of optimizing a single Nix expression via Equality Saturation.
type OptimizeResult struct {
	Original     string          `json:"original"`
	Optimized    string          `json:"optimized"`
	OriginalCost float64         `json:"original_cost"`
	BestCost     float64         `json:"best_cost"`
	Improved     bool            `json:"improved"`
	Candidates   []Candidate     `json:"candidates,omitempty"`
	Stats        SaturationStats `json:"stats"`
}

func formatRuleChain(rules []AppliedRule) string {
	if len(rules) == 0 {
		return ""
	}
	names := make([]string, len(rules))
	for i, r := range rules {
		names[i] = r.Rule
	}
	return strings.Join(names, " -> ")
}
