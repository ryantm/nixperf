package egraph

import (
	"fmt"
	"math"
	"strings"
)

// SaturateConfig controls equality saturation resource limits.
type SaturateConfig struct {
	MaxIterations int
	MaxNodes      int
	Target        string // optional evaluator cost model target ("nix", "iets", "both")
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
			case OpLam:
				g.applyLamRules(id, n, addMerge)
			case OpApp:
				g.applyAppRules(id, n, addMerge)
			case OpBin:
				g.applyBinRules(id, n, addMerge)
			case OpUnary:
				g.applyUnaryRules(id, n, addMerge)
			case OpIf:
				g.applyIfRules(id, n, addMerge)
			case OpSelect:
				g.applySelectRules(id, n, addMerge)
			case OpHasAttr:
				g.applyHasAttrRules(id, n, addMerge)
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

	// CSE on identical nested let bindings: `let x = e; in let y = e; in body` -> `let x = e; in body[y := x]`
	if !g.ClassFreeVars(val)[name] {
		for _, innerLet := range g.nodesOfOp(body, OpLet) {
			if len(innerLet.Children) != 2 {
				continue
			}
			yName, yVal, innerBody := innerLet.Label, innerLet.Children[0], innerLet.Children[1]
			if g.Find(yVal) == g.Find(val) && !g.ClassFreeVars(yVal)[yName] {
				if yName == name {
					res := g.Add(ENode{Op: OpLet, Label: name, Children: []EClassID{val, innerBody}})
					emit(id, res, "let-cse-binding", fmt.Sprintf("deduplicate identical let binding `%s`", name))
				} else {
					rewrittenBody := g.Subst(innerBody, yName, g.mkIdent(name))
					if rewrittenBody != InvalidClass {
						res := g.Add(ENode{Op: OpLet, Label: name, Children: []EClassID{val, rewrittenBody}})
						emit(id, res, "let-cse-binding", fmt.Sprintf("deduplicate identical let bindings `%s` and `%s`", name, yName))
					}
				}
			}
		}
	}
}

