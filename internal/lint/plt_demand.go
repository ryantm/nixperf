package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Usage cardinality lattice from Demand Analysis (Sergey, Peyton Jones, Vytiniotis, POPL 2014):
//
//	cardZero (0) < cardOne (1) < cardMany (ω)
type usageCard uint8

const (
	cardZero usageCard = iota
	cardOne
	cardMany
)

func addCard(a, b usageCard) usageCard {
	if a == cardZero {
		return b
	}
	if b == cardZero {
		return a
	}
	return cardMany
}

func joinCard(a, b usageCard) usageCard {
	if a > b {
		return a
	}
	return b
}

func scaleOmega(c usageCard) usageCard {
	if c == cardZero {
		return cardZero
	}
	return cardMany
}

// computeUsageCard computes the exact demand/usage cardinality of targetName inside expr,
// respecting lexical shadowing and scaling uses inside lambdas to ω (cardMany).
func computeUsageCard(expr nixparse.Expr, targetName string) usageCard {
	if expr == nil {
		return cardZero
	}
	switch n := expr.(type) {
	case *nixparse.Ident:
		if n.Name == targetName {
			return cardOne
		}
		return cardZero
	case *nixparse.ParenExpr:
		return computeUsageCard(n.Expr, targetName)
	case *nixparse.UnaryExpr:
		return computeUsageCard(n.Expr, targetName)
	case *nixparse.BinaryExpr:
		return addCard(computeUsageCard(n.Left, targetName), computeUsageCard(n.Right, targetName))
	case *nixparse.AppExpr:
		return addCard(computeUsageCard(n.Fn, targetName), computeUsageCard(n.Arg, targetName))
	case *nixparse.IfExpr:
		c := computeUsageCard(n.Cond, targetName)
		branches := joinCard(computeUsageCard(n.Then, targetName), computeUsageCard(n.Else, targetName))
		return addCard(c, branches)
	case *nixparse.AssertExpr:
		return addCard(computeUsageCard(n.Cond, targetName), computeUsageCard(n.Body, targetName))
	case *nixparse.WithExpr:
		return addCard(computeUsageCard(n.Namespace, targetName), computeUsageCard(n.Body, targetName))
	case *nixparse.SelectExpr:
		c := computeUsageCard(n.Target, targetName)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				c = addCard(c, computeUsageCard(seg.Dynamic, targetName))
			}
		}
		if n.Default != nil {
			c = addCard(c, computeUsageCard(n.Default, targetName))
		}
		return c
	case *nixparse.HasAttrExpr:
		c := computeUsageCard(n.Target, targetName)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				c = addCard(c, computeUsageCard(seg.Dynamic, targetName))
			}
		}
		return c
	case *nixparse.ListExpr:
		c := cardZero
		for _, el := range n.Elems {
			c = addCard(c, computeUsageCard(el, targetName))
		}
		return c
	case *nixparse.StringExpr:
		c := cardZero
		for _, part := range n.Parts {
			if part.IsExpr {
				c = addCard(c, computeUsageCard(part.Expr, targetName))
			}
		}
		return c
	case *nixparse.PathExpr:
		c := cardZero
		for _, part := range n.Parts {
			if part.IsExpr {
				c = addCard(c, computeUsageCard(part.Expr, targetName))
			}
		}
		return c
	case *nixparse.LambdaExpr:
		// Check defaults before shadowing, then check body under ω scaling.
		c := cardZero
		shadowed := n.Param == targetName
		for _, fm := range n.Formals {
			if fm.Name == targetName {
				shadowed = true
			}
		}
		if !shadowed {
			for _, fm := range n.Formals {
				if fm.Default != nil {
					c = addCard(c, scaleOmega(computeUsageCard(fm.Default, targetName)))
				}
			}
			c = addCard(c, scaleOmega(computeUsageCard(n.Body, targetName)))
		}
		return c
	case *nixparse.LetExpr:
		sc := make(map[string]bool)
		addBindingNames(n.Bindings, sc)
		if sc[targetName] {
			return cardZero
		}
		c := cardZero
		for _, b := range n.Bindings {
			c = addCard(c, computeBindingUsageCard(b, targetName))
		}
		return addCard(c, computeUsageCard(n.Body, targetName))
	case *nixparse.AttrSetExpr:
		if n.Rec || n.Legacy {
			sc := make(map[string]bool)
			addBindingNames(n.Bindings, sc)
			if sc[targetName] {
				return cardZero
			}
		}
		c := cardZero
		for _, b := range n.Bindings {
			c = addCard(c, computeBindingUsageCard(b, targetName))
		}
		return c
	}
	return cardZero
}

