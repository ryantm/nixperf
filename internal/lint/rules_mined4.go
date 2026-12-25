package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// maybeWrapLetOrIf wraps a `let ... in ...` or `if ... then ... else ...` expression in parens
// whenever its parent could bind tighter in Nix grammar.
func (a *analyzer) maybeWrapLetOrIf(replacement string) string {
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.BinaryExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.SelectExpr, *nixparse.HasAttrExpr:
		return "(" + replacement + ")"
	}
	return replacement
}

// fuseFilterAttrsPredicates combines inner predicate q (runs first) and outer predicate p (runs second)
// into a single `(k: v: ...)` lambda preserving exact short-circuit order.
func fuseFilterAttrsPredicates(f *nixparse.File, outerPred, innerPred nixparse.Expr) (string, bool) {
	ok1, ov1, obody, outerIsLam := extractTwoArgLambda(outerPred)
	ik1, iv1, ibody, innerIsLam := extractTwoArgLambda(innerPred)

	var kParam, vParam, innerCond, outerCond string
	if innerIsLam && outerIsLam {
		// Same param names (ignoring "_") -> direct reuse!
		if (ik1 == ok1 || ik1 == "_" || ok1 == "_") && (iv1 == ov1 || iv1 == "_" || ov1 == "_") {
			kParam = ik1
			if kParam == "_" && ok1 != "_" {
				kParam = ok1
			}
			vParam = iv1
			if vParam == "_" && ov1 != "_" {
				vParam = ov1
			}
			// Guard: if one side had `_` and the other used a real name that collides with freeVars of the `_` side, bail to fresh.
			if (ik1 == "_" && kParam != "_" && freeVars(ibody)[kParam]) ||
				(ok1 == "_" && kParam != "_" && freeVars(obody)[kParam]) ||
				(iv1 == "_" && vParam != "_" && freeVars(ibody)[vParam]) ||
				(ov1 == "_" && vParam != "_" && freeVars(obody)[vParam]) {
				return fuseFilterAttrsFallback(f, outerPred, innerPred)
			}
			innerCond = strings.TrimSpace(f.Slice(ibody.GetSpan()))
			outerCond = strings.TrimSpace(f.Slice(obody.GetSpan()))
			return fmt.Sprintf("(%s: %s: (%s) && (%s))", kParam, vParam, innerCond, outerCond), true
		}
	}
	return fuseFilterAttrsFallback(f, outerPred, innerPred)
}

