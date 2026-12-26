package lint

// List & collection lint rules: maps, filters, folds, indexing, slicing, quantifiers, and list set ops.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF036 & PERF037: `any`/`all` patterns.
func (a *analyzer) checkAnyAllPatterns(app *nixparse.AppExpr, fnShort string, predArg, listArg nixparse.Expr) {
	// PERF036: `any (x: x == target) xs` -> `builtins.elem target xs` (or `builtins.hasAttr` on `attrNames`).
	// (`all (x: x != target) xs` is handled separately by PERF134 to avoid duplicate diagnostics.)
	if fnShort == "any" {
		if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
			if b, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr); ok && b.Op == nixparse.TokEq {
				var target nixparse.Expr
				if isIdentNamed(b.Left, lam.Param) && !usesIdent(b.Right, lam.Param) {
					target = b.Right
				} else if isIdentNamed(b.Right, lam.Param) && !usesIdent(b.Left, lam.Param) {
					target = b.Left
				}
				if target != nil {
					// Fuse directly to `builtins.hasAttr target s` when listArg is `attrNames s`!
					if _, anArgs, ok := matchCall(listArg, "attrNames"); ok && len(anArgs) == 1 {
						repl := a.maybeWrapExpr(fmt.Sprintf("builtins.hasAttr %s %s",
							formatAsArg(a.file, target), formatAsArg(a.file, anArgs[0])))
						a.emit("PERF036", app.Span,
							"`any (k: k == target) (attrNames s)` allocates all keys and scans linearly instead of O(log n) `builtins.hasAttr`.",
							fmt.Sprintf("Replace with `%s`.", repl),
							&Fix{
								Title: "Replace `any (k: k == target) (attrNames s)` with `builtins.hasAttr`",
								Safe:  true,
								Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
							})
						return
					}
					repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elem %s %s",
						formatAsArg(a.file, target), formatAsArg(a.file, listArg)))
					a.emit("PERF036", app.Span,
						"`any (x: x == target)` invokes a Nix lambda on every element instead of native C++ `builtins.elem`.",
						fmt.Sprintf("Replace with `%s`.", repl),
						&Fix{
							Title: "Replace `any (x: x == target)` with `builtins.elem`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						})
					return
				}
			}
		}
	}

	// PERF037: `any pred (map f xs)` / `all pred (map f xs)`
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mapFn, innerList := mapArgs[0], mapArgs[1]
	// Case A: `any (x: x) (map f xs)` or `any id (map f xs)` -> `builtins.any f xs`
	isIdentity := false
	if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		if isIdentNamed(lam.Body, lam.Param) {
			isIdentity = true
		}
	} else if p, ok := nixparse.StaticCallPath(predArg); ok && (p == "id" || p == "lib.id") {
		isIdentity = true
	}
	if isIdentity {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s %s %s",
			fnShort, formatAsArg(a.file, mapFn), formatAsArg(a.file, innerList)))
		a.emit("PERF037", app.Span,
			fmt.Sprintf("`%s (x: x) (map f xs)` allocates an intermediate boolean list before scanning.", fnShort),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Fuse `%s (x: x) (map ...)` into `builtins.%s`", fnShort, fnShort),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	// Case B: `any pred (map (x: body) xs)` where pred is a static callable path
	if _, ok := nixparse.StaticCallPath(predArg); ok {
		if lam, ok := nixparse.UnwrapParen(mapFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && !usesIdent(predArg, lam.Param) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s (%s: %s %s) %s",
				fnShort, lam.Param, formatAsArg(a.file, predArg), formatAsArg(a.file, lam.Body), formatAsArg(a.file, innerList)))
			a.emit("PERF037", app.Span,
				fmt.Sprintf("`%s pred (map ...)` allocates an entire mapped list instead of fusing into short-circuiting `builtins.%s`.", fnShort, fnShort),
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Fuse `%s` over `map`", fnShort),
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

// PERF038: long chained list concat `a ++ b ++ c ++ d ++ e ++ f ++ g` (6+ `++` ops).
func (a *analyzer) checkChainedListConcat(b *nixparse.BinaryExpr) bool {
	// Only inspect outermost `++` node of a chain.
	if p, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && p.Op == nixparse.TokConcat {
		return false
	}
	var parts []nixparse.Expr
	var collect func(e nixparse.Expr)
	collect = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		if bb, ok := nixparse.UnwrapParen(e).(*nixparse.BinaryExpr); ok && bb.Op == nixparse.TokConcat {
			collect(bb.Left)
			collect(bb.Right)
			return
		}
		parts = append(parts, e)
	}
	collect(b)
	// 6+ `++` operators means >= 7 operands.
	if len(parts) < 7 {
		return false
	}
	elems := make([]string, len(parts))
	for i, p := range parts {
		elems[i] = formatAsSelectTarget(a.file, p)
	}
	repl := a.maybeWrapExpr("builtins.concatLists [ " + strings.Join(elems, " ") + " ]")
	var fix *Fix
	if !spanHasNixComment(a.file, b.Span) {
		fix = &Fix{
			Title: "Replace long `++` chain with `builtins.concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF038", b.Span,
		fmt.Sprintf("Chained list concatenation (%d `++` ops) allocates and copies intermediate arrays repeatedly.", len(parts)-1),
		"Replace with `builtins.concatLists [ ... ]` to allocate the combined list once.",
		fix)
	return true
}

// PERF040: `map f (range a b)` -> `builtins.genList`
func (a *analyzer) checkMapOfRange(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	_, rArgs, ok := matchCall(listArg, "range")
	if !ok || len(rArgs) != 2 {
		return
	}
	startExpr, endExpr := rArgs[0], rArgs[1]
	// Safe auto-fix for `map f (range 0 (n - 1))` where n is provably >= 0 (positive int lit or `length ...`)
	if isIntLitValue(startExpr, "0") {
		if sub, ok := nixparse.UnwrapParen(endExpr).(*nixparse.BinaryExpr); ok && sub.Op == nixparse.TokMinus && isIntLitValue(sub.Right, "1") {
			nExpr := sub.Left
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList %s %s",
				formatAsArg(a.file, fnArg), formatAsArg(a.file, nExpr)))
			var fix *Fix
			if _, isInt := nixparse.UnwrapParen(nExpr).(*nixparse.IntLit); isInt {
				fix = &Fix{
					Title: "Replace `map f (range 0 (n - 1))` with `builtins.genList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			} else if _, lArgs, ok := matchCall(nExpr, "length"); ok && len(lArgs) == 1 {
				fix = &Fix{
					Title: "Replace `map f (range 0 (length xs - 1))` with `builtins.genList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF040", app.Span,
				"`map f (range 0 (n - 1))` allocates an intermediate integer list before mapping.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
		// Also safe for `map f (range 0 K)` where K is a non-negative integer literal -> `builtins.genList f (K + 1)`
		if lit, ok := nixparse.UnwrapParen(endExpr).(*nixparse.IntLit); ok {
			var v int
			if _, err := fmt.Sscanf(lit.Raw, "%d", &v); err == nil && v >= 0 {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList %s %d", formatAsArg(a.file, fnArg), v+1))
				a.emit("PERF040", app.Span,
					"`map f (range 0 k)` allocates an intermediate integer list before mapping.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace `map f (range 0 k)` with `builtins.genList`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}
	a.emit("PERF040", app.Span,
		"`map f (range a b)` allocates an intermediate integer list via `genList` before mapping.",
		"Use `builtins.genList (i: f (a + i)) (b - a + 1)` (when `b >= a`) to allocate a single list.",
		nil)
}

// PERF041: `head (reverseList xs)` / `elemAt (reverseList xs) 0` -> `builtins.elemAt xs (builtins.length xs - 1)` or `lib.last xs`
func (a *analyzer) checkHeadOfReverseList(app *nixparse.AppExpr, arg nixparse.Expr, isElemAt bool) {
	_, revArgs, ok := a.matchCall(arg, "reverseList")
	if !ok || len(revArgs) != 1 {
		return
	}
	xsExpr := revArgs[0]
	var repl string
	if _, isSimple := nixparse.StaticCallPath(xsExpr); isSimple {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s (builtins.length %s - 1)",
			formatAsArg(a.file, xsExpr), formatAsArg(a.file, xsExpr)))
	} else if a.inScope("lib") && !a.isCallShadowed("lib.last") {
		repl = a.maybeWrapExpr("lib.last " + formatAsArg(a.file, xsExpr))
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("let __xs = %s; in builtins.elemAt __xs (builtins.length __xs - 1)",
			a.file.Slice(xsExpr.GetSpan())))
	}
	form := "head (reverseList xs)"
	if isElemAt {
		form = "elemAt (reverseList xs) 0"
	}
	a.emit("PERF041", app.Span,
		fmt.Sprintf("`%s` allocates a full O(n) reversed list just to read the last element.", form),
		fmt.Sprintf("Replace with O(1) `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s` with O(1) last-element lookup", form),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF043: `filter p (filter q xs)` -> fused `builtins.filter (x: q x && p x) xs`
func (a *analyzer) checkFilterOfFilter(app *nixparse.AppExpr, outerPred, listArg nixparse.Expr) {
	// Skip inner `filter` when parent is an outer `filter` (outermost fuses the chain).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "filter"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	// Skip when directly compared to [] (handled by PERF006).
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		if (pBin.Op == nixparse.TokEq || pBin.Op == nixparse.TokNeq) &&
			(isEmptyList(pBin.Left) || isEmptyList(pBin.Right)) {
			return
		}
	}
	_, innerArgs, ok := a.matchCall(listArg, "filter")
	if !ok || len(innerArgs) != 2 {
		return
	}
	innerPred, xsExpr := innerArgs[0], innerArgs[1]
	fv := freeVars(outerPred)
	for k := range freeVars(innerPred) {
		fv[k] = true
	}
	p := freshParam("x", fv)

	applyPred := func(pred nixparse.Expr) string {
		if lam, ok := nixparse.UnwrapParen(pred).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param == p {
			return "(" + a.file.Slice(lam.Body.GetSpan()) + ")"
		}
		return fmt.Sprintf("(%s %s)", formatAsArg(a.file, pred), p)
	}

	// If both are lambdas sharing the exact same parameter name, reuse it for cleaner output.
	l1, ok1 := nixparse.UnwrapParen(innerPred).(*nixparse.LambdaExpr)
	l2, ok2 := nixparse.UnwrapParen(outerPred).(*nixparse.LambdaExpr)
	var condStr string
	if ok1 && ok2 && !l1.HasFormals && !l2.HasFormals && l1.Param != "" && l1.Param == l2.Param {
		p = l1.Param
		condStr = fmt.Sprintf("(%s) && (%s)", a.file.Slice(l1.Body.GetSpan()), a.file.Slice(l2.Body.GetSpan()))
	} else {
		condStr = fmt.Sprintf("%s && %s", applyPred(innerPred), applyPred(outerPred))
	}

	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s", p, condStr, formatAsArg(a.file, xsExpr)))
	// Empirical dual-evaluator audit (Nix 2.35 & iets 0.4.1): fusing two named predicates
	// (`filter p (filter q xs)` -> `filter (x: q x && p x) xs`) introduces an extra wrapper
	// closure call per element (+33% calls, +9-14% Nix time, +28% iets time). Only mark the
	// auto-fix Safe when at least one predicate is an inline lambda whose parameter is reused.
	safeFix := ok1 || ok2
	a.emit("PERF043", app.Span,
		"Nested `filter p (filter q xs)` allocates an intermediate filtered list.",
		fmt.Sprintf("Fuse into single-pass `%s`.", repl),
		&Fix{
			Title: "Fuse nested `filter` calls into a single `builtins.filter`",
			Safe:  safeFix,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF134: `builtins.all (x: x != val) xs` -> `!(builtins.elem val xs)` (or `!(builtins.hasAttr val s)` on `attrNames`).
// (`builtins.any (x: x == val) xs` is handled by PERF036.)
func (a *analyzer) checkAnyEqOrAllNeqOverElem(app *nixparse.AppExpr, kind string, predArg, listArg nixparse.Expr) {
	if kind != "all" {
		return
	}
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	bin, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr)
	if !ok || bin.Op != nixparse.TokNeq {
		return
	}
	var valExpr nixparse.Expr
	if isIdentNamed(bin.Left, lam.Param) && !usesIdent(bin.Right, lam.Param) {
		valExpr = bin.Right
	} else if isIdentNamed(bin.Right, lam.Param) && !usesIdent(bin.Left, lam.Param) {
		valExpr = bin.Left
	} else {
		return
	}
	if _, anArgs, ok := matchCall(listArg, "attrNames"); ok && len(anArgs) == 1 {
		repl := fmt.Sprintf("!(builtins.hasAttr %s %s)",
			formatAsArg(a.file, valExpr), formatAsArg(a.file, anArgs[0]))
		a.emit("PERF134", app.Span,
			"`all (k: k != val) (attrNames s)` allocates all keys and scans linearly instead of O(log n) `builtins.hasAttr`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `all (k: k != val) (attrNames s)` with `!(builtins.hasAttr ...)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	elemCall := fmt.Sprintf("builtins.elem %s %s", formatAsArg(a.file, valExpr), formatAsArg(a.file, listArg))
	repl := "!(" + elemCall + ")"
	a.emit("PERF134", app.Span,
		"`all (x: x != val) xs` dispatches a Nix closure and allocates an `Env` per element instead of negated C++ `builtins.elem`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `all (x: x != val) xs` with `!(builtins.elem val xs)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF135: `builtins.elem val (builtins.map f xs)` -> `builtins.any (x: f x == val) xs`.
func (a *analyzer) checkElemOfMapOverAny(app *nixparse.AppExpr, valArg, listArg nixparse.Expr) {
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	// Let PERF076 handle identity `map (x: x)` or `map lib.id`, and PERF029 handle `map (k: s.${k}) (attrNames s)`.
	if isIdentityFn(mapArgs[0], true) {
		return
	}
	if _, anArgs, ok := matchCall(mapArgs[1], "attrNames"); ok && len(anArgs) == 1 {
		return
	}
	if !isCheapExprForAny(valArg) {
		a.emit("PERF135", app.Span,
			"`elem val (map f xs)` allocates the entire mapped list before searching instead of short-circuiting with `builtins.any`.",
			"Bind `val` once and search lazily with `builtins.any (x: f x == val) xs`.",
			nil)
		return
	}
	valFV := freeVars(valArg)
	valEq := formatAsEqOperand(a.file, valArg)
	xsArg := formatAsArg(a.file, mapArgs[1])

	var repl string
	if lam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		if valFV[lam.Param] {
			a.emit("PERF135", app.Span,
				"`elem val (map f xs)` allocates the entire mapped list before searching instead of short-circuiting with `builtins.any`.",
				"Replace with short-circuiting `builtins.any` (renaming shadowed parameter).",
				nil)
			return
		}
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s == %s) %s",
			lam.Param, formatAsEqOperand(a.file, lam.Body), valEq, xsArg))
	} else if _, isPath := nixparse.StaticCallPath(mapArgs[0]); isPath {
		used := freeVars(mapArgs[0])
		for k := range valFV {
			used[k] = true
		}
		xVar := freshParam("x", used)
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s %s == %s) %s",
			xVar, formatAsArg(a.file, mapArgs[0]), xVar, valEq, xsArg))
	} else {
		a.emit("PERF135", app.Span,
			"`elem val (map f xs)` allocates the entire mapped list before searching instead of short-circuiting with `builtins.any`.",
			"Replace with short-circuiting `builtins.any`.",
			nil)
		return
	}

	a.emit("PERF135", app.Span,
		"`elem val (map f xs)` allocates an entire mapped list and thunks before scanning instead of short-circuiting with `builtins.any`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `elem val (map f xs)` with short-circuiting `builtins.any`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF136: Nested `filter (x: p) (filter (x: q) xs)` -> `builtins.filter (x: (q) && (p)) xs`.
func (a *analyzer) checkNestedFilter(app *nixparse.AppExpr, outerPred, listArg nixparse.Expr) bool {
	// Skip inner `filter` when parent is an outer fusable `filter`, so 3+ deep chains fuse cleanly from outside in.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "filter"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return false
		}
	}
	// Skip when directly compared to [] (handled by PERF006).
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		if (pBin.Op == nixparse.TokEq || pBin.Op == nixparse.TokNeq) &&
			(isEmptyList(pBin.Left) || isEmptyList(pBin.Right)) {
			return false
		}
	}
	outerLam, ok1 := nixparse.UnwrapParen(outerPred).(*nixparse.LambdaExpr)
	if !ok1 || outerLam.HasFormals || outerLam.Param == "" {
		return false
	}
	_, innerArgs, ok := a.matchCall(listArg, "filter")
	if !ok || len(innerArgs) != 2 {
		return false
	}
	innerLam, ok2 := nixparse.UnwrapParen(innerArgs[0]).(*nixparse.LambdaExpr)
	if !ok2 || innerLam.HasFormals || innerLam.Param == "" {
		return false
	}
	// Only auto-fuse when parameter names match (or outer doesn't reference its param) so no renaming bugs occur.
	pParam := innerLam.Param
	if outerLam.Param != innerLam.Param {
		if outerLam.Param != "_" && usesIdent(outerLam.Body, outerLam.Param) {
			return false
		}
	}
	// Collect any further nested inline-lambda filters with compatible param names.
	conds := []nixparse.Expr{outerLam.Body, innerLam.Body}
	curList := innerArgs[1]
	for {
		_, nextArgs, ok := a.matchCall(curList, "filter")
		if !ok || len(nextArgs) != 2 {
			break
		}
		nLam, ok := nixparse.UnwrapParen(nextArgs[0]).(*nixparse.LambdaExpr)
		if !ok || nLam.HasFormals || nLam.Param == "" {
			break
		}
		if nLam.Param != pParam && nLam.Param != "_" && usesIdent(nLam.Body, nLam.Param) {
			break
		}
		conds = append(conds, nLam.Body)
		curList = nextArgs[1]
	}
	// Short-circuit order: innermost predicate runs first, outermost runs last.
	parts := make([]string, len(conds))
	for i := range conds {
		parts[i] = formatForBoolAnd(a.file, conds[len(conds)-1-i])
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
		pParam, strings.Join(parts, " && "), formatAsArg(a.file, curList)))
	a.emit("PERF136", app.Span,
		"Nested `filter` calls allocate intermediate filtered lists and dispatch separate closures per element.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested `filter` predicates with `&&`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF140: `(lib.partition p xs).right` -> `builtins.filter p xs` (and `.wrong` -> negated `builtins.filter`).
func (a *analyzer) checkPartitionSingleSide(sel *nixparse.SelectExpr) {
	if sel.Default != nil || len(sel.Path) != 1 || sel.Path[0].IsDynamic {
		return
	}
	side := sel.Path[0].Static
	if side != "right" && side != "wrong" {
		return
	}
	_, pArgs, ok := matchCall(sel.Target, "partition")
	if !ok || len(pArgs) != 2 {
		return
	}
	predArg, listArg := pArgs[0], pArgs[1]
	xsArg := formatAsArg(a.file, listArg)
	var repl string
	if side == "right" {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter %s %s", formatAsArg(a.file, predArg), xsArg))
	} else if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: !(%s)) %s",
			lam.Param, strings.TrimSpace(a.file.Slice(lam.Body.GetSpan())), xsArg))
	} else {
		used := freeVars(predArg)
		xVar := freshParam("x", used)
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: !(%s %s)) %s",
			xVar, formatAsArg(a.file, predArg), xVar, xsArg))
	}
	a.emit("PERF140", sel.Span,
		fmt.Sprintf("`(lib.partition p xs).%s` builds both `right` and `wrong` lists and discards one half instead of calling `builtins.filter`.", side),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `(lib.partition ...).%s` with `builtins.filter`", side),
			Safe:  true,
			Edits: []TextEdit{{Start: sel.Span.Start, End: sel.Span.End, Replacement: repl}},
		})
}