func computeBindingUsageCard(b nixparse.Binding, targetName string) usageCard {
	c := cardZero
	switch nb := b.(type) {
	case *nixparse.AttrBinding:
		for _, seg := range nb.Path {
			if seg.IsDynamic {
				c = addCard(c, computeUsageCard(seg.Dynamic, targetName))
			}
		}
		c = addCard(c, computeUsageCard(nb.Value, targetName))
	case *nixparse.InheritBinding:
		if nb.From != nil {
			c = addCard(c, computeUsageCard(nb.From, targetName))
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					c = addCard(c, computeUsageCard(seg.Dynamic, targetName))
				}
			}
		} else {
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == targetName {
					c = addCard(c, cardOne)
				}
			}
		}
	}
	return c
}

type producerKind struct {
	kind string // "map", "filter", "attrNames", "filterAttrs", "unique", "reverseList"
	args []nixparse.Expr
	span nixparse.Span
}

func classifyProducerExpr(e nixparse.Expr) (producerKind, bool) {
	if _, args, ok := matchCall(e, "map"); ok && len(args) == 2 {
		return producerKind{kind: "map", args: args, span: e.GetSpan()}, true
	}
	if _, args, ok := matchCall(e, "filter"); ok && len(args) == 2 {
		return producerKind{kind: "filter", args: args, span: e.GetSpan()}, true
	}
	if _, args, ok := matchCall(e, "attrNames"); ok && len(args) == 1 {
		return producerKind{kind: "attrNames", args: args, span: e.GetSpan()}, true
	}
	if _, args, ok := matchCall(e, "filterAttrs"); ok && len(args) == 2 {
		return producerKind{kind: "filterAttrs", args: args, span: e.GetSpan()}, true
	}
	if _, args, ok := matchCall(e, "unique"); ok && len(args) == 1 {
		return producerKind{kind: "unique", args: args, span: e.GetSpan()}, true
	}
	if _, args, ok := matchCall(e, "reverseList"); ok && len(args) == 1 {
		return producerKind{kind: "reverseList", args: args, span: e.GetSpan()}, true
	}
	return producerKind{}, false
}