func (g *EGraph) applyLamRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 1 {
		return
	}
	param := n.Label
	body := n.Children[0]

	// Loop-invariant let-floating out of a lambda:
	// `p: let v = val; in inner` -> `let v' = val; in p: inner'` when `p` is not free in `val`.
	// 100% sound in lazy Nix because `let` bindings are lazy thunks.
	for _, ln := range g.nodesOfOp(body, OpLet) {
		if len(ln.Children) != 2 {
			continue
		}
		vName, val, inner := ln.Label, ln.Children[0], ln.Children[1]
		if g.isCheapAtom(val) {
			continue
		}
		valFV := g.ClassFreeVars(val)
		if valFV[param] || valFV[vName] {
			continue
		}
		// Avoid creating duplicate floated lets if this class already contains an OpLet with val.
		alreadyFloated := false
		for _, existing := range g.nodesOfOp(id, OpLet) {
			if len(existing.Children) == 2 && g.Find(existing.Children[0]) == g.Find(val) {
				alreadyFloated = true
				break
			}
		}
		if alreadyFloated {
			continue
		}
		newName := vName
		newInner := inner
		if newName == param {
			newName = g.FreshVar(vName)
			newInner = g.Subst(inner, vName, g.mkIdent(newName))
			if newInner == InvalidClass {
				continue
			}
		}
		floated := g.Add(ENode{Op: OpLet, Label: newName, Children: []EClassID{val, g.mkLam(param, newInner)}})
		emit(id, floated, "let-float-lam", fmt.Sprintf("float loop-invariant binding `%s` out of lambda `%s:`", vName, param))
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
	// When `x` occurs >= 2 times and `arg` is non-atomic, convert to a shared `let` binding (`beta-to-let`)
	// to avoid both duplicating work and paying Closure/beta-redex overhead.
	if fnEC := g.Class(fnClass); fnEC != nil {
		for _, fnNode := range fnEC.Nodes {
			if fnNode.Op == OpLam && len(fnNode.Children) == 1 {
				uses := g.CountVarOccurrences(fnNode.Children[0], fnNode.Label)
				if uses == 0 || uses == 1 || g.isCheapAtom(argClass) {
					reduced := g.Subst(fnNode.Children[0], fnNode.Label, argClass)
					if reduced != InvalidClass {
						emit(id, reduced, "beta-reduce", fmt.Sprintf("beta-reduce application of `(%s: ...)`", fnNode.Label))
					}
				} else if uses >= 2 {
					bound := fnNode.Label
					body := fnNode.Children[0]
					if g.ClassFreeVars(argClass)[bound] {
						fresh := g.FreshVar(bound)
						renamed := g.Subst(body, bound, g.mkIdent(fresh))
						if renamed == InvalidClass {
							continue
						}
						bound = fresh
						body = renamed
					}
					letNode := g.Add(ENode{Op: OpLet, Label: bound, Children: []EClassID{argClass, body}})
					emit(id, letNode, "beta-to-let", fmt.Sprintf("lower multi-use beta-redex `(%s: ...)` to shared `let` binding", fnNode.Label))
				}
			}
		}
	}

	// 2b. Let-floating out of application argument / function positions:
	// `fn (let v = val; in arg)` -> `let v = val; in fn arg`
	// `(let v = val; in fn) arg` -> `let v = val; in fn arg`
	for _, ln := range g.nodesOfOp(argClass, OpLet) {
		if len(ln.Children) != 2 || g.isCheapAtom(ln.Children[0]) {
			continue
		}
		vName, val, innerArg := ln.Label, ln.Children[0], ln.Children[1]
		if g.ClassFreeVars(val)[vName] {
			continue
		}
		already := false
		for _, existing := range g.nodesOfOp(id, OpLet) {
			if len(existing.Children) == 2 && g.Find(existing.Children[0]) == g.Find(val) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		newName, newArg := vName, innerArg
		if g.ClassFreeVars(fnClass)[newName] {
			newName = g.FreshVar(vName)
			newArg = g.Subst(innerArg, vName, g.mkIdent(newName))
			if newArg == InvalidClass {
				continue
			}
		}
		floated := g.Add(ENode{Op: OpLet, Label: newName, Children: []EClassID{val, g.mkApp(fnClass, newArg)}})
		emit(id, floated, "let-float-app", fmt.Sprintf("float `let %s` out of application argument", vName))
	}
	for _, ln := range g.nodesOfOp(fnClass, OpLet) {
		if len(ln.Children) != 2 || g.isCheapAtom(ln.Children[0]) {
			continue
		}
		vName, val, innerFn := ln.Label, ln.Children[0], ln.Children[1]
		if g.ClassFreeVars(val)[vName] {
			continue
		}
		already := false
		for _, existing := range g.nodesOfOp(id, OpLet) {
			if len(existing.Children) == 2 && g.Find(existing.Children[0]) == g.Find(val) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		newName, newFn := vName, innerFn
		if g.ClassFreeVars(argClass)[newName] {
			newName = g.FreshVar(vName)
			newFn = g.Subst(innerFn, vName, g.mkIdent(newName))
			if newFn == InvalidClass {
				continue
			}
		}
		floated := g.Add(ENode{Op: OpLet, Label: newName, Children: []EClassID{val, g.mkApp(newFn, argClass)}})
		emit(id, floated, "let-float-app", fmt.Sprintf("float `let %s` out of application function", vName))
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
				// attrNames { a = 1; b = 2; } == [ "a" "b" ]
				for _, an := range g.nodesOfOp(app.args[0], OpAttr) {
					if len(an.Children) == 0 {
						emit(id, g.Add(ENode{Op: OpList}), "attrNames-attr-const", "fold `attrNames { }` -> `[ ]`")
					} else {
						keys := strings.Split(an.Label, "\x00")
						if len(keys) == len(an.Children) {
							elems := make([]EClassID, len(keys))
							for i, k := range keys {
								elems[i] = g.Add(ENode{Op: OpString, Label: k})
							}
							emit(id, g.Add(ENode{Op: OpList, Children: elems}), "attrNames-attr-const", "fold `attrNames` of static attrset literal")
						}
					}
				}
			}
		case "hasAttr":
			if len(app.args) == 2 {
				// hasAttr k (mapAttrs f s) == hasAttr k s
				for _, inner := range g.matchBuiltinAppClass(app.args[1], "mapAttrs", 2) {
					res := g.mkApp2(g.mkBuiltin("hasAttr"), app.args[0], inner[1])
					emit(id, res, "hasAttr-mapAttrs-elim", "eliminate unused `mapAttrs` inside `hasAttr`")
				}
				// hasAttr "k" { ... } == true / false
				if kEC := g.Class(app.args[0]); kEC != nil && kEC.Data.HasStringLit {
					for _, an := range g.nodesOfOp(app.args[1], OpAttr) {
						found := false
						if len(an.Children) > 0 {
							for _, k := range strings.Split(an.Label, "\x00") {
								if k == kEC.Data.StringLit {
									found = true
									break
								}
							}
						}
						lbl := "false"
						if found {
							lbl = "true"
						}
						emit(id, g.Add(ENode{Op: OpBool, Label: lbl}), "hasAttr-builtin-const", "fold `hasAttr` on static attrset literal")
					}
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
				// attrValues { a = 1; b = 2; } == [ 1 2 ]
				for _, an := range g.nodesOfOp(app.args[0], OpAttr) {
					elems := make([]EClassID, len(an.Children))
					copy(elems, an.Children)
					emit(id, g.Add(ENode{Op: OpList, Children: elems}), "attrValues-attr-const", "fold `attrValues` of static attrset literal")
				}
			}
		case "mapAttrs":
			if len(app.args) == 2 {
				f, s := app.args[0], app.args[1]
				// mapAttrs (_: v: v) s == s (only when s is statically proven to be an attrset)
				if vParam, body, ok := g.matchIgnoreFirstArgLam(f); ok && g.isIdentClass(body, vParam) {
					if sEC := g.Class(s); sEC != nil && sEC.Data.IsAttrExpr {
						emit(id, s, "mapAttrs-id-elim", "eliminate identity `mapAttrs (_: v: v) s` -> `s`")
					}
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
				// reverseList (reverseList xs) == xs (only when xs is statically proven to be a list)
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "reverseList", 1) {
					if xsEC := g.Class(inner[0]); xsEC != nil && xsEC.Data.IsListExpr {
						emit(id, inner[0], "reverse-involution", "cancel `reverseList (reverseList xs)` -> `xs`")
					}
				}
				// reverseList [ e0 ... ek ] == [ ek ... e0 ]
				for _, ln := range g.nodesOfOp(app.args[0], OpList) {
					rev := make([]EClassID, len(ln.Children))
					for i := range ln.Children {
						rev[i] = ln.Children[len(ln.Children)-1-i]
					}
					emit(id, g.Add(ENode{Op: OpList, Children: rev}), "reverseList-list-const", "fold `reverseList` of static list literal")
				}
			}
		case "head":
			if len(app.args) == 1 {
				// head [ e0 e1 ... ] == e0 (non-empty list literal)
				for _, ln := range g.nodesOfOp(app.args[0], OpList) {
					if len(ln.Children) >= 1 {
						emit(id, ln.Children[0], "head-list-const", "fold `head` of non-empty list literal")
					}
				}
				// head (map f xs) -> f (head xs) when f is provably strict OR xs is provably non-empty!
				for _, inner := range g.matchBuiltinAppClass(app.args[0], "map", 2) {
					fEC, xsEC := g.Class(inner[0]), g.Class(inner[1])
					strictF := fEC != nil && fEC.Data.IsStrictLam
					nonEmptyXS := xsEC != nil && xsEC.Data.IsNonEmptyList
					if strictF || nonEmptyXS {
						res := g.mkApp(inner[0], g.mkApp(g.mkBuiltin("head"), inner[1]))
						reason := "non-empty list"
						if strictF {
							reason = "provably strict lambda"
						}
						emit(id, res, "head-map-fusion", fmt.Sprintf("deforest `head (map f xs)` -> `f (head xs)` (%s)", reason))
					}
				}
			}
		case "tail":
			if len(app.args) == 1 {
				// tail [ e0 e1 ... ] == [ e1 ... ]
				for _, ln := range g.nodesOfOp(app.args[0], OpList) {
					if len(ln.Children) >= 1 {
						rest := make([]EClassID, len(ln.Children)-1)
						copy(rest, ln.Children[1:])
						emit(id, g.Add(ENode{Op: OpList, Children: rest}), "tail-list-const", "fold `tail` of non-empty list literal")
					}
				}
			}
		case "elemAt":
			if len(app.args) == 2 {
				xs, idx := app.args[0], app.args[1]
				idxEC := g.Class(idx)
				// elemAt [ e0 ... ek ] i == ei when 0 <= i < len
				if idxEC != nil && idxEC.Data.HasIntLit && idxEC.Data.IntLit >= 0 {
					for _, ln := range g.nodesOfOp(xs, OpList) {
						if int(idxEC.Data.IntLit) < len(ln.Children) {
							emit(id, ln.Children[idxEC.Data.IntLit], "elemAt-list-const", "fold `elemAt` of static list literal")
						}
					}
				}
				// elemAt (map f xs) i -> f (elemAt xs i) when f is provably strict
				// (or xs has known length and 0 <= i < len).
				for _, inner := range g.matchBuiltinAppClass(xs, "map", 2) {
					fEC, baseEC := g.Class(inner[0]), g.Class(inner[1])
					strictF := fEC != nil && fEC.Data.IsStrictLam
					inBounds := baseEC != nil && baseEC.Data.HasListLen && idxEC != nil && idxEC.Data.HasIntLit &&
						idxEC.Data.IntLit >= 0 && int(idxEC.Data.IntLit) < baseEC.Data.ListLen
					if strictF || inBounds {
						res := g.mkApp(inner[0], g.mkApp2(g.mkBuiltin("elemAt"), inner[1], idx))
						reason := "in-bounds index"
						if strictF {
							reason = "provably strict lambda"
						}
						emit(id, res, "elemAt-map-fusion", fmt.Sprintf("deforest `elemAt (map f xs) i` -> `f (elemAt xs i)` (%s)", reason))
					}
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
				// length xs == k when list length is statically known via lattice (literal, map, reverseList, genList, ++)
				if argEC := g.Class(app.args[0]); argEC != nil && argEC.Data.HasListLen {
					res := g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", argEC.Data.ListLen)})
					emit(id, res, "length-list-const", "fold `length` of statically-sized list")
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
				// concatStringsSep sep [ "a" "b" ... ] -> "a<sep>b..." when all literals
				if sepEC := g.Class(app.args[0]); sepEC != nil && sepEC.Data.HasStringLit {
					for _, ln := range g.nodesOfOp(app.args[1], OpList) {
						parts := make([]string, len(ln.Children))
						allLit := true
						for i, c := range ln.Children {
							ec := g.Class(c)
							if ec == nil || !ec.Data.HasStringLit {
								allLit = false
								break
							}
							parts[i] = ec.Data.StringLit
						}
						if allLit {
							joined := strings.Join(parts, sepEC.Data.StringLit)
							emit(id, g.Add(ENode{Op: OpString, Label: joined}), "concatStringsSep-const", "fold `concatStringsSep` on static string literals")
						}
					}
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
				// map (x: x) xs == xs (only when xs is statically proven to be a list)
				if g.isIdentityLam(f) {
					if xsEC := g.Class(xs); xsEC != nil && xsEC.Data.IsListExpr {
						emit(id, xs, "map-id-elim", "eliminate identity `map (x: x) xs` -> `xs`")
					}
				}
				// map f (map g xs) -> map (x: f (g x)) xs
				// Allowed for both inline lambdas (which beta-reduce on all targets) and opaque
				// functions (where dual-evaluator cost model preserves Nix and fuses on iets!).
				for _, inner := range g.matchBuiltinAppClass(xs, "map", 2) {
					gFn, base := inner[0], inner[1]
					// Avoid regenerating duplicate alpha-variants once a fused map over `base` exists in `id`.
					alreadyFused := false
					for _, existing := range g.matchBuiltinAppClass(id, "map", 2) {
						if g.Find(existing[1]) == g.Find(base) {
							alreadyFused = true
							break
						}
					}
					if !alreadyFused {
						v := g.FreshVar("x")
						vID := g.mkIdent(v)
						composed := g.mkLam(v, g.mkApp(f, g.mkApp(gFn, vID)))
						res := g.mkApp2(g.mkBuiltin("map"), composed, base)
						emit(id, res, "map-map-fuse", "fuse `map f (map g xs)` -> `builtins.map (x: f (g x)) xs`")
					}
				}
				// map f (filter p xs):
				// (a) Special case: map (x: x.k) (filter (x: x ? k) xs) == builtins.catAttrs "k" xs
				//     ONLY when every element of xs is statically proven to be an attrset!
				//     (`catAttrs` crashes on non-attrset elements like ints/null, whereas `x ? k` returns false.)
				// (b) General case when both f and p are inline lambdas: fuse to concatMap (x: if p x then [ f x ] else []) xs
				//     (empirically verified -20% to -33% calls/Envs across all selectivities, and 100% sound on heterogeneous lists!).
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					p, base := inner[0], inner[1]
					if baseEC := g.Class(base); baseEC != nil && baseEC.Data.AllElemsAttrSet {
						if attrK, ok := g.matchSelectLam(f); ok {
							if hasK, ok2 := g.matchHasAttrLam(p); ok2 && attrK == hasK {
								kStr := g.Add(ENode{Op: OpString, Label: attrK})
								res := g.mkApp2(g.mkBuiltin("catAttrs"), kStr, base)
								emit(id, res, "map-filter-catAttrs", fmt.Sprintf("fuse `map (x: x.%s) (filter (x: x ? %s) xs)` -> `builtins.catAttrs %q xs`", attrK, attrK, attrK))
							}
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
				// ONLY when every element of xs is statically proven to be an attrset!
				if xsEC := g.Class(xs); xsEC != nil && xsEC.Data.AllElemsAttrSet {
					if attrK, ok := g.matchConditionalSelectSingletonLam(f); ok {
						kStr := g.Add(ENode{Op: OpString, Label: attrK})
						res := g.mkApp2(g.mkBuiltin("catAttrs"), kStr, xs)
						emit(id, res, "concatMap-catAttrs", fmt.Sprintf("fuse `concatMap` attribute projection into `builtins.catAttrs %q`", attrK))
					}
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
				// ONLY when p is a pure predicate (cannot throw on later elements that `any` short-circuits past).
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					if g.isPurePredicate(inner[0]) {
						v := g.FreshVar("y")
						vID := g.mkIdent(v)
						pred := g.mkLam(v, g.mkBin("&&", g.mkApp(inner[0], vID), g.mkBin("==", vID, x)))
						res := g.mkApp2(g.mkBuiltin("any"), pred, inner[1])
						emit(id, res, "elem-filter-any", "fuse `elem x (filter p ys)` -> short-circuiting `builtins.any (y: p y && y == x) ys`")
					}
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
				// ONLY when q is a pure predicate (cannot throw on later elements that short-circuiting skips).
				for _, inner := range g.matchBuiltinAppClass(xs, "filter", 2) {
					if !g.isPurePredicate(inner[0]) {
						continue
					}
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
				sEC := g.Class(sClass)
				sNonEmpty := sEC != nil && sEC.Data.IsNonEmptyAttr
				// filterAttrs (k: _: hasAttr k t) s == builtins.intersectAttrs t s
				// ONLY when t is proven pure+attrset OR s is proven non-empty (otherwise
				// `filterAttrs ... {}` never forces `t`, whereas `intersectAttrs`/`attrNames` forces `t` eagerly!).
				if tClass, negated, ok := g.matchFilterAttrsHasAttrLam(pred); ok {
					tEC := g.Class(tClass)
					tPureAttr := tEC != nil && tEC.Data.IsPure && tEC.Data.IsAttrExpr
					if tPureAttr || sNonEmpty {
						if !negated {
							res := g.mkApp2(g.mkBuiltin("intersectAttrs"), tClass, sClass)
							emit(id, res, "filterAttrs-intersectAttrs", "replace `filterAttrs (k: _: hasAttr k t) s` with `builtins.intersectAttrs t s`")
						} else {
							names := g.mkApp(g.mkBuiltin("attrNames"), tClass)
							res := g.mkApp2(g.mkBuiltin("removeAttrs"), sClass, names)
							emit(id, res, "filterAttrs-removeAttrs", "replace negated `filterAttrs` with `builtins.removeAttrs s (builtins.attrNames t)`")
						}
					}
				}
				// filterAttrs (k: _: !(elem k ks)) s == builtins.removeAttrs s ks
				// ONLY when ks is statically a list of strings AND (ks is pure OR s is proven non-empty).
				if ksClass, ok := g.matchFilterAttrsNotElemLam(pred); ok {
					ksEC := g.Class(ksClass)
					if ksEC != nil && ksEC.Data.AllElemsString && (ksEC.Data.IsPure || sNonEmpty) {
						res := g.mkApp2(g.mkBuiltin("removeAttrs"), sClass, ksClass)
						emit(id, res, "filterAttrs-not-elem-removeAttrs", "replace `filterAttrs (k: _: !(elem k ks)) s` with `builtins.removeAttrs s ks`")
					}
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
							// Replace s.${kParam} inside valExpr with vIdent if present!
							selNode := g.Add(ENode{Op: OpSelectDyn, Children: []EClassID{sClass, g.mkIdent(kParam)}})
							if g.Find(selNode) == g.Find(valExpr) {
								// Exact `value = s.${k}` -> just `s` (only when s is statically an attrset)!
								if sEC := g.Class(sClass); sEC != nil && sEC.Data.IsAttrExpr {
									emit(id, sClass, "listToAttrs-identity-attrNames", "eliminate round-trip `listToAttrs (map (k: { name = k; value = s.${k}; }) (attrNames s))` -> `s`")
								}
							} else {
								vParam := g.FreshVarAvoiding("v", g.ClassFreeVars(valExpr), map[string]bool{kParam: true})
								res := g.mkApp2(g.mkBuiltin("mapAttrs"), g.mkLam(kParam, g.mkLam(vParam, valExpr)), sClass)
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
	case "+":
		// Int constant folding: `a + b`
		if ld.Data.HasIntLit && rd.Data.HasIntLit {
			if sum, ok := addInt64Checked(ld.Data.IntLit, rd.Data.IntLit); ok {
				emit(id, g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", sum)}), "const-fold-int-add", "fold integer addition")
			}
		}
		// String constant folding: `"a" + "b"` -> `"ab"`
		if ld.Data.HasStringLit && rd.Data.HasStringLit {
			emit(id, g.Add(ENode{Op: OpString, Label: ld.Data.StringLit + rd.Data.StringLit}), "const-fold-str-concat", "fold string concatenation")
		}
		// String empty identity: `"" + s -> s`, `s + "" -> s` (guarded by IsStringExpr)
		if ld.Data.HasStringLit && ld.Data.StringLit == "" && rd.Data.IsStringExpr {
			emit(id, r, "str-empty-left", "simplify `\"\" + s` -> `s`")
		}
		if rd.Data.HasStringLit && rd.Data.StringLit == "" && ld.Data.IsStringExpr {
			emit(id, l, "str-empty-right", "simplify `s + \"\"` -> `s`")
		}
	case "-":
		if ld.Data.HasIntLit && rd.Data.HasIntLit {
			if diff, ok := subInt64Checked(ld.Data.IntLit, rd.Data.IntLit); ok {
				emit(id, g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", diff)}), "const-fold-int-sub", "fold integer subtraction")
			}
		}
	case "*":
		if ld.Data.HasIntLit && rd.Data.HasIntLit {
			if prod, ok := mulInt64Checked(ld.Data.IntLit, rd.Data.IntLit); ok {
				emit(id, g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", prod)}), "const-fold-int-mul", "fold integer multiplication")
			}
		}
	case "/":
		if ld.Data.HasIntLit && rd.Data.HasIntLit && rd.Data.IntLit != 0 && !(ld.Data.IntLit == math.MinInt64 && rd.Data.IntLit == -1) {
			quot := ld.Data.IntLit / rd.Data.IntLit
			emit(id, g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", quot)}), "const-fold-int-div", "fold integer division")
		}
	case "++":
		// xs ++ [] == xs, [] ++ xs == xs (only when operand is statically proven to be a list)
		if rd.Data.IsEmptyList && ld.Data.IsListExpr {
			emit(id, l, "concat-empty-right", "simplify `xs ++ [ ]` -> `xs`")
		}
		if ld.Data.IsEmptyList && rd.Data.IsListExpr {
			emit(id, r, "concat-empty-left", "simplify `[ ] ++ xs` -> `xs`")
		}
		// [ a b ] ++ [ c d ] == [ a b c d ]
		for _, ll := range g.nodesOfOp(l, OpList) {
			for _, rl := range g.nodesOfOp(r, OpList) {
				if len(ll.Children) > 0 && len(rl.Children) > 0 && len(ll.Children)+len(rl.Children) <= 64 {
					merged := make([]EClassID, 0, len(ll.Children)+len(rl.Children))
					merged = append(merged, ll.Children...)
					merged = append(merged, rl.Children...)
					emit(id, g.Add(ENode{Op: OpList, Children: merged}), "concat-list-const", "fold concatenation of static list literals")
				}
			}
		}
		// Flatten left/right nested ++ chains of length >= 3 into `builtins.concatLists [ a b c ... ]`!
		chain := g.collectConcatChain(id, 64)
		if len(chain) >= 3 {
			listNode := g.Add(ENode{Op: OpList, Children: chain})
			res := g.mkApp(g.mkBuiltin("concatLists"), listNode)
			emit(id, res, "concat-chain-flatten", fmt.Sprintf("flatten %d-way `++` chain into single `builtins.concatLists`", len(chain)))
		}
	case "//":
		if rd.Data.IsEmptyAttr && ld.Data.IsAttrExpr {
			emit(id, l, "update-empty-right", "simplify `a // { }` -> `a`")
		}
		if ld.Data.IsEmptyAttr && rd.Data.IsAttrExpr {
			emit(id, r, "update-empty-left", "simplify `{ } // a` -> `a`")
		}
	case "==", "!=", ">", "<", ">=", "<=":
		// Constant fold literal comparisons (int, string, bool)
		if ld.Data.HasIntLit && rd.Data.HasIntLit {
			emit(id, g.Add(ENode{Op: OpBool, Label: boolStr(cmpInt(n.Label, ld.Data.IntLit, rd.Data.IntLit))}), "const-fold-int-cmp", "fold integer comparison")
		} else if ld.Data.HasStringLit && rd.Data.HasStringLit {
			emit(id, g.Add(ENode{Op: OpBool, Label: boolStr(cmpStr(n.Label, ld.Data.StringLit, rd.Data.StringLit))}), "const-fold-str-cmp", "fold string comparison")
		} else if ld.Data.HasBoolLit && rd.Data.HasBoolLit && (n.Label == "==" || n.Label == "!=") {
			res := ld.Data.BoolLit == rd.Data.BoolLit
			if n.Label == "!=" {
				res = !res
			}
			emit(id, g.Add(ENode{Op: OpBool, Label: boolStr(res)}), "const-fold-bool-cmp", "fold boolean comparison")
		}
		// length (filter p xs) > 0  /  length (filter p xs) != 0  /  filter p xs != []  -> builtins.any p xs
		// length (filter p xs) == 0 /  filter p xs == []  -> !(builtins.any p xs)
		g.applyLengthFilterComparisonRules(id, n.Label, l, r, emit)
	case "->":
		if ld.Data.HasBoolLit {
			if ld.Data.BoolLit {
				if rd.Data.IsBoolExpr {
					emit(id, r, "implies-true-left", "simplify `true -> x` -> `x`")
				}
			} else {
				emit(id, g.Add(ENode{Op: OpBool, Label: "true"}), "implies-false-left", "simplify `false -> x` -> `true`")
			}
		}
	case "&&":
		if ld.Data.HasBoolLit {
			if ld.Data.BoolLit {
				if rd.Data.IsBoolExpr {
					emit(id, r, "and-true-left", "simplify `true && x` -> `x`")
				}
			} else {
				emit(id, l, "and-false-left", "simplify `false && x` -> `false`")
			}
		}
		if rd.Data.HasBoolLit && rd.Data.BoolLit && ld.Data.IsBoolExpr {
			emit(id, l, "and-true-right", "simplify `x && true` -> `x`")
		}
		if g.Find(l) == g.Find(r) && ld.Data.IsBoolExpr {
			emit(id, l, "and-idempotent", "simplify `x && x` -> `x`")
		}
	case "||":
		if ld.Data.HasBoolLit {
			if ld.Data.BoolLit {
				emit(id, l, "or-true-left", "simplify `true || x` -> `true`")
			} else if rd.Data.IsBoolExpr {
				emit(id, r, "or-false-left", "simplify `false || x` -> `x`")
			}
		}
		if rd.Data.HasBoolLit && !rd.Data.BoolLit && ld.Data.IsBoolExpr {
			emit(id, l, "or-false-right", "simplify `x || false` -> `x`")
		}
		if g.Find(l) == g.Find(r) && ld.Data.IsBoolExpr {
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
	// ONLY when p is a pure predicate (cannot throw on later elements that `any` short-circuits past).
	emitAny := func(filterArgs []EClassID, negated bool, desc string) {
		if !g.isPurePredicate(filterArgs[0]) {
			return
		}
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
		// (only when s is statically proven to be an attrset, since `42 == {}` returns false instead of throwing)
		for _, anArgs := range g.matchBuiltinAppClass(lenArgs[0], "attrNames", 1) {
			if rd.Data.HasIntLit && rd.Data.IntLit == 0 {
				if sEC := g.Class(anArgs[0]); sEC != nil && sEC.Data.IsAttrExpr {
					emptyAttr := g.Add(ENode{Op: OpAttr})
					if op == "==" || op == "<=" {
						emit(id, g.mkBin("==", anArgs[0], emptyAttr), "length-attrNames-empty", "replace `length (attrNames s) == 0` with `s == { }`")
					} else if op == ">" || op == "!=" {
						emit(id, g.mkBin("!=", anArgs[0], emptyAttr), "length-attrNames-nonempty", "replace `length (attrNames s) > 0` with `s != { }`")
					}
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

	// `attrNames s == []` -> `s == {}` (only when s is statically proven to be an attrset)
	for _, anArgs := range g.matchBuiltinAppClass(l, "attrNames", 1) {
		if rd.Data.IsEmptyList {
			if sEC := g.Class(anArgs[0]); sEC != nil && sEC.Data.IsAttrExpr {
				emptyAttr := g.Add(ENode{Op: OpAttr})
				if op == "==" {
					emit(id, g.mkBin("==", anArgs[0], emptyAttr), "attrNames-empty", "replace `attrNames s == [ ]` with `s == { }`")
				} else if op == "!=" {
					emit(id, g.mkBin("!=", anArgs[0], emptyAttr), "attrNames-nonempty", "replace `attrNames s != [ ]` with `s != { }`")
				}
			}
		}
	}
}

// --- 4. Unary & Conditional Simplifications ---

func (g *EGraph) applyUnaryRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 1 {
		return
	}
	sub := n.Children[0]
	if n.Label == "-" {
		if ec := g.Class(sub); ec != nil && ec.Data.HasIntLit && ec.Data.IntLit != math.MinInt64 {
			emit(id, g.Add(ENode{Op: OpInt, Label: fmt.Sprintf("%d", -ec.Data.IntLit)}), "const-fold-int-neg", "fold unary integer negation")
		}
		return
	}
	if n.Label != "!" {
		return
	}
	// !!x -> x (only when x is statically proven to be a boolean)
	for _, un := range g.nodesOfOp(sub, OpUnary) {
		if un.Label == "!" && len(un.Children) == 1 {
			if innerEC := g.Class(un.Children[0]); innerEC != nil && innerEC.Data.IsBoolExpr {
				emit(id, un.Children[0], "double-neg-elim", "simplify `!!x` -> `x`")
			}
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

func (g *EGraph) applySelectRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 1 {
		return
	}
	for _, an := range g.nodesOfOp(n.Children[0], OpAttr) {
		if len(an.Children) == 0 {
			continue
		}
		keys := strings.Split(an.Label, "\x00")
		for i, k := range keys {
			if k == n.Label && i < len(an.Children) {
				emit(id, an.Children[i], "select-attr-const", fmt.Sprintf("fold static attribute selection `.%s`", n.Label))
				break
			}
		}
	}
}

func (g *EGraph) applyHasAttrRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 1 {
		return
	}
	for _, an := range g.nodesOfOp(n.Children[0], OpAttr) {
		found := false
		if len(an.Children) > 0 {
			for _, k := range strings.Split(an.Label, "\x00") {
				if k == n.Label {
					found = true
					break
				}
			}
		}
		emit(id, g.Add(ENode{Op: OpBool, Label: boolStr(found)}), "hasAttr-attr-const", fmt.Sprintf("fold static `? %s` check on attrset literal", n.Label))
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func addInt64Checked(a, b int64) (int64, bool) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, false
	}
	return a + b, true
}

func subInt64Checked(a, b int64) (int64, bool) {
	if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
		return 0, false
	}
	return a - b, true
}

func mulInt64Checked(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a == math.MinInt64 && b == -1 || b == math.MinInt64 && a == -1 {
		return 0, false
	}
	res := a * b
	if res/b != a {
		return 0, false
	}
	return res, true
}

func cmpInt(op string, a, b int64) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}

func cmpStr(op string, a, b string) bool {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return false
}

func (g *EGraph) applyIfRules(id EClassID, n ENode, emit func(EClassID, EClassID, string, string)) {
	if len(n.Children) != 3 {
		return
	}
	c, t, e := n.Children[0], n.Children[1], n.Children[2]
	cd := g.Class(c)
	if cd != nil && cd.Data.HasBoolLit {
		if cd.Data.BoolLit {
			emit(id, t, "if-true", "fold `if true then t else e` -> `t`")
		} else {
			emit(id, e, "if-false", "fold `if false then t else e` -> `e`")
		}
	}
	// if c then x else x -> x ONLY when c is proven pure AND boolean (never drop throw/non-bool!).
	if g.Find(t) == g.Find(e) && cd != nil && cd.Data.IsBoolExpr && cd.Data.IsPure {
		emit(id, t, "if-same-branch", "simplify `if c then x else x` -> `x`")
	}
	// if c then true else false -> c ONLY when c is statically proven to be a boolean.
	// if c then false else true -> !c (always sound because `!c` enforces boolean type & forces c).
	if td, ed := g.Class(t), g.Class(e); td != nil && ed != nil && td.Data.HasBoolLit && ed.Data.HasBoolLit {
		if td.Data.BoolLit && !ed.Data.BoolLit {
			if cd != nil && cd.Data.IsBoolExpr {
				emit(id, c, "if-bool-id", "simplify `if c then true else false` -> `c`")
			}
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
	overflow := false
	visited := make(map[EClassID]bool)
	var walk func(c EClassID, depth int)
	walk = func(c EClassID, depth int) {
		if overflow {
			return
		}
		if len(out) > maxLen || depth > maxLen {
			overflow = true
			return
		}
		c = g.Find(c)
		if visited[c] {
			overflow = true
			return
		}
		ec := g.Class(c)
		if ec == nil {
			overflow = true
			return
		}
		visited[c] = true
		defer delete(visited, c)
		for _, n := range ec.Nodes {
			if n.Op == OpBin && n.Label == "++" && len(n.Children) == 2 {
				walk(n.Children[0], depth+1)
				walk(n.Children[1], depth+1)
				return
			}
		}
		out = append(out, c)
		if len(out) > maxLen {
			overflow = true
		}
	}
	walk(id, 0)
	if overflow || len(out) > maxLen {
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