// PERF147: `lib.lists.findFirstIndex (x: x == val) default [ "a" "b" "c" ... ]`
// -> `(if builtins.isString val then { a = 0; b = 1; c = 2; ... }.${val} or default else default)`.
func (a *analyzer) checkFindFirstIndexStaticEnum(app *nixparse.AppExpr, fnName string, predArg, defArg, listArg nixparse.Expr) {
	if fnName == "findFirstIndex" && a.withDepth == 0 {
		return
	}
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	bin, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr)
	if !ok || bin.Op != nixparse.TokEq {
		return
	}
	var valExpr nixparse.Expr
	if isIdentNamed(bin.Left, lam.Param) && !usesIdent(bin.Right, lam.Param) {
		valExpr = bin.Right
	} else if isIdentNamed(bin.Right, lam.Param) && !usesIdent(bin.Left, lam.Param) {
		valExpr = bin.Left
	} else {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 3 {
		return
	}
	seen := make(map[string]bool, len(lst.Elems))
	entries := make([]string, 0, len(lst.Elems))
	for i, el := range lst.Elems {
		k, ok := nixparse.StaticString(el)
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		entries = append(entries, fmt.Sprintf("%s = %d;", formatNixAttrSegment(k), i))
	}
	tableSrc := "{ " + strings.Join(entries, " ") + " }"
	if !isPureAtomOrSimpleSelect(valExpr) {
		a.emit("PERF147", app.Span,
			"`lib.lists.findFirstIndex` linearly scans a static enum list in pure Nix instead of O(log n) attrset lookup.",
			fmt.Sprintf("Index via a lookup attrset `%s.${val} or default`.", tableSrc),
			nil)
		return
	}
	valSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(valExpr).GetSpan()))
	defArgSrc := formatAsArg(a.file, defArg)
	defElseSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(defArg).GetSpan()))
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if builtins.isString %s then %s.${%s} or %s else %s",
		formatAsArg(a.file, valExpr), tableSrc, valSrc, defArgSrc, defElseSrc))
	a.emit("PERF147", app.Span,
		"`lib.lists.findFirstIndex` linearly scans a static string list in pure Nix instead of O(log n) attrset indexing.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace static-list `findFirstIndex` with O(log n) attrset index lookup",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF152: `lib.replicate n x` -> `builtins.genList (_: x) n`.
func (a *analyzer) checkLibReplicate(app *nixparse.AppExpr, fnName string, countArg, elemArg nixparse.Expr) {
	if fnName == "replicate" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	param := "_"
	if usesIdent(elemArg, "_") {
		param = freshParam("_i", freeVars(elemArg))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList (%s: %s) %s",
		param, strings.TrimSpace(a.file.Slice(elemArg.GetSpan())), formatAsArg(a.file, countArg)))
	a.emit("PERF152", app.Span,
		fmt.Sprintf("`%s n x` calls a pure-Nix curried wrapper around `builtins.genList`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.replicate` with `builtins.genList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF156: `builtins.concatLists [ a b ]` -> `a ++ b`.
func (a *analyzer) checkConcatListsTwoElem(app *nixparse.AppExpr, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) != 2 {
		return
	}
	repl := a.maybeWrapConcatExpr(fmt.Sprintf("%s ++ %s",
		formatAsConcatOperand(a.file, lst.Elems[0]),
		formatAsConcatOperand(a.file, lst.Elems[1])))
	a.emit("PERF156", app.Span,
		"`concatLists [ a b ]` allocates a 2-element wrapper list and element thunks instead of direct `a ++ b`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace 2-element `concatLists [ a b ]` with `a ++ b`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF158: Small static `lib.range a b` (<= 17 elements) and static decimal `lib.toInt "42"` / `lib.toIntBase10 "42"`.
func (a *analyzer) checkStaticLibRange(app *nixparse.AppExpr, fnName string, firstArg, lastArg nixparse.Expr) {
	if fnName == "range" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	first, ok1 := nixparse.StaticInt(firstArg)
	last, ok2 := nixparse.StaticInt(lastArg)
	if !ok1 || !ok2 {
		return
	}
	var repl string
	if first > last {
		repl = "[ ]"
	} else {
		count := last - first + 1
		if count > 17 {
			return
		}
		nums := make([]string, 0, count)
		for v := first; v <= last; v++ {
			if v < 0 {
				nums = append(nums, fmt.Sprintf("(%d)", v))
			} else {
				nums = append(nums, strconv.FormatInt(v, 10))
			}
		}
		repl = "[ " + strings.Join(nums, " ") + " ]"
	}
	a.emit("PERF158", app.Span,
		fmt.Sprintf("`%s %d %d` computes a small constant integer list via pure-Nix `genList` on every evaluation.", fnName, first, last),
		fmt.Sprintf("Replace with literal `%s`.", repl),
		&Fix{
			Title: "Fold small static `lib.range` into literal list",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func isCanonicalDecimalInt(s string) bool {
	if s == "0" {
		return true
	}
	if s == "" {
		return false
	}
	start := 0
	if s[0] == '-' {
		if len(s) < 2 {
			return false
		}
		start = 1
	}
	if s[start] < '1' || s[start] > '9' {
		return false
	}
	for i := start + 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

func (a *analyzer) checkStaticLibToInt(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := nixparse.StaticString(arg)
	if !ok || !isCanonicalDecimalInt(s) {
		return
	}
	repl := s
	if strings.HasPrefix(repl, "-") {
		repl = "(" + repl + ")"
	}
	a.emit("PERF158", app.Span,
		fmt.Sprintf("`%s %q` runs regex matching and `builtins.fromJSON` at evaluation time for a constant integer.", fnName, s),
		fmt.Sprintf("Replace with integer literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into integer literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF162: `lib.intersperse sep [ e1 e2 ... ]` and `lib.reverseList [ e1 e2 ... ]` on small literal lists (<= 8 elems).
func (a *analyzer) checkLibIntersperseLiteral(app *nixparse.AppExpr, fnName string, sepArg, listArg nixparse.Expr) {
	if fnName == "intersperse" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 8 {
		return
	}
	// Only inline sep multiple times if sep is a cheap atom/select/string literal.
	if len(lst.Elems) >= 3 && !isCheapExprForAny(sepArg) {
		return
	}
	var out []string
	sepElem := formatAsSelectTarget(a.file, sepArg)
	for i, el := range lst.Elems {
		if i > 0 {
			out = append(out, sepElem)
		}
		out = append(out, strings.TrimSpace(a.file.Slice(el.GetSpan())))
	}
	repl := "[ ]"
	if len(out) > 0 {
		repl = "[ " + strings.Join(out, " ") + " ]"
	}
	a.emit("PERF162", app.Span,
		fmt.Sprintf("`%s` on a small %d-element list literal runs pure-Nix `genList` instead of writing the interleaved list directly.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline small literal `lib.intersperse`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLibReverseLiteral(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) {
	if fnName == "reverseList" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 8 {
		return
	}
	var out []string
	for i := len(lst.Elems) - 1; i >= 0; i-- {
		out = append(out, strings.TrimSpace(a.file.Slice(lst.Elems[i].GetSpan())))
	}
	repl := "[ ]"
	if len(out) > 0 {
		repl = "[ " + strings.Join(out, " ") + " ]"
	}
	a.emit("PERF162", app.Span,
		fmt.Sprintf("`%s` on a small %d-element list literal runs pure-Nix `genList` instead of reversing the literal list directly.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline small literal `lib.reverseList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// findSingleSafeIdentUse locates the unique non-shadowed Ident occurrence of `name` in `root`,
// verifying it is not inside an `inherit` binding, `with` body, or shadowed by any binding that
// would capture any variable in `captureCheck`.
// Returns (occ, count, safe). count == 0 && safe means `name` is unused; count == 1 && safe means
// replacing `occ.Span` with `expr` is capture-free and evaluates at most once.
func findSingleSafeIdentUse(root nixparse.Expr, name string, captureCheck map[string]bool) (*nixparse.Ident, int, bool) {
	if name == "" || name == "_" {
		return nil, 0, true
	}
	var found *nixparse.Ident
	count := 0
	safe := true

	var walk func(e nixparse.Expr, shadowed map[string]bool, inWith bool)
	walk = func(e nixparse.Expr, shadowed map[string]bool, inWith bool) {
		if e == nil || !safe {
			return
		}
		switch n := e.(type) {
		case *nixparse.Ident:
			if n.Name == name && !shadowed[name] {
				if inWith {
					safe = false
					return
				}
				for fv := range captureCheck {
					if shadowed[fv] {
						safe = false
						return
					}
				}
				count++
				if count > 1 {
					safe = false
					return
				}
				found = n
			}
		case *nixparse.ParenExpr:
			walk(n.Expr, shadowed, inWith)
		case *nixparse.UnaryExpr:
			walk(n.Expr, shadowed, inWith)
		case *nixparse.BinaryExpr:
			walk(n.Left, shadowed, inWith)
			walk(n.Right, shadowed, inWith)
		case *nixparse.AppExpr:
			walk(n.Fn, shadowed, inWith)
			walk(n.Arg, shadowed, inWith)
		case *nixparse.IfExpr:
			walk(n.Cond, shadowed, inWith)
			walk(n.Then, shadowed, inWith)
			walk(n.Else, shadowed, inWith)
		case *nixparse.AssertExpr:
			walk(n.Cond, shadowed, inWith)
			walk(n.Body, shadowed, inWith)
		case *nixparse.SelectExpr:
			walk(n.Target, shadowed, inWith)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, inWith)
				}
			}
			walk(n.Default, shadowed, inWith)
		case *nixparse.HasAttrExpr:
			walk(n.Target, shadowed, inWith)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, inWith)
				}
			}
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, shadowed, inWith)
			}
		case *nixparse.StringExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, inWith)
				}
			}
		case *nixparse.PathExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, inWith)
				}
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, shadowed, inWith)
			walk(n.Body, shadowed, true)
		case *nixparse.LambdaExpr:
			next := cloneSet(shadowed)
			if n.Param != "" {
				next[n.Param] = true
			}
			for _, fm := range n.Formals {
				next[fm.Name] = true
			}
			for _, fm := range n.Formals {
				if fm.Default != nil {
					walk(fm.Default, next, inWith)
				}
			}
			walk(n.Body, next, inWith)
		case *nixparse.LetExpr:
			next := cloneSet(shadowed)
			addBindingNames(n.Bindings, next)
			walkBindings(n.Bindings, next, inWith, walk, &safe, name, shadowed)
			walk(n.Body, next, inWith)
		case *nixparse.AttrSetExpr:
			next := shadowed
			if n.Rec || n.Legacy {
				next = cloneSet(shadowed)
				addBindingNames(n.Bindings, next)
			}
			walkBindings(n.Bindings, next, inWith, walk, &safe, name, shadowed)
		}
	}
	walk(root, map[string]bool{}, false)
	return found, count, safe
}

func walkBindings(bindings []nixparse.Binding, valShadow map[string]bool, inWith bool, walk func(nixparse.Expr, map[string]bool, bool), safe *bool, target string, outerShadow map[string]bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, valShadow, inWith)
				}
			}
			walk(nb.Value, valShadow, inWith)
		case *nixparse.InheritBinding:
			if nb.From != nil {
				walk(nb.From, valShadow, inWith)
				for _, seg := range nb.Attrs {
					if seg.IsDynamic {
						walk(seg.Dynamic, valShadow, inWith)
					}
				}
			} else {
				// Bare `inherit y;` references `y` in outer scope — cannot be text-substituted cleanly.
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && seg.Static == target && !outerShadow[target] {
						*safe = false
						return
					}
					if seg.IsDynamic {
						walk(seg.Dynamic, valShadow, inWith)
					}
				}
			}
		}
	}
}