// PERF234: Cross-`let` Shortcut Deforestation (Demand Cardinality == 1 producer -> fusable consumer).
func (a *analyzer) checkLetDeforestation(le *nixparse.LetExpr) {
	if a.hasOverlappingFix(le.Span) || len(le.Bindings) == 0 {
		return
	}
	// Map binding names to their producer expressions if non-recursive and single-key.
	producers := make(map[string]producerKind)
	allBindingNames := make(map[string]bool)
	addBindingNames(le.Bindings, allBindingNames)

	for _, b := range le.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		name := ab.Path[0].Static
		if name == "_" {
			continue
		}
		pk, ok := classifyProducerExpr(ab.Value)
		if !ok {
			continue
		}
		// Must not be self-recursive, and must not be referenced by any other binding in the same `let`.
		if usesIdent(ab.Value, name) {
			continue
		}
		usedInSibling := false
		for _, ob := range le.Bindings {
			if ob == b {
				continue
			}
			if computeBindingUsageCard(ob, name) != cardZero {
				usedInSibling = true
				break
			}
		}
		if usedInSibling {
			continue
		}
		// Must have exact demand cardinality 1 in `le.Body` (one-shot linear use, never inside a lambda!).
		if computeUsageCard(le.Body, name) != cardOne {
			continue
		}
		producers[name] = pk
	}
	if len(producers) == 0 {
		return
	}

	isSingleBindingLet := len(le.Bindings) == 1

	// Check direct top-level fusable consumers in `le.Body` (and binary comparisons on `le.Body`).
	body := nixparse.UnwrapParen(le.Body)

	emitFusion := func(name string, pk producerKind, consumerDesc, fusedExpr string, canAutoFix bool) {
		var fix *Fix
		suggestion := fmt.Sprintf("Fuse directly without the intermediate `%s` binding: `%s`.", name, fusedExpr)
		if canAutoFix && isSingleBindingLet {
			repl := a.maybeWrapExpr(fusedExpr)
			suggestion = fmt.Sprintf("Replace the single-use `let` pipeline with `%s`.", repl)
			fix = &Fix{
				Title: fmt.Sprintf("Deforest single-use `let %s = %s ...` into `%s`", name, pk.kind, consumerDesc),
				Safe:  true,
				Edits: []TextEdit{{Start: le.Span.Start, End: le.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF234", le.Span,
			fmt.Sprintf("Single-use `let %s = %s ...` allocates an intermediate collection consumed once by `%s` (cross-`let` deforestation opportunity).", name, pk.kind, consumerDesc),
			suggestion, fix)
	}

	// Case 1: AppExpr consumer in `le.Body`
	if app, ok := body.(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(app)
		fnName, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return
		}
		sh := shortFnName(fnName)
		switch {
		// `let v = map f xs; in concatLists v` -> `builtins.concatMap f xs`
		case sh == "concatLists" && len(args) == 1 && isBuiltinOrLib(fnName, "concatLists"):
			if id, ok := nixparse.UnwrapParen(args[0]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok && pk.kind == "map" {
					fused := fmt.Sprintf("builtins.concatMap %s %s", formatAsArg(a.file, pk.args[0]), formatAsArg(a.file, pk.args[1]))
					emitFusion(id.Name, pk, "concatLists", fused, true)
					return
				}
			}
		// `let ks = attrNames s; in elem k ks` -> `builtins.hasAttr k s`
		case sh == "elem" && len(args) == 2 && isBuiltinOrLib(fnName, "elem"):
			if id, ok := nixparse.UnwrapParen(args[1]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok {
					switch pk.kind {
					case "attrNames":
						if !usesIdent(args[0], id.Name) {
							fused := fmt.Sprintf("builtins.hasAttr %s %s", formatAsArg(a.file, args[0]), formatAsArg(a.file, pk.args[0]))
							emitFusion(id.Name, pk, "elem", fused, true)
							return
						}
					case "reverseList":
						if !usesIdent(args[0], id.Name) {
							fused := fmt.Sprintf("builtins.elem %s %s", formatAsArg(a.file, args[0]), formatAsArg(a.file, pk.args[0]))
							emitFusion(id.Name, pk, "elem", fused, true)
							return
						}
					case "map":
						emitFusion(id.Name, pk, "elem", fmt.Sprintf("builtins.any (x: (%s) x == %s) %s",
							strings.TrimSpace(a.file.Slice(pk.args[0].GetSpan())), formatAsEqOperand(a.file, args[0]), formatAsArg(a.file, pk.args[1])), false)
						return
					}
				}
			}
		// `let v = filter p xs; in filter q v` or `let v = unique xs; in filter p v`
		case sh == "filter" && len(args) == 2 && isBuiltinOrLib(fnName, "filter"):
			if id, ok := nixparse.UnwrapParen(args[1]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok {
					switch pk.kind {
					case "unique":
						if !usesIdent(args[0], id.Name) {
							fused := fmt.Sprintf("lib.unique (builtins.filter %s %s)", formatAsArg(a.file, args[0]), formatAsArg(a.file, pk.args[0]))
							emitFusion(id.Name, pk, "filter", fused, a.inScope("lib"))
							return
						}
					case "filter":
						emitFusion(id.Name, pk, "filter", fmt.Sprintf("builtins.filter (x: (%s) x && (%s) x) %s",
							strings.TrimSpace(a.file.Slice(pk.args[0].GetSpan())), strings.TrimSpace(a.file.Slice(args[0].GetSpan())), formatAsArg(a.file, pk.args[1])), false)
						return
					}
				}
			}
		// `let v = reverseList xs; in length v` -> `builtins.length xs`, `let v = map f xs; in length v` -> `builtins.length xs`
		case sh == "length" && len(args) == 1 && isBuiltinOrLib(fnName, "length"):
			if id, ok := nixparse.UnwrapParen(args[0]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok && (pk.kind == "map" || pk.kind == "reverseList") {
					target := pk.args[len(pk.args)-1]
					fused := fmt.Sprintf("builtins.length %s", formatAsArg(a.file, target))
					emitFusion(id.Name, pk, "length", fused, true)
					return
				}
			}
		// `let v = map f xs; in any/all p v` or `let v = reverseList xs; in any/all p v`
		case (sh == "any" || sh == "all") && len(args) == 2 && isBuiltinOrLib(fnName, sh):
			if id, ok := nixparse.UnwrapParen(args[1]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok {
					switch pk.kind {
					case "reverseList":
						if !usesIdent(args[0], id.Name) {
							fused := fmt.Sprintf("builtins.%s %s %s", sh, formatAsArg(a.file, args[0]), formatAsArg(a.file, pk.args[0]))
							emitFusion(id.Name, pk, sh, fused, true)
							return
						}
					case "map":
						emitFusion(id.Name, pk, sh, fmt.Sprintf("builtins.%s (x: (%s) ((%s) x)) %s",
							sh, strings.TrimSpace(a.file.Slice(args[0].GetSpan())), strings.TrimSpace(a.file.Slice(pk.args[0].GetSpan())), formatAsArg(a.file, pk.args[1])), false)
						return
					}
				}
			}
		// `let v = filterAttrs p s; in attrNames v` / `attrValues v`
		case (sh == "attrNames" || sh == "attrValues") && len(args) == 1 && isBuiltinOrLib(fnName, sh):
			if id, ok := nixparse.UnwrapParen(args[0]).(*nixparse.Ident); ok {
				if pk, ok := producers[id.Name]; ok && pk.kind == "filterAttrs" {
					emitFusion(id.Name, pk, sh, fmt.Sprintf("filter `builtins.attrNames %s` directly without rebuilding an intermediate attrset via `filterAttrs`", formatAsArg(a.file, pk.args[1])), false)
					return
				}
			}
		}
	}

	// Case 2: `let v = filter p xs; in v == [ ]` / `v != [ ]` -> `!(builtins.any p xs)` / `builtins.any p xs`
	if bin, ok := body.(*nixparse.BinaryExpr); ok && (bin.Op == nixparse.TokEq || bin.Op == nixparse.TokNeq) {
		checkCmp := func(varSide, emptySide nixparse.Expr) bool {
			if !isEmptyList(emptySide) {
				return false
			}
			id, ok := nixparse.UnwrapParen(varSide).(*nixparse.Ident)
			if !ok {
				return false
			}
			pk, ok := producers[id.Name]
			if !ok {
				return false
			}
			if pk.kind == "filter" {
				anyCall := fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, pk.args[0]), formatAsArg(a.file, pk.args[1]))
				fused := anyCall
				if bin.Op == nixparse.TokEq {
					fused = "!(" + anyCall + ")"
				}
				emitFusion(id.Name, pk, "emptiness check", fused, true)
				return true
			}
			if pk.kind == "map" || pk.kind == "reverseList" || pk.kind == "unique" {
				opStr := "=="
				if bin.Op == nixparse.TokNeq {
					opStr = "!="
				}
				target := pk.args[len(pk.args)-1]
				fused := fmt.Sprintf("%s %s [ ]", formatAsEqOperand(a.file, target), opStr)
				emitFusion(id.Name, pk, "emptiness check", fused, true)
				return true
			}
			return false
		}
		if checkCmp(bin.Left, bin.Right) || checkCmp(bin.Right, bin.Left) {
			return
		}
	}
}