func fuseFilterAttrsFallback(f *nixparse.File, outerPred, innerPred nixparse.Expr) (string, bool) {
	used := freeVars(outerPred)
	for k := range freeVars(innerPred) {
		used[k] = true
	}
	k := freshParam("k", used)
	used[k] = true
	v := freshParam("v", used)
	return fmt.Sprintf("(%s: %s: (%s %s %s) && (%s %s %s))",
		k, v,
		formatAsArg(f, innerPred), k, v,
		formatAsArg(f, outerPred), k, v), true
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

// PERF067: `lib.filterAttrs p (lib.filterAttrs q s)` -> single fused `lib.filterAttrs`.
func (a *analyzer) checkFilterAttrsOfFilterAttrs(app *nixparse.AppExpr, fnName string, outerPred, setArg nixparse.Expr) bool {
	_, innerArgs, ok := matchCall(setArg, "filterAttrs")
	if !ok || len(innerArgs) != 2 {
		return false
	}
	fusedPred, ok := fuseFilterAttrsPredicates(a.file, outerPred, innerArgs[0])
	if !ok {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%s %s %s", fnName, fusedPred, formatAsArg(a.file, innerArgs[1])))
	a.emit("PERF067", app.Span,
		"Nested `filterAttrs` allocates two intermediate attrsets and runs `listToAttrs` twice in pure Nix.",
		fmt.Sprintf("Fuse into a single pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested `filterAttrs` into a single `filterAttrs` pass",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF068: `lib.optional` / `lib.optionals` / `lib.optionalAttrs` / `lib.optionalString` inside a traversal loop.
func (a *analyzer) checkOptionalHelperInLoop(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if a.loopDepth == 0 || len(args) != 2 || a.hasOverlappingFix(app.Span) {
		return
	}
	short := shortFnName(fnName)
	switch short {
	case "optional", "optionals", "optionalAttrs", "optionalString":
		if fnName != short && !strings.HasPrefix(fnName, "lib.") && !strings.HasPrefix(fnName, "lists.") &&
			!strings.HasPrefix(fnName, "attrsets.") && !strings.HasPrefix(fnName, "strings.") {
			return
		}
	default:
		return
	}
	// Skip `concatMap (x: lib.optional ...)` and `concatMap (x: lib.optionals cond [ expr ])`
	// which are already handled in one shot by PERF048.
	isSingleOptionals := false
	if short == "optionals" {
		if lst, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr); ok && len(lst.Elems) == 1 {
			isSingleOptionals = true
		}
	}
	if short == "optional" || isSingleOptionals {
		if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" {
			// Check if grandparent of app (parent of pLam) is a concatMap call.
			for i := len(a.parents) - 1; i >= 0; i-- {
				if a.parents[i] == pLam {
					for j := i - 1; j >= 0; j-- {
						if _, isParen := a.parents[j].(*nixparse.ParenExpr); isParen {
							continue
						}
						if gpApp, ok := a.parents[j].(*nixparse.AppExpr); ok {
							if _, cmArgs, ok := matchCall(gpApp, "concatMap"); ok && len(cmArgs) == 2 && nixparse.UnwrapParen(cmArgs[0]) == pLam {
								return
							}
						}
						break
					}
					break
				}
			}
		}
	}

	condSrc := strings.TrimSpace(a.file.Slice(args[0].GetSpan()))
	valSrc := strings.TrimSpace(a.file.Slice(args[1].GetSpan()))
	var ifExpr string
	switch short {
	case "optional":
		ifExpr = fmt.Sprintf("if %s then [ %s ] else [ ]", condSrc, formatAsListElem(a.file, args[1]))
	case "optionals":
		ifExpr = fmt.Sprintf("if %s then %s else [ ]", condSrc, valSrc)
	case "optionalAttrs":
		ifExpr = fmt.Sprintf("if %s then %s else { }", condSrc, valSrc)
	case "optionalString":
		ifExpr = fmt.Sprintf(`if %s then %s else ""`, condSrc, valSrc)
	}
	repl := a.maybeWrapLetOrIf(ifExpr)
	a.emit("PERF068", app.Span,
		fmt.Sprintf("`%s` inside a traversal loop allocates curried closure thunks on every element.", fnName),
		fmt.Sprintf("Replace with inline `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace loop-body `%s` with native `if ... then ... else ...`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF069: redundant 0-1 stage `lib.pipe` or fusable adjacent stages inside `lib.pipe`.
func (a *analyzer) checkPipePatterns(app *nixparse.AppExpr, valArg, stagesArg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(stagesArg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	// Case 1: 0-stage `lib.pipe x [ ]` -> `x`
	if len(lst.Elems) == 0 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(valArg.GetSpan())))
		a.emit("PERF069", app.Span,
			"`lib.pipe x [ ]` invokes pure-Nix `foldl'` on an empty stage list.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove empty `lib.pipe`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	// Case 2: 1-stage `lib.pipe x [ f ]` -> `f x`
	if len(lst.Elems) == 1 {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s %s", formatAsArg(a.file, lst.Elems[0]), formatAsArg(a.file, valArg)))
		a.emit("PERF069", app.Span,
			"`lib.pipe x [ f ]` allocates a 1-element list and runs `foldl'` for a single function call.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Unwrap 1-stage `lib.pipe` into direct function call",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Helper: if fusing the only 2 stages of `lib.pipe val [ s1 s2 ]` produces a single stage `singleStage`,
	// unwrap the entire `lib.pipe` in one shot to `singleStage val` (avoiding a leftover 1-stage pipe!).
	emitStageFusion := func(span nixparse.Span, fusedStage, msg, title string, isSingleStage bool) {
		if isSingleStage && len(lst.Elems) == 2 {
			// fusedStage is wrapped like `(builtins.filter ...)` — apply directly to valArg!
			trimmed := strings.TrimSpace(fusedStage)
			if strings.HasPrefix(trimmed, "(") && strings.HasSuffix(trimmed, ")") {
				trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("%s %s", trimmed, formatAsArg(a.file, valArg)))
			a.emit("PERF069", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), &Fix{
				Title: title,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
			return
		}
		a.emit("PERF069", span, msg, fmt.Sprintf("Fuse into `%s`.", fusedStage), &Fix{
			Title: title,
			Safe:  true,
			Edits: []TextEdit{{Start: span.Start, End: span.End, Replacement: fusedStage}},
		})
	}

	// Case 3: Scan adjacent stage pairs for provably beneficial fusions!
	for i := 0; i+1 < len(lst.Elems); i++ {
		s1 := lst.Elems[i]
		s2 := lst.Elems[i+1]
		span := nixparse.Span{Start: s1.GetSpan().Start, End: s2.GetSpan().End}

		// 3a: `(filter p) (filter q)` -> `(builtins.filter (x: (p x) && (q x)))`
		if _, a1, ok1 := matchCall(s1, "filter"); ok1 && len(a1) == 1 {
			if _, a2, ok2 := matchCall(s2, "filter"); ok2 && len(a2) == 1 {
				fused := fuseFilterPredicates(a.file, a2[0], a1[0])
				emitStageFusion(span, fmt.Sprintf("(builtins.filter %s)", fused),
					"Adjacent `filter` stages in `lib.pipe` allocate an intermediate filtered list.",
					"Fuse adjacent `filter` stages in `lib.pipe`", true)
				i++
				continue
			}
		}

		// 3b: `(filterAttrs p) (filterAttrs q)` -> `(lib.filterAttrs (k: v: (p k v) && (q k v)))`
		if fn1, a1, ok1 := matchCall(s1, "filterAttrs"); ok1 && len(a1) == 1 {
			if _, a2, ok2 := matchCall(s2, "filterAttrs"); ok2 && len(a2) == 1 {
				if fused, ok := fuseFilterAttrsPredicates(a.file, a2[0], a1[0]); ok {
					emitStageFusion(span, fmt.Sprintf("(%s %s)", fn1, fused),
						"Adjacent `filterAttrs` stages in `lib.pipe` allocate two intermediate attrsets in pure Nix.",
						"Fuse adjacent `filterAttrs` stages in `lib.pipe`", true)
					i++
					continue
				}
			}
		}

		// 3c: `unique (filter p)` -> `(builtins.filter p) unique`
		if p1, ok1 := nixparse.StaticCallPath(s1); ok1 && shortFnName(p1) == "unique" {
			if _, a2, ok2 := matchCall(s2, "filter"); ok2 && len(a2) == 1 {
				repl := fmt.Sprintf("%s %s", strings.TrimSpace(a.file.Slice(s2.GetSpan())), strings.TrimSpace(a.file.Slice(s1.GetSpan())))
				emitStageFusion(span, repl,
					"`unique` before `filter` in `lib.pipe` runs O(n^2) deduplication before shrinking the list.",
					"Move `filter` before `unique` in `lib.pipe`", false)
				i++
				continue
			}
		}

		// 3d: `(sort cmp) reverseList` (primitive comparator)
		if _, a1, ok1 := matchCall(s1, "sort"); ok1 && len(a1) == 1 {
			if p2, ok2 := nixparse.StaticCallPath(s2); ok2 && shortFnName(p2) == "reverseList" {
				cmpArg := a1[0]
				var repl string
				if cp, ok := nixparse.StaticCallPath(cmpArg); ok && (cp == "builtins.lessThan" || cp == "lessThan") {
					repl = "(builtins.sort (a: b: a > b))"
				} else if x1, x2, body, ok := extractTwoArgLambda(cmpArg); ok {
					if bin, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr); ok && (bin.Op == nixparse.TokLt || bin.Op == nixparse.TokGt) {
						if (isIdentNamed(bin.Left, x1) && isIdentNamed(bin.Right, x2)) || (isIdentNamed(bin.Left, x2) && isIdentNamed(bin.Right, x1)) {
							flipped := ">"
							if bin.Op == nixparse.TokGt {
								flipped = "<"
							}
							repl = fmt.Sprintf("(builtins.sort (%s: %s: %s %s %s))",
								x1, x2, a.file.Slice(bin.Left.GetSpan()), flipped, a.file.Slice(bin.Right.GetSpan()))
						}
					}
				}
				if repl != "" {
					emitStageFusion(span, repl,
						"`sort` followed by `reverseList` in `lib.pipe` allocates an extra reversed list copy.",
						"Invert `sort` comparator instead of chaining `reverseList` in `lib.pipe`", true)
					i++
					continue
				}
			}
		}

		// 3e: `(mapAttrs (_: v: body)) attrValues` -> `builtins.attrValues (builtins.map (v: body))` (or just `builtins.attrValues` / `builtins.attrNames`)
		if _, a1, ok1 := matchCall(s1, "mapAttrs"); ok1 && len(a1) == 1 {
			if p2, ok2 := nixparse.StaticCallPath(s2); ok2 && shortFnName(p2) == "attrValues" {
				if kParam, vParam, body, ok := extractTwoArgLambda(a1[0]); ok {
					var repl string
					single := false
					if isIdentNamed(body, kParam) {
						repl = "builtins.attrNames"
						single = true
					} else if !usesIdent(body, kParam) {
						if isIdentNamed(body, vParam) {
							repl = "builtins.attrValues"
							single = true
						} else {
							repl = fmt.Sprintf("builtins.attrValues (builtins.map (%s: %s))", vParam, a.file.Slice(body.GetSpan()))
						}
					}
					if repl != "" {
						emitStageFusion(span, repl,
							"`mapAttrs` ignoring key followed by `attrValues` in `lib.pipe` allocates a throwaway attrset.",
							"Eliminate throwaway `mapAttrs` attrset in `lib.pipe`", single)
						i++
						continue
					}
				}
			}
		}

		// 3f: `(map f) flatten` where f is provably 1-level list returning -> `(builtins.concatMap f)`
		if _, a1, ok1 := matchCall(s1, "map"); ok1 && len(a1) == 1 {
			if p2, ok2 := nixparse.StaticCallPath(s2); ok2 && (p2 == "lib.flatten" || p2 == "lib.lists.flatten" || p2 == "flatten") {
				if isProvablyFlatListFn(a1[0]) {
					emitStageFusion(span, fmt.Sprintf("(builtins.concatMap %s)", formatAsArg(a.file, a1[0])),
						"`map` followed by `flatten` in `lib.pipe` runs pure-Nix recursive flattening instead of `builtins.concatMap`.",
						"Fuse `map` + `flatten` in `lib.pipe` into `builtins.concatMap`", true)
					i++
					continue
				}
			}
		}
	}
}

func isProvablyFlatListFn(fnExpr nixparse.Expr) bool {
	if cp, ok := nixparse.StaticCallPath(fnExpr); ok {
		switch shortFnName(cp) {
		case "attrNames", "stringToCharacters":
			return cp == shortFnName(cp) || strings.HasPrefix(cp, "builtins.") || strings.HasPrefix(cp, "lib.")
		}
	}
	if _, spArgs, ok := matchCall(fnExpr, "splitString"); ok && len(spArgs) == 1 {
		return true
	}
	if lam, ok := nixparse.UnwrapParen(fnExpr).(*nixparse.LambdaExpr); ok {
		if bodyList, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.ListExpr); ok && isProvablyFlatList(bodyList) {
			return true
		}
	}
	return false
}

// PERF070: `lib.types.attrsOf lib.types.package` or `lib.types.attrsOf (lib.types.attrsOf ...)`
func (a *analyzer) checkStrictAttrsOf(app *nixparse.AppExpr, fnName string, elemTypeArg nixparse.Expr) {
	if !(fnName == "types.attrsOf" || fnName == "lib.types.attrsOf") {
		return
	}
	if cp, ok := nixparse.StaticCallPath(elemTypeArg); ok && (cp == "types.package" || cp == "lib.types.package" || cp == "package") {
		a.emit("PERF070", app.Span,
			"`types.attrsOf types.package` strictly evaluates every package entry whenever any single key is accessed.",
			"Consider `lib.types.lazyAttrsOf lib.types.package` if entries do not rely on cross-module `mkIf`/`mkMerge`.",
			nil)
		return
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "attrsOf"); ok && len(innerArgs) == 1 &&
		(innerFn == "types.attrsOf" || innerFn == "lib.types.attrsOf" || innerFn == "attrsOf") {
		a.emit("PERF070", app.Span,
			"Nested `types.attrsOf (types.attrsOf ...)` strictly evaluates all inner entries whenever any outer key is accessed.",
			"Consider `lib.types.lazyAttrsOf` to defer evaluation of unused keys.",
			nil)
		return
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "submodule"); ok && len(innerArgs) >= 1 &&
		(innerFn == "types.submodule" || innerFn == "lib.types.submodule" || innerFn == "submodule") {
		a.emit("PERF070", app.Span,
			"`types.attrsOf (types.submodule ...)` strictly evaluates every submodule entry whenever any single key is accessed.",
			"Consider `lib.types.lazyAttrsOf (lib.types.submodule ...)` when entries do not rely on cross-module `mkIf` conditions.",
			nil)
		return
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "submoduleWith"); ok && len(innerArgs) >= 1 &&
		(innerFn == "types.submoduleWith" || innerFn == "lib.types.submoduleWith" || innerFn == "submoduleWith") {
		a.emit("PERF070", app.Span,
			"`types.attrsOf (types.submoduleWith ...)` strictly evaluates every submodule entry whenever any single key is accessed.",
			"Consider `lib.types.lazyAttrsOf (lib.types.submoduleWith ...)` when entries do not rely on cross-module `mkIf` conditions.",
			nil)
	}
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