func spliceExprText(file *nixparse.File, root nixparse.Expr, occ *nixparse.Ident, repl string) string {
	sp := root.GetSpan()
	if occ == nil {
		return strings.TrimSpace(file.Slice(sp))
	}
	before := string(file.Src[sp.Start:occ.Span.Start])
	after := string(file.Src[occ.Span.End:sp.End])
	return strings.TrimSpace(before + repl + after)
}

// PERF170: Nested inline-lambda `builtins.map (y: body1) (builtins.map (x: body2) xs)` -> single `builtins.map`.
func (a *analyzer) checkNestedInlineMap(app *nixparse.AppExpr, outerFn, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	// Skip inner map when parent is an outer map.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "map"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	if isIdentityFn(outerFn, true) {
		return
	}
	outerLam, ok := nixparse.UnwrapParen(outerFn).(*nixparse.LambdaExpr)
	if !ok || outerLam.HasFormals || outerLam.Param == "" {
		return
	}
	_, innerArgs, ok := matchCall(listArg, "map")
	if !ok || len(innerArgs) != 2 || isIdentityFn(innerArgs[0], true) {
		return
	}
	innerLam, ok := nixparse.UnwrapParen(innerArgs[0]).(*nixparse.LambdaExpr)
	if !ok || innerLam.HasFormals || innerLam.Param == "" {
		return
	}
	fv2 := freeVars(innerLam.Body)
	occ, cnt, safe := findSingleSafeIdentUse(outerLam.Body, outerLam.Param, fv2)
	if !safe || cnt > 1 {
		return
	}
	// If innerLam.Param appears free in outerLam.Body (other than being equal to outerLam.Param), avoid capture!
	if innerLam.Param != outerLam.Param && innerLam.Param != "_" && usesIdent(outerLam.Body, innerLam.Param) {
		return
	}
	var fusedBody string
	if cnt == 0 {
		fusedBody = strings.TrimSpace(a.file.Slice(outerLam.Body.GetSpan()))
	} else {
		fusedBody = spliceExprText(a.file, outerLam.Body, occ, formatAsArg(a.file, innerLam.Body))
	}
	param := innerLam.Param
	if cnt == 0 {
		param = "_"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
		param, fusedBody, formatAsArg(a.file, innerArgs[1])))
	a.emit("PERF170", app.Span,
		"Nested inline-lambda `map` calls allocate an intermediate list and dispatch separate closures per element.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested inline-lambda `map` into a single `builtins.map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF048: `concatMap` with singleton list `[ expr ]`, `if cond then [ x ] else []`, or `lib.optional cond ...`.
func (a *analyzer) checkConcatMapSingletonOrFilter(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	param := lam.Param
	body := nixparse.UnwrapParen(lam.Body)

	// Case 1: `concatMap (x: [ expr ]) xs` -> `builtins.map (x: expr) xs`
	if lst, ok := body.(*nixparse.ListExpr); ok && len(lst.Elems) == 1 {
		el := lst.Elems[0]
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
			param, a.file.Slice(el.GetSpan()), formatAsArg(a.file, listArg)))
		a.emit("PERF048", app.Span,
			"`concatMap (x: [ expr ])` allocates a singleton list for every element before flattening.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace singleton-list `concatMap` with `builtins.map`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case 2: `concatMap (x: if cond then [ x ] else []) xs` or flipped -> `builtins.filter`
	if ie, ok := body.(*nixparse.IfExpr); ok {
		thenL, tok := nixparse.UnwrapParen(ie.Then).(*nixparse.ListExpr)
		elseL, eok := nixparse.UnwrapParen(ie.Else).(*nixparse.ListExpr)
		if tok && eok {
			if len(thenL.Elems) == 1 && len(elseL.Elems) == 0 && isIdentNamed(thenL.Elems[0], param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
					param, a.file.Slice(ie.Cond.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: if cond then [ x ] else [ ])` allocates temporary lists instead of using `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace conditional-singleton `concatMap` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
			if len(thenL.Elems) == 0 && len(elseL.Elems) == 1 && isIdentNamed(elseL.Elems[0], param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: !(%s)) %s",
					param, a.file.Slice(ie.Cond.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: if cond then [ ] else [ x ])` allocates temporary lists instead of using `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace conditional-singleton `concatMap` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}

	// Case 3 & 4: `concatMap (x: lib.optional cond val) xs`
	if _, optArgs, ok := matchCall(body, "optional"); ok && len(optArgs) == 2 {
		condExpr, valExpr := optArgs[0], optArgs[1]
		if isIdentNamed(condExpr, "true") || isIdentNamed(condExpr, "false") {
			return
		}
		if isIdentNamed(valExpr, param) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
				param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
			a.emit("PERF048", app.Span,
				"`concatMap (x: lib.optional cond x)` invokes pure-Nix `optional` and allocates singleton lists instead of `builtins.filter`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `concatMap` + `optional` with `builtins.filter`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
			param, a.file.Slice(valExpr.GetSpan()), param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
		a.emit("PERF048", app.Span,
			"`concatMap (x: lib.optional cond expr)` invokes pure-Nix `optional` and allocates per-element lists on every item.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `concatMap` + `optional` with `builtins.map` over `builtins.filter`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case 5: `concatMap (x: lib.optionals cond [ expr ]) xs`
	if _, optArgs, ok := matchCall(body, "optionals"); ok && len(optArgs) == 2 {
		condExpr := optArgs[0]
		if isIdentNamed(condExpr, "true") || isIdentNamed(condExpr, "false") {
			return
		}
		if lst, ok := nixparse.UnwrapParen(optArgs[1]).(*nixparse.ListExpr); ok && len(lst.Elems) == 1 {
			valExpr := lst.Elems[0]
			if isIdentNamed(valExpr, param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
					param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: lib.optionals cond [ x ])` invokes pure-Nix `optionals` and allocates singleton lists instead of `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace `concatMap` + singleton `optionals` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
				param, a.file.Slice(valExpr.GetSpan()), param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
			a.emit("PERF048", app.Span,
				"`concatMap (x: lib.optionals cond [ expr ])` invokes pure-Nix `optionals` and allocates singleton lists on every item.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `concatMap` + singleton `optionals` with `builtins.map` over `builtins.filter`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

// PERF050: `intersectLists a b == []` / `!= []` and `subtractLists a b == []` / `!= []`.
func (a *analyzer) checkListSetOpEmptiness(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	var opKind string
	var opArgs []nixparse.Expr
	check := func(callSide, emptySide nixparse.Expr) bool {
		if !isEmptyList(emptySide) {
			return false
		}
		if _, args, ok := matchCall(callSide, "intersectLists"); ok && len(args) == 2 {
			opKind, opArgs = "intersectLists", args
			return true
		}
		if _, args, ok := matchCall(callSide, "subtractLists"); ok && len(args) == 2 {
			opKind, opArgs = "subtractLists", args
			return true
		}
		return false
	}
	if !check(b.Left, b.Right) && !check(b.Right, b.Left) {
		return false
	}
	argA, argB := opArgs[0], opArgs[1]
	fv := freeVars(argA)
	v := freshParam("x", fv)
	if opKind == "intersectLists" {
		core := fmt.Sprintf("builtins.any (%s: builtins.elem %s %s) %s", v, v, formatAsArg(a.file, argA), formatAsArg(a.file, argB))
		repl := core
		if b.Op == nixparse.TokEq {
			repl = "!(" + core + ")"
		} else {
			repl = a.maybeWrapExpr(core)
		}
		a.emit("PERF050", b.Span,
			"`intersectLists a b == []` / `!= []` computes the full O(n * m) intersection list without short-circuiting.",
			fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
			&Fix{
				Title: "Replace `intersectLists` emptiness check with short-circuiting `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true
	}
	// subtractLists a b removes elements of `a` from `b`; empty iff all elements of `b` are in `a`.
	core := fmt.Sprintf("builtins.all (%s: builtins.elem %s %s) %s", v, v, formatAsArg(a.file, argA), formatAsArg(a.file, argB))
	repl := core
	if b.Op == nixparse.TokNeq {
		repl = "!(" + core + ")"
	} else {
		repl = a.maybeWrapExpr(core)
	}
	a.emit("PERF050", b.Span,
		"`subtractLists a b == []` / `!= []` computes the full O(n * m) difference list without short-circuiting.",
		fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
		&Fix{
			Title: "Replace `subtractLists` emptiness check with short-circuiting `builtins.all`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}

// PERF051: `lib.count pred xs == 0` / `> 0` / `!= 0` / `>= 1` / `< 1`.
func (a *analyzer) checkCountZeroCheck(b *nixparse.BinaryExpr) bool {
	checkSide := func(countSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		fnName, cArgs, ok := matchCall(countSide, "count")
		if !ok || len(cArgs) != 2 {
			return false
		}
		// Guard against local helper functions named `count` taking a non-predicate first arg (e.g. string literal).
		qualified := strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "lists.")
		if !qualified {
			switch nixparse.UnwrapParen(cArgs[0]).(type) {
			case *nixparse.LambdaExpr, *nixparse.Ident, *nixparse.SelectExpr:
				// Check it's not literal null/true/false
				if isNonStringLiteral(cArgs[0]) {
					return false
				}
			default:
				return false
			}
		}
		var isEmptyCheck bool
		switch {
		case op == nixparse.TokEq && isIntLitValue(numSide, "0"):
			isEmptyCheck = true
		case op == nixparse.TokLt && isIntLitValue(numSide, "1"):
			isEmptyCheck = true
		case (op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0"):
			isEmptyCheck = false
		case op == nixparse.TokGeq && isIntLitValue(numSide, "1"):
			isEmptyCheck = false
		default:
			return false
		}
		anyExpr := fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, cArgs[0]), formatAsArg(a.file, cArgs[1]))
		repl := anyExpr
		if isEmptyCheck {
			repl = "!(" + anyExpr + ")"
		} else {
			repl = a.maybeWrapExpr(anyExpr)
		}
		a.emit("PERF051", b.Span,
			"`lib.count pred xs` traverses the entire list via `foldl'` just to test whether any element matches.",
			fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
			&Fix{
				Title: "Replace `lib.count` zero check with short-circuiting `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true
	}
	if checkSide(b.Left, b.Right, b.Op) {
		return true
	}
	return checkSide(b.Right, b.Left, flipComparison(b.Op))
}

// PERF052: `lib.reverseList (builtins.sort cmp xs)` -> invert comparator directly.
func (a *analyzer) checkReverseListOfSort(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, sortArgs, ok := matchCall(arg, "sort")
	if !ok || len(sortArgs) != 2 {
		return
	}
	cmpArg, listArg := sortArgs[0], sortArgs[1]
	var fix *Fix
	suggestion := "Invert the `builtins.sort` comparator directly instead of allocating a reversed copy with `lib.reverseList`."

	// Safe auto-fix only for direct primitive comparators (`builtins.lessThan`, `a: b: a < b`, `a: b: a > b`)
	// where equal keys are indistinguishable (so tie-breaking order cannot differ).
	if cp, ok := nixparse.StaticCallPath(cmpArg); ok && (cp == "builtins.lessThan" || cp == "lessThan") {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.sort (a: b: a > b) %s", formatAsArg(a.file, listArg)))
		suggestion = fmt.Sprintf("Replace with `%s`.", repl)
		fix = &Fix{
			Title: "Replace `reverseList (sort builtins.lessThan ...)` with descending `builtins.sort`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	} else if p1, p2, body, ok := extractTwoArgLambda(cmpArg); ok {
		if bin, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr); ok && (bin.Op == nixparse.TokLt || bin.Op == nixparse.TokGt) {
			if (isIdentNamed(bin.Left, p1) && isIdentNamed(bin.Right, p2)) || (isIdentNamed(bin.Left, p2) && isIdentNamed(bin.Right, p1)) {
				flipped := ">"
				if bin.Op == nixparse.TokGt {
					flipped = "<"
				}
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.sort (%s: %s: %s %s %s) %s",
					p1, p2, a.file.Slice(bin.Left.GetSpan()), flipped, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, listArg)))
				suggestion = fmt.Sprintf("Replace with `%s`.", repl)
				fix = &Fix{
					Title: "Invert `builtins.sort` comparator instead of wrapping in `reverseList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
		}
	}
	a.emit("PERF052", app.Span,
		"`reverseList (sort ...)` allocates a full second list in pure Nix instead of sorting directly in reverse order.",
		suggestion, fix)
}

// PERF054: `lib.unique (builtins.attrNames s)` or `lib.unique (lib.unique xs)`.
func (a *analyzer) checkRedundantUnique(app *nixparse.AppExpr, arg nixparse.Expr) {
	if _, anArgs, ok := matchCall(arg, "attrNames"); ok && len(anArgs) == 1 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(arg).GetSpan())))
		a.emit("PERF054", app.Span,
			"`lib.unique (attrNames s)` runs an O(n^2) deduplication pass on `attrNames`, which is already guaranteed unique.",
			fmt.Sprintf("Remove the redundant `unique` call: `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.unique` around `attrNames`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if _, uArgs, ok := matchCall(arg, "unique"); ok && len(uArgs) == 1 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(arg).GetSpan())))
		a.emit("PERF054", app.Span,
			"Nested `lib.unique (lib.unique ...)` runs a redundant O(n^2) deduplication pass.",
			fmt.Sprintf("Remove the outer `unique` call: `%s`.", repl),
			&Fix{
				Title: "Remove redundant nested `lib.unique`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF055: O(n^2) `lib.unique` called inside a fold accumulator -> O(n^3).
func (a *analyzer) checkUniqueInFoldBody(app *nixparse.AppExpr, fnName, accParam, elemParam string, bodyUnwrapped, initExpr, listExpr nixparse.Expr, allowAutoFix bool) bool {
	// Direct case: `foldl' (acc: x: lib.unique (acc ++ rhs)) [] xs`
	if uniqFn, uArgs, ok := matchCall(bodyUnwrapped, "unique"); ok && len(uArgs) == 1 {
		if bin, ok := nixparse.UnwrapParen(uArgs[0]).(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokConcat {
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Collect elements with `builtins.concatLists`/`builtins.concatMap` and call `lib.unique` once outside the fold."
				if allowAutoFix && listExpr != nil && isEmptyList(initExpr) && isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
					rhs := nixparse.UnwrapParen(bin.Right)
					var inner string
					if isIdentNamed(rhs, elemParam) {
						inner = fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, listExpr))
					} else if listLit, ok := rhs.(*nixparse.ListExpr); ok && len(listLit.Elems) == 1 {
						inner = fmt.Sprintf("builtins.map (%s: %s) %s", elemParam, a.file.Slice(listLit.Elems[0].GetSpan()), formatAsArg(a.file, listExpr))
					} else {
						inner = fmt.Sprintf("builtins.concatMap (%s: %s) %s", elemParam, a.file.Slice(rhs.GetSpan()), formatAsArg(a.file, listExpr))
					}
					repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s)", uniqFn, inner))
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Hoist `unique` outside fold to eliminate O(n^3) blowup",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF055", app.Span,
					fmt.Sprintf("Calling O(n^2) `unique` on the growing accumulator inside `%s` causes O(n^3) evaluation blowup.", fnName),
					suggestion, fix)
				return true
			}
		}
	}

	// General case: `unique` applied to an expression referencing `accParam` anywhere inside the fold body.
	found := false
	nixparse.Walk(bodyUnwrapped, func(n nixparse.Expr) bool {
		if found {
			return false
		}
		if a2, ok := n.(*nixparse.AppExpr); ok {
			if _, uArgs, ok := matchCall(a2, "unique"); ok && len(uArgs) == 1 && usesIdent(uArgs[0], accParam) {
				found = true
				return false
			}
		}
		return true
	})
	if found {
		a.emit("PERF055", app.Span,
			fmt.Sprintf("Calling O(n^2) `unique` on the accumulator inside `%s` causes O(n^3) evaluation blowup.", fnName),
			"Accumulate without deduplicating inside the fold and apply `lib.unique` once after collecting all elements.",
			nil)
		return true
	}
	return false
}

// PERF172: `builtins.head [ e0 ... ]` -> `e0`, `lib.last [ ... eLast ]` -> `eLast`,
// `builtins.elemAt [ e0 e1 ... ] N` -> `eN`.
func (a *analyzer) checkStaticLiteralListIndex(app *nixparse.AppExpr, fnShort string, listArg nixparse.Expr, idxArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	var idx int
	switch fnShort {
	case "head":
		idx = 0
	case "last":
		idx = len(lst.Elems) - 1
	case "elemAt":
		il, ok := nixparse.UnwrapParen(idxArg).(*nixparse.IntLit)
		if !ok {
			return
		}
		n, err := strconv.Atoi(il.Raw)
		if err != nil || n < 0 || n >= len(lst.Elems) {
			return
		}
		idx = n
	default:
		return
	}
	repl := strings.TrimSpace(a.file.Slice(lst.Elems[idx].GetSpan()))
	a.emit("PERF172", app.Span,
		fmt.Sprintf("`%s` on a literal list allocates a %d-element list just to extract element %d.", fnShort, len(lst.Elems), idx),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Inline `%s` on literal list", fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF176: `builtins.foldl' (acc: _: acc + 1) init xs` -> `builtins.length xs` (or `init + builtins.length xs`).
func (a *analyzer) checkFoldCountLength(app *nixparse.AppExpr, fnName string, stepFn, initExpr, listExpr nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) || isFoldrFn(fnName) {
		return
	}
	accParam, elemParam, body, ok := extractTwoArgLambda(stepFn)
	if !ok || accParam == elemParam || usesIdent(body, elemParam) {
		return
	}
	bin, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr)
	if !ok || bin.Op != nixparse.TokPlus {
		return
	}
	if !((isIdentNamed(bin.Left, accParam) && isIntLitValue(bin.Right, "1")) ||
		(isIdentNamed(bin.Right, accParam) && isIntLitValue(bin.Left, "1"))) {
		return
	}
	var repl string
	if isIntLitValue(initExpr, "0") {
		repl = a.maybeWrapExpr("builtins.length " + formatAsArg(a.file, listExpr))
	} else if _, isInt := nixparse.StaticInt(initExpr); isInt {
		repl = a.maybeWrapExpr(fmt.Sprintf("%s + builtins.length %s",
			strings.TrimSpace(a.file.Slice(initExpr.GetSpan())), formatAsArg(a.file, listExpr)))
	} else {
		return
	}
	a.emit("PERF176", app.Span,
		"`foldl' (acc: _: acc + 1) ... xs` runs an O(n) Nix closure loop instead of O(1) `builtins.length xs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace counting `foldl'` with O(1) `builtins.length`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF178: `lib.findFirst (x: x == "lit") def xs` -> `if builtins.elem "lit" xs then "lit" else def`.
func (a *analyzer) checkFindFirstEqLiteral(app *nixparse.AppExpr, fnName string, predArg, defArg, listArg nixparse.Expr) {
	if fnName == "findFirst" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	bin, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr)
	if !ok || bin.Op != nixparse.TokEq {
		return
	}
	var litExpr nixparse.Expr
	if isIdentNamed(bin.Left, lam.Param) {
		litExpr = bin.Right
	} else if isIdentNamed(bin.Right, lam.Param) {
		litExpr = bin.Left
	} else {
		return
	}
	litStr, ok := nixparse.StaticString(litExpr)
	if !ok {
		return
	}
	litNix := escapeNixString(litStr)
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if builtins.elem %s %s then %s else %s",
		litNix, formatAsArg(a.file, listArg), litNix, strings.TrimSpace(a.file.Slice(defArg.GetSpan()))))
	a.emit("PERF178", app.Span,
		fmt.Sprintf("`%s (x: x == %s) ... xs` runs a pure-Nix `foldr` scan instead of native C++ `builtins.elem`.", fnName, litNix),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace string-equality `lib.findFirst` with `builtins.elem`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF187: `lib.imap0 (i: _: body) xs` -> `builtins.genList (i: body) (builtins.length xs)`.
func (a *analyzer) checkImap0UnusedValue(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || idxParam == "_" || idxParam == valParam {
		return false
	}
	if !usesIdent(body, idxParam) {
		return false // PERF062 handles unused index
	}
	if valParam != "_" && usesIdent(body, valParam) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList (%s: %s) (builtins.length %s)",
		idxParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, listArg)))
	a.emit("PERF187", app.Span,
		"`lib.imap0 (i: _: ...)` allocates element-lookup thunks via `elemAt` on every iteration even though the element value is never used.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace value-ignoring `lib.imap0` with `builtins.genList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF188: `builtins.concatLists [ [ a b ] [ c d ] ... ]` -> `[ a b c d ]`.
func (a *analyzer) checkConcatListsOfLiteralLists(app *nixparse.AppExpr, arg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	outer, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(outer.Elems) < 2 {
		return false
	}
	var elems []string
	for _, el := range outer.Elems {
		inner, ok := nixparse.UnwrapParen(el).(*nixparse.ListExpr)
		if !ok {
			return false
		}
		for _, item := range inner.Elems {
			if item == nil {
				return false
			}
			src := strings.TrimSpace(a.file.Slice(item.GetSpan()))
			if src == "" {
				return false
			}
			elems = append(elems, src)
			if len(elems) > 64 {
				return false
			}
		}
	}
	var repl string
	if len(elems) == 0 {
		repl = "[ ]"
	} else {
		repl = "[ " + strings.Join(elems, " ") + " ]"
	}
	a.emit("PERF188", app.Span,
		fmt.Sprintf("`concatLists` on %d nested literal lists allocates temporary inner lists and invokes a primop instead of a single flat list literal.", len(outer.Elems)),
		fmt.Sprintf("Flatten into `%s`.", repl),
		&Fix{
			Title: "Flatten `concatLists` of literal lists into a single list literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF199: Identity `concatMap (x: x) xs` / `concatMap lib.id xs` -> `builtins.concatLists xs`.
func (a *analyzer) checkIdentityConcatMap(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) || short != "concatMap" || len(args) != 2 || isEmptyList(args[1]) || !isIdentityFn(args[0], false) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, args[1])))
	a.emit("PERF199", app.Span,
		fmt.Sprintf("`%s` with an identity callback invokes N Nix closures instead of native C++ `builtins.concatLists`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace identity `concatMap` with `builtins.concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF059: `head (tail xs)` -> `builtins.elemAt xs 1`, `head (drop n xs)` -> `builtins.elemAt xs n`,
// `elemAt (drop n xs) m` -> `builtins.elemAt xs (n + m)`, `last (reverseList xs)` -> `builtins.head xs`.
func (a *analyzer) checkHeadOfTailOrDrop(app *nixparse.AppExpr, arg nixparse.Expr) {
	// Case 1: `head (tail xs)` -> `builtins.elemAt xs 1`
	if _, tArgs, ok := matchCall(arg, "tail"); ok && len(tArgs) == 1 {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s 1", formatAsArg(a.file, tArgs[0])))
		a.emit("PERF059", app.Span,
			"`head (tail xs)` copies the entire N-1 element list via `tail` just to read index 1.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			&Fix{
				Title: "Replace `head (tail xs)` with `builtins.elemAt xs 1`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	// Case 2: `head (lib.drop n xs)` -> `builtins.elemAt xs n`
	if _, dArgs, ok := matchCall(arg, "drop"); ok && len(dArgs) == 2 {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s %s",
			formatAsArg(a.file, dArgs[1]), formatAsArg(a.file, dArgs[0])))
		var fix *Fix
		// Safe only when n is a non-negative int literal (`drop (-1) xs` returns `xs` whereas `elemAt xs (-1)` throws).
		if _, ok := isNonNegIntLit(dArgs[0]); ok {
			fix = &Fix{
				Title: "Replace `head (drop n xs)` with `builtins.elemAt xs n`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF059", app.Span,
			"`head (drop n xs)` slices and copies the remaining list in pure Nix just to read element `n`.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			fix)
		return
	}
	// Case 3: `head (lib.take n xs)` with static n >= 1 -> `builtins.head xs`
	if _, tkArgs, ok := matchCall(arg, "take"); ok && len(tkArgs) == 2 {
		if n, ok := isNonNegIntLit(tkArgs[0]); ok && n >= 1 {
			repl := a.maybeWrapExpr("builtins.head " + formatAsArg(a.file, tkArgs[1]))
			a.emit("PERF059", app.Span,
				"`head (lib.take n xs)` allocates a sliced prefix list in pure Nix just to read the first element.",
				fmt.Sprintf("Replace with O(1) `%s`.", repl),
				&Fix{
					Title: "Replace `head (take n xs)` with `builtins.head xs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

func (a *analyzer) checkLastOfReverseList(app *nixparse.AppExpr, arg nixparse.Expr) {
	if _, rArgs, ok := matchCall(arg, "reverseList"); ok && len(rArgs) == 1 {
		repl := a.maybeWrapExpr("builtins.head " + formatAsArg(a.file, rArgs[0]))
		a.emit("PERF059", app.Span,
			"`last (reverseList xs)` allocates a full reversed copy just to read the first element.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			&Fix{
				Title: "Replace `last (reverseList xs)` with `builtins.head xs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

func (a *analyzer) checkElemAtOfDrop(app *nixparse.AppExpr, listArg, idxArg nixparse.Expr) {
	if _, dArgs, ok := matchCall(listArg, "drop"); ok && len(dArgs) == 2 {
		n, okN := isNonNegIntLit(dArgs[0])
		m, okM := isNonNegIntLit(idxArg)
		var repl string
		var fix *Fix
		if okN && okM {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s %d", formatAsArg(a.file, dArgs[1]), n+m))
			fix = &Fix{
				Title: "Replace `elemAt (drop n xs) m` with `builtins.elemAt xs (n + m)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		} else {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s (%s + %s)",
				formatAsArg(a.file, dArgs[1]), formatAsArg(a.file, dArgs[0]), formatAsArg(a.file, idxArg)))
		}
		a.emit("PERF059", app.Span,
			"`elemAt (drop n xs) m` allocates a sliced copy in pure Nix just to read a single element.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			fix)
	}
}

// PERF060: `filter pred (lib.unique xs)` -> `lib.unique (builtins.filter pred xs)`.
func (a *analyzer) checkFilterOfUnique(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	uniqFn, uArgs, ok := matchCall(listArg, "unique")
	if !ok || len(uArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%s (builtins.filter %s %s)",
		uniqFn, formatAsArg(a.file, predArg), formatAsArg(a.file, uArgs[0])))
	a.emit("PERF060", app.Span,
		"`filter pred (unique xs)` runs O(n^2) `unique` before shrinking the list with O(n) `filter`.",
		fmt.Sprintf("Filter first before deduplicating: `%s`.", repl),
		&Fix{
			Title: "Move `builtins.filter` inside `unique` to shrink input before O(n^2) deduplication",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF062: `lib.imap0 (_: v: body) xs` / `lib.imap1 (_: v: body) xs` -> `builtins.map (v: body) xs`.
func (a *analyzer) checkImapUnusedIndex(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, idxParam) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
		valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, listArg)))
	a.emit("PERF062", app.Span,
		"`imap0`/`imap1` ignores the index parameter, incurring pure-Nix `genList` + `elemAt` overhead instead of `builtins.map`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace index-ignoring `imap0`/`imap1` with `builtins.map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkIfilterUnusedIndex(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, idxParam) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
		valParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, listArg)))
	a.emit("PERF062", app.Span,
		"`lib.ifilter0` ignores the index parameter, allocating 3 intermediate lists instead of C++ `builtins.filter`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace index-ignoring `lib.ifilter0` with `builtins.filter`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF064: `lib.remove val xs` -> `builtins.filter (x: x != val) xs`.
func (a *analyzer) checkLibRemove(app *nixparse.AppExpr, valArg, listArg nixparse.Expr) {
	fv := freeVars(valArg)
	p := freshParam("x", fv)
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s != %s) %s",
		p, p, formatAsEqOperand(a.file, valArg), formatAsArg(a.file, listArg)))
	a.emit("PERF064", app.Span,
		"`lib.remove` wraps `builtins.filter` in a curried pure-Nix function, adding thunk overhead.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.remove` with direct `builtins.filter`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF211: Static literal list slicing (`lib.take N [ ... ]`, `lib.drop N [ ... ]`, `lib.init [ ... ]`).
func (a *analyzer) checkStaticLiteralListSlice(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	switch short {
	case "take", "drop":
		if len(args) != 2 {
			return false
		}
		n, ok := isNonNegIntLit(args[0])
		if !ok || n == 0 {
			return false // PERF076 handles 0
		}
		lst, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) > 32 {
			return false
		}
		var sliced []nixparse.Expr
		if short == "take" {
			if n >= len(lst.Elems) {
				sliced = lst.Elems
			} else {
				sliced = lst.Elems[:n]
			}
		} else {
			if n >= len(lst.Elems) {
				sliced = nil
			} else {
				sliced = lst.Elems[n:]
			}
		}
		repl := formatListSlice(a.file, sliced)
		a.emit("PERF211", app.Span,
			fmt.Sprintf("`%s %d` on a literal list runs pure-Nix `genList`/`elemAt` slicing at evaluation time.", fnName, n),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Fold static `%s` on literal list", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	case "init":
		if len(args) != 1 {
			return false
		}
		lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) == 0 || len(lst.Elems) > 32 {
			return false
		}
		repl := formatListSlice(a.file, lst.Elems[:len(lst.Elems)-1])
		a.emit("PERF211", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list runs pure-Nix `genList`/`elemAt` slicing at evaluation time.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Fold static `lib.init` on literal list",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}
	return false
}

// PERF212: Trivial `lib.naturalSort [ ]` / `[ x ]` and `lib.sortOn f [ ]` / `[ x ]`.
func (a *analyzer) checkTrivialNaturalSortOrSortOn(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 1 {
		return
	}
	repl := strings.TrimSpace(a.file.Slice(lst.GetSpan()))
	a.emit("PERF212", app.Span,
		fmt.Sprintf("`%s` on a %d-element literal list runs pure-Nix sorting machinery on an already-sorted list.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` on trivial literal list", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF215: `builtins.length [ a b c ]` -> `3` and `builtins.tail [ a b c ]` -> `[ b c ]`.
func (a *analyzer) checkStaticLengthOrTailLiteralList(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	switch short {
	case "length":
		repl := strconv.Itoa(len(lst.Elems))
		a.emit("PERF215", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list allocates the list just to compute a constant length.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with constant `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.length` on literal list into integer literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "tail":
		if len(lst.Elems) == 0 || len(lst.Elems) > 32 {
			return
		}
		repl := formatListSlice(a.file, lst.Elems[1:])
		a.emit("PERF215", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list allocates both the full list and a sliced copy.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with `%s` directly.", repl),
			&Fix{
				Title: "Fold `builtins.tail` on literal list",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF223: `builtins.any pred (builtins.filter cond xs)` -> `builtins.any (x: (cond) && (pred)) xs`,
// and `builtins.all pred (builtins.filter cond xs)` -> `builtins.all (x: !(cond) || (pred)) xs`.
func (a *analyzer) checkAnyAllOfFilter(app *nixparse.AppExpr, fnShort string, predArg, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	_, filterArgs, ok := matchCall(listArg, "filter")
	if !ok || len(filterArgs) != 2 {
		return false
	}
	condArg, innerList := filterArgs[0], filterArgs[1]
	condLam, ok := nixparse.UnwrapParen(condArg).(*nixparse.LambdaExpr)
	if !ok || condLam.HasFormals || condLam.Param == "" || condLam.Param == "_" {
		return false
	}
	condSrc := strings.TrimSpace(a.file.Slice(condLam.Body.GetSpan()))

	var predSrc string
	if predLam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !predLam.HasFormals && predLam.Param != "" {
		if predLam.Param == condLam.Param {
			predSrc = strings.TrimSpace(a.file.Slice(predLam.Body.GetSpan()))
		} else if !usesIdent(predLam.Body, predLam.Param) {
			predSrc = strings.TrimSpace(a.file.Slice(predLam.Body.GetSpan()))
		} else {
			return false
		}
	} else if _, ok := nixparse.StaticCallPath(predArg); ok && !usesIdent(predArg, condLam.Param) {
		predSrc = fmt.Sprintf("%s %s", formatAsArg(a.file, predArg), condLam.Param)
	} else {
		return false
	}

	var combined string
	if fnShort == "any" {
		combined = fmt.Sprintf("(%s) && (%s)", condSrc, predSrc)
	} else {
		combined = fmt.Sprintf("!(%s) || (%s)", condSrc, predSrc)
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s (%s: %s) %s",
		fnShort, condLam.Param, combined, formatAsArg(a.file, innerList)))
	a.emit("PERF223", app.Span,
		fmt.Sprintf("`%s pred (filter cond xs)` allocates an intermediate filtered list instead of fusing into short-circuiting `builtins.%s`.", fnShort, fnShort),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fuse `%s` over `filter` into single-pass `builtins.%s`", fnShort, fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func isStrictUnaryBuiltinForIndex(path string) bool {
	switch path {
	case "builtins.toString", "toString",
		"builtins.stringLength", "lib.stringLength",
		"builtins.attrNames", "lib.attrNames",
		"builtins.attrValues", "lib.attrValues",
		"builtins.baseNameOf", "baseNameOf",
		"builtins.dirOf", "dirOf",
		"builtins.typeOf", "lib.typeOf":
		return true
	}
	return false
}

// extractParamSelectSuffix checks whether e is strictly `param.a.b...` (non-empty select chain with no `or` default).
func extractParamSelectSuffix(file *nixparse.File, param string, e nixparse.Expr) (string, bool) {
	sel, ok := nixparse.UnwrapParen(e).(*nixparse.SelectExpr)
	if !ok || sel.Default != nil || len(sel.Path) == 0 {
		return "", false
	}
	if !isIdentNamed(sel.Target, param) {
		return "", false
	}
	// Ensure none of the dynamic path segments reference anything else unsafe (actually `sel.Target` is forced first by `.`,
	// so evaluating `(head xs).${k}` still forces `head xs` first; reject dynamic segments referencing param to avoid duplication).
	for _, seg := range sel.Path {
		if seg.IsDynamic && usesIdent(seg.Dynamic, param) {
			return "", false
		}
	}
	suffix := strings.TrimSpace(file.Slice(nixparse.Span{Start: sel.Target.GetSpan().End, End: sel.Span.End}))
	if !strings.HasPrefix(suffix, ".") {
		return "", false
	}
	return suffix, true
}

// PERF231: `builtins.head (builtins.map f xs)`, `lib.last (builtins.map f xs)`, or `builtins.elemAt (builtins.map f xs) idx`
// allocates an entire N-element mapped list only to extract a single element.
func (a *analyzer) checkIndexOfMap(app *nixparse.AppExpr, fnExpr nixparse.Expr, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var listArg, idxArg nixparse.Expr
	switch short {
	case "head", "last":
		if len(args) != 1 {
			return
		}
		listArg = args[0]
	case "elemAt":
		if len(args) != 2 {
			return
		}
		listArg, idxArg = args[0], args[1]
	default:
		return
	}
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mapFn, innerList := mapArgs[0], mapArgs[1]
	// Let PERF076 handle identity map.
	if isIdentityFn(mapFn, true) {
		return
	}
	var indexedExpr string
	switch short {
	case "head":
		indexedExpr = fmt.Sprintf("builtins.head %s", formatAsArg(a.file, innerList))
	case "last":
		headFn := strings.TrimSpace(a.file.Slice(fnExpr.GetSpan()))
		indexedExpr = fmt.Sprintf("%s %s", headFn, formatAsArg(a.file, innerList))
	case "elemAt":
		indexedExpr = fmt.Sprintf("builtins.elemAt %s %s", formatAsArg(a.file, innerList), formatAsArg(a.file, idxArg))
	}

	var fix *Fix
	suggestion := fmt.Sprintf("Index first (`%s`) and apply the transform only to that single element.", indexedExpr)
	if lam, ok := nixparse.UnwrapParen(mapFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
		if suffix, ok := extractParamSelectSuffix(a.file, lam.Param, lam.Body); ok {
			repl := a.maybeWrapExpr(fmt.Sprintf("(%s)%s", indexedExpr, suffix))
			suggestion = fmt.Sprintf("Replace with `%s`.", repl)
			fix = &Fix{
				Title: fmt.Sprintf("Index before `map` in `%s`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	} else if cp, ok := nixparse.StaticCallPath(mapFn); ok && isStrictUnaryBuiltinForIndex(cp) {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s)", cp, indexedExpr))
		suggestion = fmt.Sprintf("Replace with `%s`.", repl)
		fix = &Fix{
			Title: fmt.Sprintf("Index before `map` in `%s`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}

	a.emit("PERF231", app.Span,
		fmt.Sprintf("`%s (map f xs)` allocates an entire mapped list of thunks only to extract a single element.", short),
		suggestion, fix)
}

// fuseFilterPredicates combines inner predicate q (runs first) and outer predicate p (runs second)
// into a single `(x: ...)` lambda preserving exact short-circuit order.
func fuseFilterPredicates(f *nixparse.File, outerPred, innerPred nixparse.Expr) string {
	oLam, oIsLam := nixparse.UnwrapParen(outerPred).(*nixparse.LambdaExpr)
	iLam, iIsLam := nixparse.UnwrapParen(innerPred).(*nixparse.LambdaExpr)
	if oIsLam && !oLam.HasFormals && oLam.Param != "" && oLam.Param != "_" &&
		iIsLam && !iLam.HasFormals && iLam.Param == oLam.Param {
		return fmt.Sprintf("(%s: (%s) && (%s))",
			iLam.Param,
			strings.TrimSpace(f.Slice(iLam.Body.GetSpan())),
			strings.TrimSpace(f.Slice(oLam.Body.GetSpan())))
	}
	used := freeVars(outerPred)
	for k := range freeVars(innerPred) {
		used[k] = true
	}
	p := freshParam("x", used)
	return fmt.Sprintf("(%s: (%s %s) && (%s %s))",
		p, formatAsArg(f, innerPred), p, formatAsArg(f, outerPred), p)
}

// PERF071: `lib.allUnique xs` runs O(n^2) `length (unique xs) == length xs`.
func (a *analyzer) checkLibAllUnique(app *nixparse.AppExpr) {
	a.emit("PERF071", app.Span,
		"`lib.allUnique xs` is implemented as `length (lib.unique xs) == length xs` and runs in O(n^2) time.",
		"For lists of strings, use `builtins.length (builtins.attrNames (builtins.groupBy builtins.unsafeDiscardStringContext xs)) == builtins.length xs` (O(n log n)).",
		nil)
}

// PERF071: `length (unique xs) == length xs` (or !=, <, >) O(n^2) duplicate check.
func (a *analyzer) checkLengthUniqueDuplicateCheck(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq && b.Op != nixparse.TokLt && b.Op != nixparse.TokGt {
		return false
	}
	check := func(s1, s2 nixparse.Expr) bool {
		_, l1Args, ok1 := matchCall(s1, "length")
		_, l2Args, ok2 := matchCall(s2, "length")
		if !ok1 || len(l1Args) != 1 || !ok2 || len(l2Args) != 1 {
			return false
		}
		_, uArgs, okU := matchCall(l1Args[0], "unique")
		if !okU || len(uArgs) != 1 {
			return false
		}
		a.emit("PERF071", b.Span,
			"`length (unique xs) == length xs` runs an O(n^2) `lib.unique` pass just to test for duplicates.",
			"For lists of strings (or `toString`-convertible keys), use `builtins.length (builtins.attrNames (builtins.groupBy (x: x) xs)) == builtins.length xs` (O(n log n)).",
			nil)
		return true
	}
	return check(b.Left, b.Right) || check(b.Right, b.Left)
}

// PERF073: `lib.findFirst pred null xs != null` / `== null` -> `builtins.elem` / `builtins.any`.
func (a *analyzer) checkFindFirstNullCheck(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	var ffArgs []nixparse.Expr
	check := func(callSide, nullSide nixparse.Expr) bool {
		if !isIdentNamed(nullSide, "null") {
			return false
		}
		if _, args, ok := matchCall(callSide, "findFirst"); ok && len(args) == 3 && isIdentNamed(args[1], "null") {
			ffArgs = args
			return true
		}
		return false
	}
	if !check(b.Left, b.Right) && !check(b.Right, b.Left) {
		return false
	}
	predArg, listArg := ffArgs[0], ffArgs[2]
	isNotFound := b.Op == nixparse.TokEq

	// Check if pred is `(x: x == target)` where target is provably non-null -> `builtins.elem target xs`!
	var core string
	safe := false
	if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok {
		if lam.HasFormals {
			// Attrset formal lambda `{ a, ... }: ...` can never match `null`.
			core = fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, predArg), formatAsArg(a.file, listArg))
			safe = true
		} else if lam.Param != "" && lam.Param != "_" {
			if eq, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr); ok && eq.Op == nixparse.TokEq {
				var target nixparse.Expr
				if isIdentNamed(eq.Left, lam.Param) && !usesIdent(eq.Right, lam.Param) {
					target = eq.Right
				} else if isIdentNamed(eq.Right, lam.Param) && !usesIdent(eq.Left, lam.Param) {
					target = eq.Left
				}
				if target != nil {
					core = fmt.Sprintf("builtins.elem %s %s", formatAsArg(a.file, target), formatAsArg(a.file, listArg))
					if isProvablyNonNullExpr(target) {
						safe = true
					}
				}
			}
		}
	}
	if core == "" {
		core = fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, predArg), formatAsArg(a.file, listArg))
	}
	repl := core
	if isNotFound {
		repl = "!(" + core + ")"
	} else {
		repl = a.maybeWrapExpr(core)
	}
	var fix *Fix
	if safe {
		fix = &Fix{
			Title: "Replace `lib.findFirst ... null xs != null` with short-circuiting `builtins.elem`/`builtins.any`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF073", b.Span,
		"`lib.findFirst pred null xs` runs pure-Nix `foldl'` over the entire list just to check existence.",
		fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
		fix)
	return true
}

// PERF074: `builtins.elem x [ a ]` -> `x == a`, `builtins.elem x [ ]` -> `false`.
func (a *analyzer) checkElemSingletonOrEmpty(app *nixparse.AppExpr, needle, haystack nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(haystack).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 1 {
		return false
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF074", app.Span,
			"`elem x [ ]` is always `false`.",
			"Replace with `false`.",
			&Fix{
				Title: "Replace `elem x [ ]` with `false`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "false"}},
			})
		return true
	}
	repl := a.maybeWrapCompound(fmt.Sprintf("%s == %s",
		formatAsEqOperand(a.file, needle), formatAsEqOperand(a.file, lst.Elems[0])), true)
	a.emit("PERF074", app.Span,
		"`elem x [ a ]` allocates a 1-element list and dispatches `elem` instead of a direct `==` comparison.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace singleton `elem x [ a ]` with `x == a`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF075: `filter (x: x != null) (map (x: if cond then expr else null) xs)`.
func (a *analyzer) checkFilterNonNullOfMapIf(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	fLam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || fLam.HasFormals || fLam.Param == "" || fLam.Param == "_" {
		return
	}
	neq, ok := nixparse.UnwrapParen(fLam.Body).(*nixparse.BinaryExpr)
	if !ok || neq.Op != nixparse.TokNeq {
		return
	}
	if !((isIdentNamed(neq.Left, fLam.Param) && isIdentNamed(neq.Right, "null")) ||
		(isIdentNamed(neq.Right, fLam.Param) && isIdentNamed(neq.Left, "null"))) {
		return
	}
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mLam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
	if !ok || mLam.HasFormals || mLam.Param == "" || mLam.Param == "_" {
		return
	}
	ie, ok := nixparse.UnwrapParen(mLam.Body).(*nixparse.IfExpr)
	if !ok {
		return
	}
	var condSrc string
	var valExpr nixparse.Expr
	if isIdentNamed(ie.Else, "null") && !isIdentNamed(ie.Then, "null") {
		condSrc = strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan()))
		valExpr = ie.Then
	} else if isIdentNamed(ie.Then, "null") && !isIdentNamed(ie.Else, "null") {
		condSrc = fmt.Sprintf("!(%s)", strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan())))
		valExpr = ie.Else
	} else {
		return
	}
	xsArg := formatAsArg(a.file, mapArgs[1])
	var repl string
	var safe bool
	if isIdentNamed(valExpr, mLam.Param) {
		// Safe when `cond` is a filter keeping `x` — wait: if `x` itself could be `null` and `cond` is true for `null`,
		// we must keep `x != null` unless `cond` doesn't allow null. Adding `&& (x != null)`? No, only mark safe when valExpr is provably non-null!
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s", mLam.Param, condSrc, xsArg))
		// Check if cond already implies non-null (e.g. `x ? ...`, `x > ...`, `x < ...`, `x != null`)
		if _, isHa := nixparse.UnwrapParen(ie.Cond).(*nixparse.HasAttrExpr); isHa && isIdentNamed(ie.Else, "null") {
			safe = true
		} else if bin, ok := nixparse.UnwrapParen(ie.Cond).(*nixparse.BinaryExpr); ok &&
			(bin.Op == nixparse.TokGt || bin.Op == nixparse.TokLt || bin.Op == nixparse.TokGeq || bin.Op == nixparse.TokLeq) {
			safe = true
		}
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
			mLam.Param, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())), mLam.Param, condSrc, xsArg))
		safe = isProvablyNonNullExpr(valExpr)
	}
	var fix *Fix
	if safe {
		fix = &Fix{
			Title: "Filter before mapping instead of allocating `null` sentinels",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF075", app.Span,
		"`filter (x: x != null) (map (x: if cond then expr else null) xs)` allocates an intermediate list containing `null` sentinels.",
		fmt.Sprintf("Filter first: `%s`.", repl),
		fix)
}

// PERF098: `lib.forEach xs f` is a pure-Nix curried arg-flipping wrapper around `builtins.map f xs`.
func (a *analyzer) checkLibForEach(app *nixparse.AppExpr, listArg, fnArg nixparse.Expr) {
	// Skip if parent is `lib.flatten` so PERF023 fuses `lib.flatten (lib.forEach ...)` in one shot.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, fArgs, ok := matchCall(pApp, "flatten"); ok && len(fArgs) == 1 && nixparse.UnwrapParen(fArgs[0]) == app {
			return
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map %s %s", formatAsArg(a.file, fnArg), formatAsArg(a.file, listArg)))
	a.emit("PERF098", app.Span,
		"`lib.forEach xs f` wraps `builtins.map` in a pure-Nix argument-flipping closure.",
		fmt.Sprintf("Replace with native `%s`.", repl),
		&Fix{
			Title: "Replace `lib.forEach xs f` with `builtins.map f xs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func flattenConcatChain(e nixparse.Expr) []nixparse.Expr {
	b, ok := nixparse.UnwrapParen(e).(*nixparse.BinaryExpr)
	if !ok || b.Op != nixparse.TokConcat {
		return []nixparse.Expr{e}
	}
	left := flattenConcatChain(b.Left)
	right := flattenConcatChain(b.Right)
	return append(left, right...)
}

// PERF102: `elem`/`any`/`all`/`length` over `a ++ b` allocates and copies the merged list.
func (a *analyzer) checkListConcatInConsumer(app *nixparse.AppExpr, kind string, args []nixparse.Expr) {
	var listArg nixparse.Expr
	if kind == "length" {
		if len(args) != 1 {
			return
		}
		listArg = args[0]
	} else {
		if len(args) != 2 {
			return
		}
		listArg = args[1]
	}
	parts := flattenConcatChain(listArg)
	if len(parts) < 2 {
		return
	}

	var fix *Fix
	var repl string
	switch kind {
	case "length":
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = "builtins.length " + formatAsArg(a.file, p)
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, " + "))
		fix = &Fix{
			Title: "Replace `length (a ++ b)` with `builtins.length a + builtins.length b`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	case "elem":
		xText := formatAsArg(a.file, args[0])
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = fmt.Sprintf("builtins.elem %s %s", xText, formatAsArg(a.file, p))
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, " || "))
		if isCheapPureAtom(args[0]) {
			fix = &Fix{
				Title: "Short-circuit `elem x (a ++ b)` into `builtins.elem x a || builtins.elem x b`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	case "any", "all":
		op := " || "
		builtin := "builtins.any"
		if kind == "all" {
			op = " && "
			builtin = "builtins.all"
		}
		fText := formatAsArg(a.file, args[0])
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = fmt.Sprintf("%s %s %s", builtin, fText, formatAsArg(a.file, p))
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, op))
		if isStaticFnRef(args[0]) {
			fix = &Fix{
				Title: fmt.Sprintf("Short-circuit `%s f (a ++ b)` without concatenating lists", kind),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	}

	a.emit("PERF102", app.Span,
		fmt.Sprintf("`%s` over list concatenation (`++`) allocates and copies the combined list before traversing.", kind),
		fmt.Sprintf("Avoid the intermediate `++` copy: `%s`.", repl),
		fix)
}

// PERF103: `lib.count pred xs` runs pure-Nix `foldl'` instead of `builtins.length (builtins.filter pred xs)`.
func (a *analyzer) checkLibCount(app *nixparse.AppExpr, fnName string, predArg, listArg nixparse.Expr) {
	// Require explicit `lib.count` / `lib.lists.count` / `lists.count`, or bare `count` inside `with` scope,
	// to avoid false positives on user-defined `count` helpers.
	if fnName == "count" && a.withDepth == 0 {
		return
	}
	// Skip when parent is a PERF051 zero/non-zero comparison (`count pred xs == 0`, `> 0`, `!= 0`, `< 1`, `>= 1`).
	if pb, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		var numSide nixparse.Expr
		op := pb.Op
		if nixparse.UnwrapParen(pb.Left) == app {
			numSide = pb.Right
		} else if nixparse.UnwrapParen(pb.Right) == app {
			numSide = pb.Left
			op = flipComparison(pb.Op)
		}
		if numSide != nil {
			if ((op == nixparse.TokEq || op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0")) ||
				((op == nixparse.TokLt || op == nixparse.TokGeq) && isIntLitValue(numSide, "1")) {
				return
			}
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.length (builtins.filter %s %s)",
		formatAsArg(a.file, predArg), formatAsArg(a.file, listArg)))
	a.emit("PERF103", app.Span,
		"`lib.count pred xs` runs a pure-Nix `foldl'` with per-element closures instead of C++ `builtins.filter` + O(1) `builtins.length`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.count` with `builtins.length (builtins.filter ...)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF120: `lib.singleton x` -> `[ x ]`.
func (a *analyzer) checkLibSingleton(app *nixparse.AppExpr, fnName string, elemArg nixparse.Expr) {
	if fnName == "singleton" && a.withDepth == 0 {
		return
	}
	repl := "[ " + formatAsArg(a.file, elemArg) + " ]"
	a.emit("PERF120", app.Span,
		"`lib.singleton x` invokes a pure-Nix function call and closure `Env` instead of a native list literal.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.singleton x` with `[ x ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF132: `lib.drop 1 xs` (advisory -> `builtins.tail xs` when non-empty).
func (a *analyzer) checkLibDropOne(app *nixparse.AppExpr, fnName string, countArg, listArg nixparse.Expr) {
	if fnName == "drop" && a.withDepth == 0 {
		return
	}
	if !isIntLitValue(countArg, "1") {
		return
	}
	// Skip `head (drop 1 xs)` which is already auto-fixed by PERF059 to `builtins.elemAt xs 1`.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, hArgs, ok := matchCall(pApp, "head"); ok && len(hArgs) == 1 && nixparse.UnwrapParen(hArgs[0]) == app {
			return
		}
	}
	a.emit("PERF132", app.Span,
		"`lib.drop 1 xs` runs pure-Nix `genList` + `elemAt` with index thunks instead of native C++ `builtins.tail`.",
		fmt.Sprintf("If `%s` is guaranteed non-empty, replace with `builtins.tail %s` (note: `tail []` throws, whereas `drop 1 []` returns `[]`).",
			strings.TrimSpace(a.file.Slice(listArg.GetSpan())), formatAsArg(a.file, listArg)),
		nil)
}