func isHeavySpaceLeakBinding(e nixparse.Expr) (string, bool) {
	u := nixparse.UnwrapParen(e)
	app, ok := u.(*nixparse.AppExpr)
	if !ok {
		return "", false
	}
	fn, args := nixparse.FlattenApp(app)
	fnName, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) == 0 {
		return "", false
	}
	sh := shortFnName(fnName)
	switch sh {
	case "fromJSON", "fromTOML", "importJSON", "importTOML", "readFile", "readDir", "listFilesRecursive":
		if strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") || sh == "importJSON" || sh == "importTOML" {
			return fnName, true
		}
	case "import":
		if len(args) >= 2 {
			u0 := nixparse.UnwrapParen(args[0])
			if sp, ok := u0.(*nixparse.SearchPath); ok && strings.HasPrefix(sp.Raw, "<nixpkgs") {
				return "import " + sp.Raw, true
			}
			if p, ok := nixparse.StaticCallPath(u0); ok && (p == "nixpkgs" || strings.HasSuffix(p, ".nixpkgs")) {
				return "import " + p, true
			}
		}
	}
	return "", false
}

// collectEscapingLambdas returns lambdas that escape directly as the result of a `let` body
// (direct lambda, identifier referring to a `let`-bound lambda, or plain attrset of lambdas/`inherit`s).
func collectEscapingLambdas(e nixparse.Expr, bindingExpr map[string]nixparse.Expr) []*nixparse.LambdaExpr {
	resolve := func(x nixparse.Expr) *nixparse.LambdaExpr {
		u := nixparse.UnwrapParen(x)
		if lam, ok := u.(*nixparse.LambdaExpr); ok {
			return lam
		}
		if id, ok := u.(*nixparse.Ident); ok {
			if rhs, ok := bindingExpr[id.Name]; ok {
				if lam, ok := nixparse.UnwrapParen(rhs).(*nixparse.LambdaExpr); ok {
					return lam
				}
			}
		}
		return nil
	}
	if lam := resolve(e); lam != nil {
		return []*nixparse.LambdaExpr{lam}
	}
	if as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr); ok && !as.Rec && !as.Legacy && len(as.Bindings) <= 16 {
		var lams []*nixparse.LambdaExpr
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if lam := resolve(nb.Value); lam != nil {
					lams = append(lams, lam)
				}
			case *nixparse.InheritBinding:
				if nb.From == nil {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic {
							if rhs, ok := bindingExpr[seg.Static]; ok {
								if lam, ok := nixparse.UnwrapParen(rhs).(*nixparse.LambdaExpr); ok {
									lams = append(lams, lam)
								}
							}
						}
					}
				}
			}
		}
		return lams
	}
	return nil
}

