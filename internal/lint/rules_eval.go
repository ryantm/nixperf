package lint

// Runtime evaluation & loop optimization rules: hoisting, laziness/strictness, thunks, and callback overhead.

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF157: `lib.min a b` / `lib.max a b` inside a traversal loop with pure atom/select operands.
func (a *analyzer) checkLibMinMaxInLoop(app *nixparse.AppExpr, fnName, short string, lhs, rhs nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == short && a.withDepth == 0 {
		return
	}
	if !isPureAtomOrSimpleSelect(lhs) || !isPureAtomOrSimpleSelect(rhs) {
		return
	}
	op := "<"
	if short == "max" {
		op = ">"
	}
	lSrc := strings.TrimSpace(a.file.Slice(lhs.GetSpan()))
	rSrc := strings.TrimSpace(a.file.Slice(rhs.GetSpan()))
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if %s %s %s then %s else %s", lSrc, op, rSrc, lSrc, rSrc))
	a.emit("PERF157", app.Span,
		fmt.Sprintf("`%s` inside a traversal loop allocates curried closures and thunks on every element.", fnName),
		fmt.Sprintf("Replace with inline `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Inline loop-body `%s` as `if ... then ... else ...`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF159: `lib.hasPrefix "static" s` inside a traversal loop -> `builtins.substring 0 N s == "static"`.
func (a *analyzer) checkLibHasPrefixStaticInLoop(app *nixparse.AppExpr, fnName string, prefArg, strArg nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == "hasPrefix" && a.withDepth == 0 {
		return
	}
	// Avoid interfering with PERF094 eta-reduction if this is the entire body of `x: lib.hasPrefix "p" x`.
	if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" && isIdentNamed(strArg, pLam.Param) {
		return
	}
	pref, ok := evalStaticString(prefArg)
	if !ok || len(pref) == 0 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.substring 0 %d %s == %s",
		len(pref), formatAsArg(a.file, strArg), escapeNixString(pref)))
	a.emit("PERF159", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop allocates curried closures and computes `stringLength` on every element.", fnName, pref),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasPrefix` as `builtins.substring` comparison",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF164: `lib.hasSuffix "lit" s` inside a traversal loop -> `builtins.match ".*<escaped>" s != null`.
func (a *analyzer) checkLibHasSuffixStaticInLoop(app *nixparse.AppExpr, fnName string, sufArg, strArg nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == "hasSuffix" && a.withDepth == 0 {
		return
	}
	// Do not interfere with PERF094 eta-reduction (`x: lib.hasSuffix "lit" x`).
	if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" && isIdentNamed(strArg, pLam.Param) {
		return
	}
	suf, ok := evalStaticString(sufArg)
	if !ok || !(suf != "" && isPlainASCII(suf)) {
		return
	}
	regexLit := escapeNixString(".*" + escapeNixRegex(suf))
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.match %s %s != null", regexLit, formatAsArg(a.file, strArg)))
	a.emit("PERF164", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop allocates curried closures and computes string lengths on every element.", fnName, suf),
		fmt.Sprintf("Replace with native C++ `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasSuffix` as `builtins.match`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF165: `lib.hasInfix "lit" s` inside a traversal loop -> `builtins.match ".*<escaped>.*" "${s}" != null`.
func (a *analyzer) checkLibHasInfixStaticInLoop(app *nixparse.AppExpr, fnName string, infArg, strArg nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == "hasInfix" && a.withDepth == 0 {
		return
	}
	// Do not interfere with PERF094 eta-reduction (`x: lib.hasInfix "lit" x`).
	if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" && isIdentNamed(strArg, pLam.Param) {
		return
	}
	inf, ok := evalStaticString(infArg)
	if !ok || !(inf != "" && isPlainASCII(inf)) {
		return
	}
	regexLit := escapeNixString(".*" + escapeNixRegex(inf) + ".*")
	var target string
	if _, isStr := nixparse.UnwrapParen(strArg).(*nixparse.StringExpr); isStr {
		target = formatAsArg(a.file, strArg)
	} else {
		target = fmt.Sprintf(`"${%s}"`, strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(strArg).GetSpan())))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.match %s %s != null", regexLit, target))
	a.emit("PERF165", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop re-runs `escapeRegex` and allocates curried closures on every element.", fnName, inf),
		fmt.Sprintf("Replace with native C++ `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasInfix` as `builtins.match`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF180: `builtins.elem x [ a b ]` / `[ a b c ]` inside a traversal loop with pure atom/select needle
// -> `x == a || x == b` (eliminates list allocation, thunks, and primop lookup per element).
func (a *analyzer) checkElemTinyLiteralInLoop(app *nixparse.AppExpr, needle, haystack nixparse.Expr) bool {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return false
	}
	if !isPureAtomOrSimpleSelect(needle) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(haystack).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 2 || len(lst.Elems) > 3 {
		return false
	}
	for _, el := range lst.Elems {
		if !isCheapConstValue(el) {
			return false
		}
	}
	nSrc := formatAsEqOperand(a.file, needle)
	clauses := make([]string, len(lst.Elems))
	for i, el := range lst.Elems {
		clauses[i] = fmt.Sprintf("%s == %s", nSrc, formatAsEqOperand(a.file, el))
	}
	repl := a.maybeWrapCompound(strings.Join(clauses, " || "), true)
	a.emit("PERF180", app.Span,
		fmt.Sprintf("`builtins.elem` on a %d-element literal list inside a loop allocates a list and thunks on every iteration.", len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace tiny loop-body `elem` literal list with `||` equality checks",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkTraceInLoop(app *nixparse.AppExpr, fnName string) {
	if a.loopDepth == 0 {
		return
	}
	a.emit("PERF210", app.Span,
		fmt.Sprintf("`%s` inside a traversal loop forces eager debug formatting and stderr I/O on every iteration.", fnName),
		"Remove debug trace calls from hot loops or guard them outside the traversal.",
		nil)
}

// PERF228: Loop-invariant expensive pure computation inside a traversal callback.
func (a *analyzer) checkLoopInvariantExpensiveCall(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if len(a.loopFrames) == 0 || a.withDepth > 0 || a.hasOverlappingFix(app.Span) || a.isInsideLoopInvariantSpan(app.Span) {
		return
	}
	sh := shortFnName(fnName)
	var minArgs int
	switch sh {
	case "filterAttrs", "mapAttrs", "mapAttrsToList", "sort", "splitString", "split", "recursiveUpdate":
		minArgs = 2
	case "unique", "flatten", "mergeAttrsList", "listToAttrs", "toJSON":
		minArgs = 1
	default:
		return
	}
	if len(args) != minArgs {
		return
	}
	// Require canonical builtins./lib. prefix or unambiguous lib name to avoid false positives on user helpers.
	if !(strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") ||
		sh == "filterAttrs" || sh == "mapAttrs" || sh == "mapAttrsToList" || sh == "splitString" ||
		sh == "recursiveUpdate" || sh == "mergeAttrsList" || sh == "listToAttrs" || sh == "toJSON") {
		return
	}
	// Skip trivial empty/constant arguments handled by static-folding rules.
	lastArg := args[len(args)-1]
	if isEmptyList(lastArg) || isEmptyAttrSet(lastArg) {
		return
	}
	if _, ok := staticDoubleQuotedString(lastArg); ok {
		return
	}

	// Collect all free variables of the entire call arguments.
	fvs := make(map[string]bool)
	for _, arg := range args {
		for k := range freeVars(arg) {
			fvs[k] = true
		}
	}
	// Must reference at least one non-builtin/non-lib dynamic variable (otherwise pure constant).
	hasDynamic := false
	for k := range fvs {
		if k != "lib" && k != "builtins" && k != "true" && k != "false" && k != "null" {
			hasDynamic = true
			break
		}
	}
	if !hasDynamic {
		return
	}
	// Ensure ZERO free variables are bound by any active loop callback frame (params or inner locals).
	for _, fr := range a.loopFrames {
		for k := range fvs {
			if fr.bound[k] {
				return
			}
		}
	}

	a.loopInvSpans = append(a.loopInvSpans, app.Span)
	a.emit("PERF228", app.Span,
		fmt.Sprintf("Loop-invariant `%s` inside a traversal callback does not depend on loop parameters and is recomputed on every iteration.", fnName),
		fmt.Sprintf("Hoist `%s ...` into a `let` binding outside the traversal so Nix evaluates it once.", fnName),
		nil)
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
		ifExpr = fmt.Sprintf("if %s then [ %s ] else [ ]", condSrc, formatAsSelectTarget(a.file, args[1]))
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

// Pure total builtins/lib functions safe for eta-reduction `(x: f args... x) -> (f args...)`
// inside map/filter/any/all/concatMap (never throw before receiving the element `x`).
var etaSafeFunctions = map[string]int{
	// 1-arg functions (min 0 pre-applied args)
	"toString":            1,
	"builtins.toString":   1,
	"isString":            1,
	"builtins.isString":   1,
	"isAttrs":             1,
	"builtins.isAttrs":    1,
	"isList":              1,
	"builtins.isList":     1,
	"isInt":               1,
	"builtins.isInt":      1,
	"isBool":              1,
	"builtins.isBool":     1,
	"isFunction":          1,
	"builtins.isFunction": 1,
	"isNull":              1,
	"builtins.isNull":     1,
	"isPath":              1,
	"builtins.isPath":     1,
	"isFloat":             1,
	"builtins.isFloat":    1,
	"attrNames":           1,
	"builtins.attrNames":  1,
	"attrValues":          1,
	"builtins.attrValues": 1,
	"baseNameOf":          1,
	"builtins.baseNameOf": 1,
	"dirOf":               1,
	"builtins.dirOf":      1,
	"length":              1,
	"builtins.length":     1,
	"head":                1,
	"builtins.head":       1,
	"tail":                1,
	"builtins.tail":       1,
	"toJSON":              1,
	"builtins.toJSON":     1,
	"fromJSON":            1,
	"builtins.fromJSON":   1,
	"lib.isDerivation":    1,
	"isDerivation":        1,
	"lib.toLower":         1,
	"lib.strings.toLower": 1,
	"lib.toUpper":         1,
	"lib.strings.toUpper": 1,
	// 2-arg functions (1 pre-applied invariant arg)
	"lib.hasPrefix":            2,
	"lib.strings.hasPrefix":    2,
	"hasPrefix":                2,
	"lib.hasSuffix":            2,
	"lib.strings.hasSuffix":    2,
	"hasSuffix":                2,
	"lib.removePrefix":         2,
	"lib.strings.removePrefix": 2,
	"removePrefix":             2,
	"lib.removeSuffix":         2,
	"lib.strings.removeSuffix": 2,
	"removeSuffix":             2,
	"lib.hasInfix":             2,
	"lib.strings.hasInfix":     2,
	"hasInfix":                 2,
	"lib.splitString":          2,
	"lib.strings.splitString":  2,
	"splitString":              2,
	"builtins.match":           2,
	"builtins.split":           2,
	// 3-arg functions (2 pre-applied invariant args)
	"builtins.replaceStrings": 3,
	"replaceStrings":          3,
}

func isStaticSafePreArg(e nixparse.Expr) bool {
	switch u := nixparse.UnwrapParen(e).(type) {
	case *nixparse.StringExpr:
		_, ok := u.StaticString()
		return ok
	case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.PathExpr:
		return true
	case *nixparse.ListExpr:
		for _, el := range u.Elems {
			if !isStaticSafePreArg(el) {
				return false
			}
		}
		return true
	case *nixparse.Ident:
		return u.Name == "true" || u.Name == "false" || u.Name == "null"
	}
	return false
}

// PERF094: Eta-reducible loop callbacks:
//   - `map/filter/any/all/concatMap (x: lib.hasPrefix "foo" x) xs` -> `builtins.filter (lib.hasPrefix "foo") xs`
//   - `map (x: builtins.toString x) xs` -> `builtins.map builtins.toString xs`
//   - `map (x: builtins.elemAt x 0) xs` -> `builtins.map builtins.head xs`
func (a *analyzer) checkEtaReducibleLoopCallback(app *nixparse.AppExpr, fnName string, cbArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(cbArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	body := nixparse.UnwrapParen(lam.Body)
	bodyApp, ok := body.(*nixparse.AppExpr)
	if !ok {
		return
	}
	innerFn, innerArgs := nixparse.FlattenApp(bodyApp)
	innerName, ok := nixparse.StaticCallPath(innerFn)
	if !ok || len(innerArgs) == 0 {
		return
	}

	// Special case: `map (x: builtins.elemAt x 0) xs` -> `builtins.map builtins.head xs`
	if shortFnName(fnName) == "map" && isBuiltinOrLib(innerName, "elemAt") && len(innerArgs) == 2 &&
		isIdentNamed(innerArgs[0], lam.Param) && isIntLitValue(innerArgs[1], "0") {
		repl := a.maybeWrapExpr("builtins.map builtins.head " + formatAsArg(a.file, listArg))
		a.emit("PERF094", app.Span,
			"`map (x: elemAt x 0) xs` allocates a wrapper closure per element instead of passing `builtins.head` directly.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `map (x: elemAt x 0)` with `builtins.map builtins.head`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	arity, known := etaSafeFunctions[innerName]
	if !known || len(innerArgs) != arity {
		return
	}
	// Last argument must be the lambda parameter `x`, and `x` must not appear in any preceding argument.
	if !isIdentNamed(innerArgs[len(innerArgs)-1], lam.Param) {
		return
	}
	for _, pre := range innerArgs[:len(innerArgs)-1] {
		if usesIdent(pre, lam.Param) || !isStaticSafePreArg(pre) {
			return
		}
	}

	// Build eta-reduced callback expression.
	var reducedCb string
	if len(innerArgs) == 1 {
		reducedCb = innerName
	} else {
		var parts []string
		parts = append(parts, innerName)
		for _, pre := range innerArgs[:len(innerArgs)-1] {
			parts = append(parts, formatAsArg(a.file, pre))
		}
		reducedCb = "(" + strings.Join(parts, " ") + ")"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s %s %s", shortFnName(fnName), reducedCb, formatAsArg(a.file, listArg)))
	a.emit("PERF094", app.Span,
		fmt.Sprintf("Lambda `(%s: %s ... %s)` inside `%s` re-applies invariant arguments and allocates a closure per element.", lam.Param, innerName, lam.Param, shortFnName(fnName)),
		fmt.Sprintf("Eta-reduce / partially apply once: `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Eta-reduce `(%s: %s ... %s)` to `%s`", lam.Param, innerName, lam.Param, reducedCb),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF095: Single-attribute `inherit (expr) a;` inside a traversal loop allocates an extra Env + thunk.
func (a *analyzer) checkSingleAttrInheritFromInLoop(ib *nixparse.InheritBinding) {
	if a.loopDepth == 0 || ib.From == nil || len(ib.Attrs) != 1 || ib.Attrs[0].IsDynamic {
		return
	}
	attrName := ib.Attrs[0].Static
	if attrName == "" {
		return
	}
	fromSrc := formatAsSelectTarget(a.file, ib.From)
	keySrc := formatNixAttrSegment(attrName)
	repl := fmt.Sprintf("%s = %s.%s;", keySrc, fromSrc, keySrc)
	a.emit("PERF095", ib.Span,
		fmt.Sprintf("Single-attribute `inherit (...) %s;` inside a loop allocates an extra `Env` frame and thunk per iteration.", attrName),
		fmt.Sprintf("Replace with direct selection `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace single `inherit (...) %s;` with `%s = ...`", attrName, attrName),
			Safe:  true,
			Edits: []TextEdit{{Start: ib.Span.Start, End: ib.Span.End, Replacement: repl}},
		})
}

// PERF101: `builtins.sort (a: b: a < b)` bypasses C++ Nix's `prim_lessThan` fast path.
func (a *analyzer) checkSortLambdaLessThan(app *nixparse.AppExpr, cmpArg nixparse.Expr) {
	// Skip when wrapped in `reverseList (...)` so PERF052 handles the whole expression cleanly.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, rArgs, ok := matchCall(pApp, "reverseList"); ok && len(rArgs) == 1 && nixparse.UnwrapParen(rArgs[0]) == app {
			return
		}
	}
	aParam, bParam, body, ok := extractTwoArgLambda(cmpArg)
	if !ok || aParam == bParam || aParam == "_" || bParam == "_" {
		return
	}
	body = nixparse.UnwrapParen(body)
	matched := false
	switch bn := body.(type) {
	case *nixparse.BinaryExpr:
		if bn.Op == nixparse.TokLt && isIdentNamed(bn.Left, aParam) && isIdentNamed(bn.Right, bParam) {
			matched = true
		}
	case *nixparse.AppExpr:
		if fn, args := nixparse.FlattenApp(bn); len(args) == 2 {
			if name, ok := nixparse.StaticCallPath(fn); ok && (name == "lessThan" || name == "builtins.lessThan") {
				if isIdentNamed(args[0], aParam) && isIdentNamed(args[1], bParam) {
					matched = true
				}
			}
		}
	}
	if !matched {
		return
	}
	a.emit("PERF101", cmpArg.GetSpan(),
		"`sort (a: b: a < b)` allocates two closure `Env` frames per O(n log n) comparison and misses C++ Nix's `prim_lessThan` fast path.",
		"Pass `builtins.lessThan` directly as the comparator.",
		&Fix{
			Title: "Replace `(a: b: a < b)` comparator with `builtins.lessThan`",
			Safe:  true,
			Edits: []TextEdit{{Start: cmpArg.GetSpan().Start, End: cmpArg.GetSpan().End, Replacement: "builtins.lessThan"}},
		})
}

func isStaticFnRef(e nixparse.Expr) bool {
	_, ok := nixparse.StaticCallPath(e)
	return ok
}

// PERF104: Inline attrset literal dispatch `{ a = ...; b = ...; }.${x}` inside a lambda or loop.
func (a *analyzer) checkInlineAttrSetDispatch(sel *nixparse.SelectExpr) {
	if a.innerLambdaDepth == 0 && a.loopDepth == 0 {
		return
	}
	as, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) < 2 {
		return
	}
	hasDyn := false
	for _, seg := range sel.Path {
		if seg.IsDynamic {
			hasDyn = true
			break
		}
	}
	if !hasDyn {
		return
	}
	a.emit("PERF104", sel.Span,
		"Indexing an inline attrset literal dynamically (`{ ... }.${x}`) inside a lambda/loop allocates a fresh attrset and thunks on every invocation.",
		"Hoist the static lookup table to an outer `let` binding, or replace with an `if`/`else if` chain when branch bodies depend on lambda arguments.",
		nil)
}

// PERF106: Empty `let in expr` allocates an unused `Env` frame (and misses `env1AllocCache`).
func (a *analyzer) checkEmptyLetIn(le *nixparse.LetExpr) {
	if len(le.Bindings) != 0 || le.Body == nil {
		return
	}
	var fix *Fix
	header := a.file.Src[le.Span.Start:le.Body.GetSpan().Start]
	hasComment := strings.Contains(string(header), "#") || strings.Contains(string(header), "/*")
	bodyText := strings.TrimSpace(a.file.Slice(le.Body.GetSpan()))
	repl := bodyText
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.BinaryExpr, *nixparse.HasAttrExpr:
		switch le.Body.(type) {
		case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
			*nixparse.PathExpr, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.ParenExpr:
		default:
			repl = "(" + bodyText + ")"
		}
	}
	if !hasComment {
		fix = &Fix{
			Title: "Remove empty `let in` wrapper",
			Safe:  true,
			Edits: []TextEdit{{Start: le.Span.Start, End: le.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF106", le.Span,
		"Empty `let in expr` allocates a zero-slot `Env` frame on every evaluation (missing C++ Nix's size-1 `env1AllocCache`).",
		"Remove the empty `let in` wrapper.",
		fix)
}

// PERF107: `builtins.deepSeq` inside a fold re-traverses the entire accumulator in O(n^2 log n).
func (a *analyzer) checkDeepSeqInFold(app *nixparse.AppExpr) {
	if a.foldDepth == 0 {
		return
	}
	a.emit("PERF107", app.Span,
		"`builtins.deepSeq` inside a fold re-walks the entire accumulator graph with a fresh `std::set` on every iteration (O(n^2 log n)).",
		"Use `builtins.seq` on only the newly updated scalar/field inside the fold step, or move `builtins.deepSeq` outside the fold.",
		nil)
}

// PERF109: `builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers.
func (a *analyzer) checkTryEvalInLoop(app *nixparse.AppExpr) {
	if a.loopDepth == 0 {
		return
	}
	a.emit("PERF109", app.Span,
		"`builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers (`ExceptionRef`) on every caught failure.",
		"Replace exception-driven control flow with explicit guards (`?`, `or`, `builtins.isAttrs`, `builtins.isNull`) where possible.",
		nil)
}

// PERF111: Multi-dynamic attrset literal triggers O(K * (S + K) log(S + K)) repeated sorting in `ExprAttrs::eval`.
func (a *analyzer) checkMultiDynamicAttrSet(as *nixparse.AttrSetExpr) {
	if as.Legacy {
		return
	}
	dynCount := 0
	staticCount := 0
	for _, b := range as.Bindings {
		if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) > 0 {
			if ab.Path[0].IsDynamic {
				dynCount++
			} else {
				staticCount++
			}
		} else {
			staticCount++
		}
	}
	if dynCount >= 6 || (dynCount >= 3 && staticCount+dynCount >= 10) {
		a.emit("PERF111", as.Span,
			fmt.Sprintf("Attrset literal mixes %d dynamic keys with %d static keys, triggering O(K * (S + K) log(S + K)) re-sorting on legacy C++ Nix (< 2.24)/Lix.", dynCount, staticCount),
			"On legacy Nix/Lix, hoist the static base; on modern Nix (>= 2.24) and `iets`, keep the literal (avoid rewriting to `builtins.listToAttrs`, which increases allocations by +96%–148%).",
			nil)
	}
}

// PERF112: Repeated `lib.*` attribute lookups inside a loop callback lambda.
func (a *analyzer) checkUnhoistedLibSelectsInCallback(cb nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(cb).(*nixparse.LambdaExpr)
	if !ok {
		return
	}
	// If the lambda itself binds `lib`, don't flag.
	if lam.Param == "lib" {
		return
	}
	for _, fm := range lam.Formals {
		if fm.Name == "lib" {
			return
		}
	}
	libSelects := 0
	deepLibSelects := 0
	seen := make(map[string]bool)
	nixparse.Walk(lam.Body, func(e nixparse.Expr) bool {
		sel, ok := e.(*nixparse.SelectExpr)
		if !ok || sel.Default != nil {
			return true
		}
		if id, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.Ident); ok && id.Name == "lib" && len(sel.Path) >= 1 && !sel.Path[0].IsDynamic {
			libSelects++
			key := "lib." + sel.Path[0].Static
			if len(sel.Path) >= 2 && !sel.Path[1].IsDynamic {
				deepLibSelects++
				key += "." + sel.Path[1].Static
			}
			seen[key] = true
			return false
		}
		return true
	})
	if libSelects >= 3 || deepLibSelects >= 2 {
		a.emit("PERF112", lam.Span,
			fmt.Sprintf("Loop callback performs %d repeated `lib.*` attribute lookups (%d distinct) on every element.", libSelects, len(seen)),
			"Hoist the functions once into lexical scope outside the loop using `let inherit (lib) ...; in` (turns repeated binary searches into O(1) lexical slot accesses).",
			nil)
	}
}

// PERF115: `builtins.foldl' (a: b: a + b) 0 xs` -> `builtins.foldl' builtins.add 0 xs` (and `*` -> `builtins.mul`).
func (a *analyzer) checkFoldlLambdaArith(app *nixparse.AppExpr, fnName string, opArg, initArg nixparse.Expr) {
	short := shortFnName(fnName)
	if short != "foldl'" {
		return
	}
	aParam, bParam, body, ok := extractTwoArgLambda(opArg)
	if !ok || aParam == bParam || aParam == "_" || bParam == "_" {
		return
	}
	bn, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr)
	if !ok || (bn.Op != nixparse.TokPlus && bn.Op != nixparse.TokStar) {
		return
	}
	sameOrder := isIdentNamed(bn.Left, aParam) && isIdentNamed(bn.Right, bParam)
	swapOrder := isIdentNamed(bn.Left, bParam) && isIdentNamed(bn.Right, aParam)
	if !sameOrder && !swapOrder {
		return
	}
	builtinOp := "builtins.mul"
	if bn.Op == nixparse.TokPlus {
		// `+` is overloaded for strings and paths, so require an integer or float initial accumulator.
		switch nixparse.UnwrapParen(initArg).(type) {
		case *nixparse.IntLit, *nixparse.FloatLit:
		default:
			return
		}
		builtinOp = "builtins.add"
	}
	a.emit("PERF115", opArg.GetSpan(),
		fmt.Sprintf("`foldl'` with arithmetic lambda allocates two closure `Env` frames per element instead of using C++ `%s` directly.", builtinOp),
		fmt.Sprintf("Pass `%s` directly to `builtins.foldl'`.", builtinOp),
		&Fix{
			Title: fmt.Sprintf("Replace arithmetic fold lambda with `%s`", builtinOp),
			Safe:  true,
			Edits: []TextEdit{{Start: opArg.GetSpan().Start, End: opArg.GetSpan().End, Replacement: builtinOp}},
		})
}

// PERF130: `lib.compareLists lib.compare a b <op> 0` -> `a <op> b` (and advisory on bare `lib.compareLists lib.compare`).
func (a *analyzer) checkCompareListsZeroCmp(b *nixparse.BinaryExpr) bool {
	checkSide := func(cmpSide, zeroSide nixparse.Expr, op nixparse.TokenKind) bool {
		if !isIntLitValue(zeroSide, "0") {
			return false
		}
		_, clArgs, ok := matchCall(cmpSide, "compareLists")
		if !ok || len(clArgs) != 3 {
			return false
		}
		cmpFn, ok := nixparse.StaticCallPath(clArgs[0])
		if !ok || shortFnName(cmpFn) != "compare" {
			return false
		}
		var opStr string
		switch op {
		case nixparse.TokLt:
			opStr = "<"
		case nixparse.TokGt:
			opStr = ">"
		case nixparse.TokLeq:
			opStr = "<="
		case nixparse.TokGeq:
			opStr = ">="
		case nixparse.TokEq:
			opStr = "=="
		case nixparse.TokNeq:
			opStr = "!="
		default:
			return false
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("%s %s %s",
			formatAsEqOperand(a.file, clArgs[1]), opStr, formatAsEqOperand(a.file, clArgs[2])))
		a.emit("PERF130", b.Span,
			"`lib.compareLists lib.compare a b` compares lists recursively in pure Nix using O(n^2) `tail` copies instead of native C++ list comparison.",
			fmt.Sprintf("Replace with native `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Replace `lib.compareLists lib.compare` comparison with native `%s`", opStr),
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

func (a *analyzer) checkCompareListsCall(app *nixparse.AppExpr, cmpArg nixparse.Expr) {
	cmpFn, ok := nixparse.StaticCallPath(cmpArg)
	if !ok || shortFnName(cmpFn) != "compare" {
		return
	}
	// Skip if directly compared against 0 (handled with auto-fix by checkCompareListsZeroCmp).
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		switch pBin.Op {
		case nixparse.TokLt, nixparse.TokGt, nixparse.TokLeq, nixparse.TokGeq, nixparse.TokEq, nixparse.TokNeq:
			if (nixparse.UnwrapParen(pBin.Left) == app && isIntLitValue(pBin.Right, "0")) ||
				(nixparse.UnwrapParen(pBin.Right) == app && isIntLitValue(pBin.Left, "0")) {
				return
			}
		}
	}
	a.emit("PERF130", app.Span,
		"`lib.compareLists lib.compare` runs O(n^2) pure-Nix `tail` recursion instead of native C++ lexicographical list comparison.",
		"Compare lists directly with `<`, `>`, `<=`, `>=`, `==`, or `!=` (99.5%–100% fewer GC allocations).",
		nil)
}