// PERF235: Safe-for-Space Closure `Env` Retention Leak (Shao & Appel, LFP 1994).
// In Nix, every closure captures a pointer to its entire enclosing `let` `Env` frame.
// If a `let` binds a heavy parsed/I/O value (e.g. `fromJSON`, `readFile`, `import nixpkgs`)
// alongside an escaping lambda that does NOT transitively reference that heavy binding,
// the closure pins the heavy value in Boehm GC memory for its entire lifetime.
func (a *analyzer) checkClosureEnvSpaceLeak(le *nixparse.LetExpr) {
	if len(le.Bindings) < 2 {
		return
	}

	// Build binding dependency graph inside this `let`.
	bindingExpr := make(map[string]nixparse.Expr)
	heavyBindings := make(map[string]string)
	for _, b := range le.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		name := ab.Path[0].Static
		bindingExpr[name] = ab.Value
		if desc, ok := isHeavySpaceLeakBinding(ab.Value); ok {
			heavyBindings[name] = desc
		}
	}
	if len(heavyBindings) == 0 {
		return
	}
	escaping := collectEscapingLambdas(le.Body, bindingExpr)
	if len(escaping) == 0 {
		return
	}

	// Compute transitive closure of `let` bindings reachable from the escaping lambdas.
	reachable := make(map[string]bool)
	var queue []string
	for _, lam := range escaping {
		for fv := range freeVars(lam) {
			if _, inLet := bindingExpr[fv]; inLet && !reachable[fv] {
				reachable[fv] = true
				queue = append(queue, fv)
			}
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for fv := range freeVars(bindingExpr[cur]) {
			if _, inLet := bindingExpr[fv]; inLet && !reachable[fv] {
				reachable[fv] = true
				queue = append(queue, fv)
			}
		}
	}

	// Report heavy bindings that are NOT reachable from the escaping closures,
	// yet ARE still captured in the same `let` `Env` frame (and only when at least one escaping lambda is returned).
	for name, desc := range heavyBindings {
		if reachable[name] {
			continue
		}
		// Only flag if the heavy binding isn't completely unreferenced (or even if used by another sibling not in the closure,
		// e.g. `let raw = fromJSON ...; small = raw.version; in x: x + small` -> `raw` IS reachable via `small`!
		// Wait: if `small = raw.version`, `small` is a thunk referencing `raw`, so `raw` IS in `reachable` —
		// UNLESS `small` is only evaluated lazily and retains `raw` too! Here we flag heavy sibling bindings
		// NOT referenced at all by the escaping closure, where the closure needlessly pins `name` in its `Env` frame.)
		a.emit("PERF235", le.Span,
			fmt.Sprintf("Escaping closure in `let` captures the enclosing `Env` frame containing heavy sibling binding `%s` (`%s`), pinning it in Boehm GC memory even though the closure never references `%s`.", name, desc, name),
			fmt.Sprintf("Move `%s` into a narrower inner `let` or build the escaping function outside the scope of `%s` so its `Env` frame does not retain it.", name, name),
			nil)
		return
	}
}
