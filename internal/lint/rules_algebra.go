package lint

// Algebraic simplification rules: PERF076 identities, empty-input folds, optional* chains, lib.pipe, and combinators.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF141: `if lib.hasPrefix p s then lib.removePrefix p s else s` -> `lib.removePrefix p s`
// (and `hasSuffix`/`removeSuffix`).
func (a *analyzer) checkIfHasPrefixSuffixRemove(ie *nixparse.IfExpr) {
	cApp, ok := nixparse.UnwrapParen(ie.Cond).(*nixparse.AppExpr)
	if !ok {
		return
	}
	cfn, cargs := nixparse.FlattenApp(cApp)
	cname, ok := nixparse.StaticCallPath(cfn)
	if !ok || len(cargs) != 2 {
		return
	}
	csh := shortFnName(cname)
	var wantRem string
	switch csh {
	case "hasPrefix":
		wantRem = "removePrefix"
	case "hasSuffix":
		wantRem = "removeSuffix"
	default:
		return
	}
	tApp, ok := nixparse.UnwrapParen(ie.Then).(*nixparse.AppExpr)
	if !ok {
		return
	}
	tfn, targs := nixparse.FlattenApp(tApp)
	tname, ok := nixparse.StaticCallPath(tfn)
	if !ok || shortFnName(tname) != wantRem || len(targs) != 2 {
		return
	}
	// Require identical prefix/suffix arg and target string arg across condition, then, and else.
	p1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(cargs[0]).GetSpan()))
	p2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(targs[0]).GetSpan()))
	s1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(cargs[1]).GetSpan()))
	s2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(targs[1]).GetSpan()))
	eSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(ie.Else).GetSpan()))
	if p1 == "" || p1 != p2 || s1 == "" || s1 != s2 || s1 != eSrc {
		return
	}
	if !isPureAtomOrSimpleSelect(cargs[1]) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(tApp.Span)))
	a.emit("PERF141", ie.Span,
		fmt.Sprintf("`if %s p s then %s p s else s` checks the prefix/suffix twice because `%s` already returns `s` unchanged on mismatch.", cname, tname, tname),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` guard before `%s`", csh, wantRem),
			Safe:  true,
			Edits: []TextEdit{{Start: ie.Span.Start, End: ie.Span.End, Replacement: repl}},
		})
}

// PERF142: `if builtins.hasAttr k s then builtins.getAttr k s else default` -> `s.${k} or default`.
func (a *analyzer) checkIfHasAttrGetAttrElse(ie *nixparse.IfExpr) {
	_, haArgs, ok := matchCall(ie.Cond, "hasAttr")
	if !ok || len(haArgs) != 2 {
		return
	}
	_, gaArgs, ok := matchCall(ie.Then, "getAttr")
	if !ok || len(gaArgs) != 2 {
		return
	}
	k1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(haArgs[0]).GetSpan()))
	k2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(gaArgs[0]).GetSpan()))
	s1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(haArgs[1]).GetSpan()))
	s2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(gaArgs[1]).GetSpan()))
	if k1 == "" || k1 != k2 || s1 == "" || s1 != s2 {
		return
	}
	if !isPureAtomOrSimpleSelect(haArgs[1]) {
		return
	}
	target := formatAsSelectTarget(a.file, haArgs[1])
	var attrSeg string
	if staticKey, ok := nixparse.StaticString(haArgs[0]); ok {
		attrSeg = formatNixAttrSegment(staticKey)
	} else {
		attrSeg = fmt.Sprintf("${%s}", k1)
	}
	// In Nix grammar `s.k or default`, the RHS of `or` has `expr_select` precedence, so wrap non-atomic defaults!
	defSrc := formatAsArg(a.file, ie.Else)
	repl := a.maybeWrapExpr(fmt.Sprintf("%s.%s or %s", target, attrSeg, defSrc))
	a.emit("PERF142", ie.Span,
		"`if builtins.hasAttr k s then builtins.getAttr k s else default` performs two attribute lookups instead of one native `or` selection.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `if hasAttr ... then getAttr ... else ...` with `s.${k} or default`",
			Safe:  true,
			Edits: []TextEdit{{Start: ie.Span.Start, End: ie.Span.End, Replacement: repl}},
		})
}

// PERF144: `lib.toList` applied to a literal list `[ ... ]` or provably non-list literal.
func (a *analyzer) checkLibToListKnownType(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "toList" && a.withDepth == 0 {
		return
	}
	u := nixparse.UnwrapParen(arg)
	switch u.(type) {
	case *nixparse.ListExpr:
		repl := strings.TrimSpace(a.file.Slice(u.GetSpan()))
		a.emit("PERF144", app.Span,
			"`lib.toList [ ... ]` calls pure-Nix `isList` on a value that is already a list literal.",
			fmt.Sprintf("Remove the redundant `lib.toList`: `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.toList` on list literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case *nixparse.AttrSetExpr, *nixparse.StringExpr, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.PathExpr:
		repl := "[ " + formatAsSelectTarget(a.file, u) + " ]"
		a.emit("PERF144", app.Span,
			"`lib.toList` on a provably non-list literal invokes pure-Nix `isList` branching instead of a singleton list literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `lib.toList` on non-list literal with `[ ... ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF145: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` with constant `true`/`false`.
func (a *analyzer) checkOptionalConstBool(app *nixparse.AppExpr, fnName, short string, condArg, bodyArg nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	var isTrue bool
	if isIdentNamed(condArg, "true") {
		isTrue = true
	} else if isIdentNamed(condArg, "false") {
		isTrue = false
	} else {
		return false
	}
	var repl string
	if !isTrue {
		switch short {
		case "optional", "optionals":
			repl = "[ ]"
		case "optionalAttrs":
			repl = "{ }"
		case "optionalString":
			repl = `""`
		}
	} else {
		switch short {
		case "optional":
			repl = "[ " + formatAsSelectTarget(a.file, bodyArg) + " ]"
		case "optionals", "optionalAttrs", "optionalString":
			repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(bodyArg).GetSpan())))
		}
	}
	a.emit("PERF145", app.Span,
		fmt.Sprintf("`%s %v ...` invokes a curried pure-Nix conditional wrapper on a constant boolean.", fnName, isTrue),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s %v`", short, isTrue),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF149: Adjacent `lib.optionalAttrs c { a = 1; } // lib.optionalAttrs c { b = 2; }`
// (including inside longer `//` chains) with identical condition `c` and disjoint plain static attrsets.
func (a *analyzer) checkChainedSameCondOptionalAttrs(b *nixparse.BinaryExpr) {
	// Only inspect outermost `//` chain so we emit once per chain.
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pBin.Op == nixparse.TokUpdate {
		return
	}
	// Flatten left-associative `//` operands.
	var operands []nixparse.Expr
	var flatten func(e nixparse.Expr)
	flatten = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		u := nixparse.UnwrapParen(e)
		if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokUpdate {
			flatten(bin.Left)
			flatten(bin.Right)
			return
		}
		operands = append(operands, e)
	}
	flatten(b)
	if len(operands) < 2 {
		return
	}

	type optItem struct {
		fnName string
		cond   nixparse.Expr
		condK  string
		as     *nixparse.AttrSetExpr
	}
	parseOpt := func(op nixparse.Expr) (optItem, bool) {
		fnName, optArgs, ok := matchCall(op, "optionalAttrs")
		if !ok || len(optArgs) != 2 {
			return optItem{}, false
		}
		if fnName != "optionalAttrs" && fnName != "lib.optionalAttrs" &&
			fnName != "lib.attrsets.optionalAttrs" && fnName != "attrsets.optionalAttrs" {
			return optItem{}, false
		}
		// Skip constant true/false conditions (already handled by PERF145).
		if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
			return optItem{}, false
		}
		as, ok := isPlainDisjointStaticAttrSet(optArgs[1])
		if !ok {
			return optItem{}, false
		}
		condK, ok := normalizedCondKey(a.file, optArgs[0])
		if !ok {
			return optItem{}, false
		}
		return optItem{fnName: fnName, cond: optArgs[0], condK: condK, as: as}, true
	}

	mergedAny := false
	var outParts []string
	i := 0
	for i < len(operands) {
		if item0, ok := parseOpt(operands[i]); ok {
			j := i + 1
			seenKeys := make(map[string]bool)
			var bindings []string
			for _, bd := range item0.as.Bindings {
				ab := bd.(*nixparse.AttrBinding)
				seenKeys[ab.Path[0].Static] = true
				bindings = append(bindings, strings.TrimSpace(a.file.Slice(ab.Span)))
			}
			for j < len(operands) {
				itemN, ok := parseOpt(operands[j])
				if !ok || itemN.condK != item0.condK {
					break
				}
				conflict := false
				for _, bd := range itemN.as.Bindings {
					ab := bd.(*nixparse.AttrBinding)
					if seenKeys[ab.Path[0].Static] {
						conflict = true
						break
					}
				}
				if conflict {
					break
				}
				for _, bd := range itemN.as.Bindings {
					ab := bd.(*nixparse.AttrBinding)
					seenKeys[ab.Path[0].Static] = true
					bindings = append(bindings, strings.TrimSpace(a.file.Slice(ab.Span)))
				}
				j++
			}
			if j-i >= 2 {
				mergedAny = true
				outParts = append(outParts, fmt.Sprintf("%s %s { %s }",
					item0.fnName, formatAsArg(a.file, item0.cond), strings.Join(bindings, " ")))
				i = j
				continue
			}
		}
		outParts = append(outParts, strings.TrimSpace(a.file.Slice(operands[i].GetSpan())))
		i++
	}
	if !mergedAny {
		return
	}
	repl := strings.Join(outParts, " // ")
	a.emit("PERF149", b.Span,
		"Adjacent `optionalAttrs` calls guarded by the same condition evaluate the condition repeatedly and allocate intermediate attrsets with `//`.",
		fmt.Sprintf("Merge into one `optionalAttrs`: `%s`.", repl),
		&Fix{
			Title: "Merge adjacent same-condition `optionalAttrs` updates",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
}

func isIdempotentLibCall(fnName, short string, withDepth int) bool {
	switch short {
	case "flatten":
		return fnName == "lib.flatten" || fnName == "lib.lists.flatten" || fnName == "lists.flatten" ||
			(fnName == "flatten" && withDepth > 0)
	case "toLower":
		return fnName == "lib.toLower" || fnName == "lib.strings.toLower" || fnName == "strings.toLower" ||
			(fnName == "toLower" && withDepth > 0)
	case "toUpper":
		return fnName == "lib.toUpper" || fnName == "lib.strings.toUpper" || fnName == "strings.toUpper" ||
			(fnName == "toUpper" && withDepth > 0)
	case "trim":
		return fnName == "lib.trim" || fnName == "lib.strings.trim" || fnName == "strings.trim" ||
			(fnName == "trim" && withDepth > 0)
	case "cleanSource":
		return fnName == "lib.cleanSource" || fnName == "lib.sources.cleanSource" || fnName == "sources.cleanSource" ||
			(fnName == "cleanSource" && withDepth > 0)
	}
	return false
}

// PERF150: Redundant double idempotent calls (`lib.flatten (lib.flatten x)`, `lib.toLower (lib.toLower s)`,
// `lib.toUpper (lib.toUpper s)`, `lib.trim (lib.trim s)`, `lib.cleanSource (lib.cleanSource p)`).
func (a *analyzer) checkDoubleIdempotentCall(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if !isIdempotentLibCall(fnName, short, a.withDepth) {
		return
	}
	// Skip inner call if parent is already the same idempotent call (outermost collapses entire stack cleanly).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, short); ok && len(pArgs) == 1 &&
			nixparse.UnwrapParen(pArgs[0]) == app && isIdempotentLibCall(pFn, short, a.withDepth) {
			return
		}
	}
	innerFn, innerArgs, ok := matchCall(arg, short)
	if !ok || len(innerArgs) != 1 || !isIdempotentLibCall(innerFn, short, a.withDepth) {
		return
	}
	// Peel arbitrary nesting depth down to the innermost matching call.
	innermost := nixparse.UnwrapParen(arg)
	curArg := innerArgs[0]
	for {
		nFn, nArgs, ok := matchCall(curArg, short)
		if !ok || len(nArgs) != 1 || !isIdempotentLibCall(nFn, short, a.withDepth) {
			break
		}
		innermost = nixparse.UnwrapParen(curArg)
		curArg = nArgs[0]
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(innermost.GetSpan())))
	a.emit("PERF150", app.Span,
		fmt.Sprintf("Nested `%s (%s ...)` repeats an idempotent pure-Nix traversal and allocates redundant intermediate values.", fnName, innerFn),
		fmt.Sprintf("Remove the redundant outer call: `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant nested `%s` call", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF153: `lib.flip f a b` -> `f b a` (and `lib.flip f a b c...` -> `f b a c...`).
func (a *analyzer) checkLibFlip(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if fnName == "flip" && a.withDepth == 0 {
		return
	}
	if len(args) < 3 || a.hasOverlappingFix(app.Span) {
		return
	}
	parts := make([]string, 0, len(args))
	parts = append(parts, formatAsArg(a.file, args[0]), formatAsArg(a.file, args[2]), formatAsArg(a.file, args[1]))
	for _, extra := range args[3:] {
		parts = append(parts, formatAsArg(a.file, extra))
	}
	repl := a.maybeWrapExpr(strings.Join(parts, " "))
	a.emit("PERF153", app.Span,
		fmt.Sprintf("Fully applied `%s f a b` allocates 3 curried closures and `Env` frames just to swap two arguments.", fnName),
		fmt.Sprintf("Apply directly: `%s`.", repl),
		&Fix{
			Title: "Inline fully applied `lib.flip`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF154: `lib.id x` -> `x` and `lib.const x y` -> `x`.
func (a *analyzer) checkLibIdOrConst(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if short == "id" && len(args) == 1 {
		repl := strings.TrimSpace(a.file.Slice(args[0].GetSpan()))
		a.emit("PERF154", app.Span,
			fmt.Sprintf("`%s x` invokes a pure-Nix identity function wrapper instead of using `x` directly.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.id` call",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if short == "const" && len(args) == 2 {
		repl := strings.TrimSpace(a.file.Slice(args[0].GetSpan()))
		a.emit("PERF154", app.Span,
			fmt.Sprintf("`%s x y` invokes a curried pure-Nix constant combinator just to return `x`.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Inline fully applied `lib.const`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF155: Adjacent `lib.optionals c [ a ... ] ++ lib.optionals c [ b ... ]` with identical condition `c`.
func (a *analyzer) checkChainedSameCondOptionals(b *nixparse.BinaryExpr) {
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pBin.Op == nixparse.TokConcat {
		return
	}
	var operands []nixparse.Expr
	var flatten func(e nixparse.Expr)
	flatten = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		u := nixparse.UnwrapParen(e)
		if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokConcat {
			flatten(bin.Left)
			flatten(bin.Right)
			return
		}
		operands = append(operands, e)
	}
	flatten(b)
	if len(operands) < 2 {
		return
	}

	type optListItem struct {
		fnName string
		cond   nixparse.Expr
		condK  string
		lst    *nixparse.ListExpr
	}
	parseOpt := func(op nixparse.Expr) (optListItem, bool) {
		fnName, optArgs, ok := matchCall(op, "optionals")
		if !ok || len(optArgs) != 2 {
			return optListItem{}, false
		}
		if fnName != "optionals" && fnName != "lib.optionals" &&
			fnName != "lib.lists.optionals" && fnName != "lists.optionals" {
			return optListItem{}, false
		}
		if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
			return optListItem{}, false
		}
		lst, ok := nixparse.UnwrapParen(optArgs[1]).(*nixparse.ListExpr)
		if !ok {
			return optListItem{}, false
		}
		condK, ok := normalizedCondKey(a.file, optArgs[0])
		if !ok {
			return optListItem{}, false
		}
		return optListItem{fnName: fnName, cond: optArgs[0], condK: condK, lst: lst}, true
	}

	mergedAny := false
	var outParts []string
	i := 0
	for i < len(operands) {
		if item0, ok := parseOpt(operands[i]); ok {
			j := i + 1
			var elems []string
			for _, el := range item0.lst.Elems {
				elems = append(elems, strings.TrimSpace(a.file.Slice(el.GetSpan())))
			}
			for j < len(operands) {
				itemN, ok := parseOpt(operands[j])
				if !ok || itemN.condK != item0.condK {
					break
				}
				for _, el := range itemN.lst.Elems {
					elems = append(elems, strings.TrimSpace(a.file.Slice(el.GetSpan())))
				}
				j++
			}
			if j-i >= 2 {
				mergedAny = true
				listSrc := "[ ]"
				if len(elems) > 0 {
					listSrc = "[ " + strings.Join(elems, " ") + " ]"
				}
				outParts = append(outParts, fmt.Sprintf("%s %s %s",
					item0.fnName, formatAsArg(a.file, item0.cond), listSrc))
				i = j
				continue
			}
		}
		outParts = append(outParts, strings.TrimSpace(a.file.Slice(operands[i].GetSpan())))
		i++
	}
	if !mergedAny {
		return
	}
	repl := strings.Join(outParts, " ++ ")
	a.emit("PERF155", b.Span,
		"Adjacent `optionals` calls guarded by the same condition evaluate the condition repeatedly and allocate intermediate lists with `++`.",
		fmt.Sprintf("Merge into one `optionals`: `%s`.", repl),
		&Fix{
			Title: "Merge adjacent same-condition `optionals` concatenations",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
}

// PERF076 upgrade: `elem x (unique/sort ...)` and `any/all p (reverseList/unique/sort ...)`.
func (a *analyzer) checkOrderInvariantConsumer(app *nixparse.AppExpr, fnShort string, firstArg, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var innerKind string
	var innerList nixparse.Expr
	if _, uArgs, ok := matchCall(listArg, "unique"); ok && len(uArgs) == 1 {
		innerKind, innerList = "unique", uArgs[0]
	} else if _, sArgs, ok := matchCall(listArg, "sort"); ok && len(sArgs) == 2 {
		innerKind, innerList = "sort", sArgs[1]
	} else if fnShort != "elem" {
		if _, rArgs, ok := matchCall(listArg, "reverseList"); ok && len(rArgs) == 1 {
			innerKind, innerList = "reverseList", rArgs[0]
		}
	}
	if innerKind == "" {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s %s %s",
		fnShort, formatAsArg(a.file, firstArg), formatAsArg(a.file, innerList)))
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s ... (%s xs)` allocates and transforms the entire list even though `%s` is invariant to order and duplicates.", fnShort, innerKind, fnShort),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` inside `%s`", innerKind, fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF161: Adjacent `lib.optionalString c "a" + lib.optionalString c "b"` with identical condition `c`
// and static string payloads -> `lib.optionalString c "ab"`.
func (a *analyzer) checkChainedSameCondOptionalStringLit(b *nixparse.BinaryExpr) {
	if b.Op != nixparse.TokPlus {
		return
	}
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pBin.Op == nixparse.TokPlus {
		return
	}
	if a.hasOverlappingFix(b.Span) {
		return
	}
	var operands []nixparse.Expr
	var flatten func(e nixparse.Expr)
	flatten = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		u := nixparse.UnwrapParen(e)
		if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokPlus {
			flatten(bin.Left)
			flatten(bin.Right)
			return
		}
		operands = append(operands, e)
	}
	flatten(b)
	if len(operands) < 2 {
		return
	}

	type optStrItem struct {
		fnName string
		cond   nixparse.Expr
		condK  string
		val    string
	}
	parseOpt := func(op nixparse.Expr) (optStrItem, bool) {
		fnName, optArgs, ok := a.matchCall(op, "optionalString")
		if !ok || len(optArgs) != 2 {
			return optStrItem{}, false
		}
		if fnName != "optionalString" && fnName != "lib.optionalString" &&
			fnName != "lib.strings.optionalString" && fnName != "strings.optionalString" {
			return optStrItem{}, false
		}
		if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
			return optStrItem{}, false
		}
		s, ok := evalStaticString(optArgs[1])
		if !ok {
			return optStrItem{}, false
		}
		condK, ok := normalizedCondKey(a.file, optArgs[0])
		if !ok {
			return optStrItem{}, false
		}
		return optStrItem{fnName: fnName, cond: optArgs[0], condK: condK, val: s}, true
	}

	mergedAny := false
	var outParts []string
	i := 0
	for i < len(operands) {
		if item0, ok := parseOpt(operands[i]); ok {
			j := i + 1
			var sb strings.Builder
			sb.WriteString(item0.val)
			for j < len(operands) {
				itemN, ok := parseOpt(operands[j])
				if !ok || itemN.condK != item0.condK {
					break
				}
				sb.WriteString(itemN.val)
				j++
			}
			if j-i >= 2 {
				mergedAny = true
				outParts = append(outParts, fmt.Sprintf("%s %s %s",
					item0.fnName, formatAsArg(a.file, item0.cond), escapeNixString(sb.String())))
				i = j
				continue
			}
		}
		outParts = append(outParts, strings.TrimSpace(a.file.Slice(operands[i].GetSpan())))
		i++
	}
	if !mergedAny {
		return
	}
	repl := strings.Join(outParts, " + ")
	var fix *Fix
	if !spanHasNixComment(a.file, b.Span) {
		fix = &Fix{
			Title: "Merge adjacent same-condition `optionalString` static literals",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF161", b.Span,
		"Adjacent `optionalString` calls guarded by the same condition evaluate the condition repeatedly and concatenate intermediate strings.",
		fmt.Sprintf("Merge into one `optionalString`: `%s`.", repl),
		fix)
}

// PERF076 upgrade: `lib.subtractLists [ ] xs` -> `xs`, `lib.intersectLists [ ] xs` / `xs [ ]` -> `[ ]`.
func (a *analyzer) checkEmptyListSetOp(app *nixparse.AppExpr, fnShort string, firstArg, secondArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if fnShort == "subtractLists" && isEmptyList(firstArg) {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(secondArg.GetSpan())))
		a.emit("PERF076", app.Span,
			"`lib.subtractLists [ ] xs` filters every element against an empty exclusion list for a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `lib.subtractLists [ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if fnShort == "intersectLists" && (isEmptyList(firstArg) || isEmptyList(secondArg)) {
		a.emit("PERF076", app.Span,
			"`lib.intersectLists` with an empty list always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace empty `lib.intersectLists` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	}
}

// PERF076 upgrade: `lib.and a b` -> `a && b` and `lib.or a b` -> `a || b`.
func (a *analyzer) checkLibAndOr(app *nixparse.AppExpr, fnName, short string, lhs, rhs nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	op := "&&"
	if short == "or" {
		op = "||"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%s %s %s",
		formatForBoolAnd(a.file, lhs), op, formatForBoolAnd(a.file, rhs)))
	if p := a.parent(); p != nil {
		if pb, ok := p.(*nixparse.BinaryExpr); ok {
			if (short == "or" && pb.Op == nixparse.TokAndAnd) || (pb.Op != nixparse.TokArrow && pb.Op != nixparse.TokOrOr && pb.Op != nixparse.TokAndAnd) {
				repl = "(" + repl + ")"
			}
		}
	}
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s a b` invokes a curried pure-Nix wrapper instead of native `%s`.", fnName, op),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s` with native `%s`", short, op),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF076 upgrade: `builtins.mapAttrs f { }` -> `{ }`.
func (a *analyzer) checkMapAttrsEmpty(app *nixparse.AppExpr, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if !isEmptyAttrSet(setArg) {
		return
	}
	a.emit("PERF076", app.Span,
		"`mapAttrs f { }` always returns `{ }`.",
		"Replace with `{ }`.",
		&Fix{
			Title: "Replace `mapAttrs f { }` with `{ }`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
		})
}

// PERF076 upgrade: `lib.optional c x == [ ]` -> `!(c)` and `lib.optional c x != [ ]` -> `c`.
func (a *analyzer) checkOptionalEmptinessCmp(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	if a.hasOverlappingFix(b.Span) {
		return false
	}
	var optSide nixparse.Expr
	if isEmptyList(b.Right) {
		optSide = b.Left
	} else if isEmptyList(b.Left) {
		optSide = b.Right
	} else {
		return false
	}
	optFn, optArgs, ok := matchCall(optSide, "optional")
	if !ok || len(optArgs) != 2 {
		return false
	}
	if optFn != "optional" && optFn != "lib.optional" && optFn != "lib.lists.optional" && optFn != "lists.optional" {
		return false
	}
	if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
		return false
	}
	var repl string
	if b.Op == nixparse.TokEq {
		repl = a.maybeWrapExpr("!(" + strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(optArgs[0]).GetSpan())) + ")")
	} else {
		repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(optArgs[0].GetSpan())))
	}
	a.emit("PERF076", b.Span,
		"`lib.optional cond x == [ ]` allocates a conditional list just to test the boolean `cond`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.optional` emptiness comparison with boolean condition",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}

func areComplementaryConds(file *nixparse.File, c1, c2 nixparse.Expr) (posCond nixparse.Expr, flipped bool, ok bool) {
	u1 := nixparse.UnwrapParen(c1)
	u2 := nixparse.UnwrapParen(c2)
	if un2, isUn := u2.(*nixparse.UnaryExpr); isUn && un2.Op == nixparse.TokNot {
		k1, ok1 := normalizedCondKey(file, u1)
		k2, ok2 := normalizedCondKey(file, un2.Expr)
		if ok1 && ok2 && k1 == k2 {
			return u1, false, true
		}
	}
	if un1, isUn := u1.(*nixparse.UnaryExpr); isUn && un1.Op == nixparse.TokNot {
		k1, ok1 := normalizedCondKey(file, un1.Expr)
		k2, ok2 := normalizedCondKey(file, u2)
		if ok1 && ok2 && k1 == k2 {
			return u2, true, true
		}
	}
	return nil, false, false
}

// PERF175: Complementary `optionalAttrs c a // optionalAttrs (!c) b`,
// `optionals c a ++ optionals (!c) b`, and `optionalString c a + optionalString (!c) b`
// -> `if c then a else b`.
func (a *analyzer) checkComplementaryOptionalPair(b *nixparse.BinaryExpr) {
	var wantFn, opSep string
	switch b.Op {
	case nixparse.TokUpdate:
		wantFn, opSep = "optionalAttrs", " // "
	case nixparse.TokConcat:
		wantFn, opSep = "optionals", " ++ "
	case nixparse.TokPlus:
		wantFn, opSep = "optionalString", " + "
	default:
		return
	}
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pBin.Op == b.Op {
		return
	}
	if a.hasOverlappingFix(b.Span) {
		return
	}
	var operands []nixparse.Expr
	var flatten func(e nixparse.Expr)
	flatten = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		u := nixparse.UnwrapParen(e)
		if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == b.Op {
			flatten(bin.Left)
			flatten(bin.Right)
			return
		}
		operands = append(operands, e)
	}
	flatten(b)
	if len(operands) < 2 {
		return
	}

	type optCall struct {
		cond nixparse.Expr
		val  nixparse.Expr
	}
	parseCall := func(op nixparse.Expr) (optCall, bool) {
		fnName, args, ok := matchCall(op, wantFn)
		if !ok || len(args) != 2 {
			return optCall{}, false
		}
		if fnName != wantFn && fnName != "lib."+wantFn &&
			fnName != "lib.attrsets."+wantFn && fnName != "attrsets."+wantFn &&
			fnName != "lib.lists."+wantFn && fnName != "lists."+wantFn &&
			fnName != "lib.strings."+wantFn && fnName != "strings."+wantFn {
			return optCall{}, false
		}
		if isIdentNamed(args[0], "true") || isIdentNamed(args[0], "false") {
			return optCall{}, false
		}
		return optCall{cond: args[0], val: args[1]}, true
	}

	mergedAny := false
	var outParts []string
	i := 0
	for i < len(operands) {
		if i+1 < len(operands) {
			if c1, ok1 := parseCall(operands[i]); ok1 {
				if c2, ok2 := parseCall(operands[i+1]); ok2 {
					if posCond, flipped, comp := areComplementaryConds(a.file, c1.cond, c2.cond); comp {
						thenVal, elseVal := c1.val, c2.val
						if flipped {
							thenVal, elseVal = c2.val, c1.val
						}
						ifExpr := fmt.Sprintf("if %s then %s else %s",
							strings.TrimSpace(a.file.Slice(posCond.GetSpan())),
							strings.TrimSpace(a.file.Slice(thenVal.GetSpan())),
							strings.TrimSpace(a.file.Slice(elseVal.GetSpan())))
						if len(operands) == 2 {
							outParts = append(outParts, a.maybeWrapLetOrIf(ifExpr))
						} else {
							outParts = append(outParts, "("+ifExpr+")")
						}
						mergedAny = true
						i += 2
						continue
					}
				}
			}
		}
		outParts = append(outParts, strings.TrimSpace(a.file.Slice(operands[i].GetSpan())))
		i++
	}
	if !mergedAny {
		return
	}
	repl := strings.Join(outParts, opSep)
	var fix *Fix
	if !spanHasNixComment(a.file, b.Span) {
		fix = &Fix{
			Title: fmt.Sprintf("Replace complementary `%s` pair with native `if ... then ... else ...`", wantFn),
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF175", b.Span,
		fmt.Sprintf("Complementary `%s c a` and `%s (!c) b` evaluate both branches and run `%s` instead of a single native `if ... then ... else ...`.", wantFn, wantFn, strings.TrimSpace(opSep)),
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
}

func (a *analyzer) checkEmptyStringBuilderHelper(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) || !isEmptyList(listArg) {
		return
	}
	a.emit("PERF182", app.Span,
		fmt.Sprintf("`%s` on an empty list `[ ]` always returns `\"\"`.", fnName),
		`Replace with "".`,
		&Fix{
			Title: fmt.Sprintf(`Replace empty %s [ ] with ""`, short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
		})
}

// PERF190: Constant-predicate `any`/`all`/`count` (`all (_: true) xs`, `any (_: false) xs`, `all (_: false) xs`,
// `any (_: true) xs`, `count (_: true) xs`, `count (_: false) xs`) and `lib.sublist start 0 xs` -> `[ ]`.
func (a *analyzer) checkConstantPredicateListQuantifier(app *nixparse.AppExpr, fnName, short string, predArg, listArg nixparse.Expr) bool {
	if fnName == short && short == "count" && a.withDepth == 0 {
		return false
	}
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.Formals != nil {
		return false
	}
	body := nixparse.UnwrapParen(lam.Body)
	var isTrue bool
	if isIdentNamed(body, "true") {
		isTrue = true
	} else if isIdentNamed(body, "false") {
		isTrue = false
	} else {
		return false
	}
	// Guard against shadowed `true`/`false` param names.
	if lam.Param == "true" || lam.Param == "false" {
		return false
	}
	listEq := formatAsEqOperand(a.file, listArg)
	var repl string
	switch short {
	case "all":
		if isTrue {
			repl = "true"
		} else {
			repl = a.maybeWrapCompound(fmt.Sprintf("%s == [ ]", listEq), true)
		}
	case "any":
		if isTrue {
			repl = a.maybeWrapCompound(fmt.Sprintf("%s != [ ]", listEq), true)
		} else {
			repl = "false"
		}
	case "count":
		if isTrue {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.length %s", formatAsArg(a.file, listArg)))
		} else {
			repl = "0"
		}
	default:
		return false
	}
	a.emit("PERF190", app.Span,
		fmt.Sprintf("`%s` with a constant boolean predicate evaluates a closure across list elements unnecessarily.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Simplify constant-predicate `%s`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkZeroCountSublist(app *nixparse.AppExpr, fnName string, countArg nixparse.Expr) {
	if fnName == "sublist" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if !isIntLitValue(countArg, "0") {
		return
	}
	a.emit("PERF190", app.Span,
		fmt.Sprintf("`%s _ 0 xs` invokes pure-Nix `genList` scaffolding only to always return `[ ]`.", fnName),
		"Replace with `[ ]`.",
		&Fix{
			Title: "Replace zero-count `lib.sublist` with `[ ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
		})
}

// PERF196: Pure-Nix trivial wrappers `lib.boolToYesNo`, `lib.mapNullable`, and `lib.concat`.
func (a *analyzer) checkLibBoolToYesNo(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "boolToYesNo" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var repl string
	if b, ok := staticBoolLit(arg); ok {
		if b {
			repl = `"yes"`
		} else {
			repl = `"no"`
		}
	} else {
		repl = a.maybeWrapLetOrIf(fmt.Sprintf("if %s then \"yes\" else \"no\"", strings.TrimSpace(a.file.Slice(arg.GetSpan()))))
	}
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s` invokes a pure-Nix wrapper function instead of native `if ... then \"yes\" else \"no\"`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.boolToYesNo`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLibMapNullable(app *nixparse.AppExpr, fnName string, fnArg, valArg nixparse.Expr) {
	if fnName == "mapNullable" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if isIdentNamed(nixparse.UnwrapParen(valArg), "null") {
		a.emit("PERF196", app.Span,
			fmt.Sprintf("`%s f null` always evaluates to `null`.", fnName),
			"Replace with `null`.",
			&Fix{
				Title: "Fold `lib.mapNullable f null` to `null`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "null"}},
			})
		return
	}
	if !isPureAtomOrSimpleSelect(valArg) {
		return
	}
	valEq := formatAsEqOperand(a.file, valArg)
	valCallArg := formatAsArg(a.file, valArg)
	var thenBranch string
	if lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr); ok && lam.Formals == nil && lam.Param != "" && lam.Param != "_" && !usesIdent(valArg, lam.Param) {
		// If valArg is the exact same identifier as lam.Param, inline body directly.
		if isIdentNamed(valArg, lam.Param) {
			thenBranch = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
		} else {
			thenBranch = fmt.Sprintf("%s %s", formatAsArg(a.file, fnArg), valCallArg)
		}
	} else {
		thenBranch = fmt.Sprintf("%s %s", formatAsArg(a.file, fnArg), valCallArg)
	}
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if %s == null then null else %s", valEq, thenBranch))
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s` adds pure-Nix curried closure overhead over a direct `null` check.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.mapNullable` with direct `null` check",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLibConcatBinary(app *nixparse.AppExpr, fnName string, lhs, rhs nixparse.Expr) {
	if fnName == "concat" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	repl := a.maybeWrapCompound(fmt.Sprintf("%s ++ %s", formatAsConcatOperand(a.file, lhs), formatAsConcatOperand(a.file, rhs)), true)
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s a b` is a curried pure-Nix wrapper around the native C++ `++` operator.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.concat a b` with `a ++ b`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF200: Empty-collection combinators (`genAttrs [ ] f`, `filterAttrs p { }`, `mapAttrsToList f { }`,
// `mapAttrs' f { }`, `concatMapAttrs f { }`, `concatMapStrings f [ ]`, `concatMapStringsSep sep f [ ]`,
// `foldl'/foldr f init [ ]`, `concatMap f [ ]`, `filter p [ ]`, `any p [ ]`, `all p [ ]`).
func (a *analyzer) checkEmptyCollectionCombinator(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	var repl, msg string
	switch short {
	case "genAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyList(args[0]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s [ ] f` runs pure-Nix `listToAttrs` scaffolding only to return `{ }`.", fnName)
	case "filterAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s p { }` runs pure-Nix attrset filtering on an empty attrset.", fnName)
	case "mapAttrsToList":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "[ ]", fmt.Sprintf("`%s f { }` allocates attrset traversal scaffolding on an empty attrset.", fnName)
	case "mapAttrs'", "concatMapAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s f { }` runs pure-Nix attrset traversal on an empty attrset.", fnName)
	case "concatMapStrings":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = `""`, fmt.Sprintf("`%s f [ ]` always returns `\"\"`.", fnName)
	case "concatMapStringsSep":
		if (fnName == short && a.withDepth == 0) || len(args) != 3 || !isEmptyList(args[2]) {
			return false
		}
		repl, msg = `""`, fmt.Sprintf("`%s sep f [ ]` always returns `\"\"`.", fnName)
	case "concatMap", "filter":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "[ ]", fmt.Sprintf("`%s f [ ]` always returns `[ ]`.", fnName)
	case "any":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "false", fmt.Sprintf("`%s p [ ]` always returns `false`.", fnName)
	case "all":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "true", fmt.Sprintf("`%s p [ ]` always returns `true`.", fnName)
	default:
		if isFoldFn(fnName) && len(args) == 3 && isEmptyList(args[2]) {
			// `lib.foldl'` strictly forces `init` on an empty list (`seq init init`), whereas
			// `builtins.foldl'` returns `init` lazily; only fold `lib.foldl'` when `init` is pure.
			if short == "foldl'" && fnName != "builtins.foldl'" && !isSyntacticallyPureValue(args[1]) {
				return false
			}
			repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(args[1].GetSpan())))
			msg = fmt.Sprintf("`%s f init [ ]` on an empty list always returns `init`.", fnName)
		} else {
			return false
		}
	}
	a.emit("PERF200", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), &Fix{
		Title: fmt.Sprintf("Simplify empty-collection `%s`", short),
		Safe:  true,
		Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
	})
	return true
}

// PERF206: Empty/trivial `builtins.partition p [ ]`, `builtins.sort cmp [ ]` / `[ x ]`, `builtins.groupBy f [ ]`.
func (a *analyzer) checkEmptyBuiltinPartitionSortGroupBy(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok {
		return false
	}
	var repl, msg string
	switch short {
	case "partition":
		if len(lst.Elems) != 0 {
			return false
		}
		repl = "{ right = [ ]; wrong = [ ]; }"
		msg = fmt.Sprintf("`%s p [ ]` always returns `{ right = [ ]; wrong = [ ]; }`.", fnName)
	case "groupBy":
		if len(lst.Elems) != 0 {
			return false
		}
		repl = "{ }"
		msg = fmt.Sprintf("`%s f [ ]` always returns `{ }`.", fnName)
	case "sort":
		if len(lst.Elems) > 1 {
			return false
		}
		repl = strings.TrimSpace(a.file.Slice(lst.GetSpan()))
		msg = fmt.Sprintf("`%s cmp` on a %d-element literal list is already sorted.", fnName, len(lst.Elems))
	default:
		return false
	}
	a.emit("PERF206", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), &Fix{
		Title: fmt.Sprintf("Simplify trivial `%s` on literal list", short),
		Safe:  true,
		Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
	})
	return true
}

// PERF209: Static `builtins.toJSON` on simple constant literals (`{}`, `[]`, `true`, `false`, `null`, int)
// and `builtins.typeOf` on plain attrset/list literals (`{ ... }` -> `"set"`, `[ ... ]` -> `"list"`).
func (a *analyzer) checkStaticToJSONOrTypeOf(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	u := nixparse.UnwrapParen(arg)
	switch short {
	case "toJSON":
		var out string
		switch {
		case isEmptyAttrSet(u):
			out = "{}"
		case isEmptyList(u):
			out = "[]"
		case isIdentNamed(u, "true"):
			out = "true"
		case isIdentNamed(u, "false"):
			out = "false"
		case isIdentNamed(u, "null"):
			out = "null"
		default:
			if n, ok := nixparse.StaticInt(u); ok {
				out = strconv.FormatInt(n, 10)
			} else {
				return
			}
		}
		repl := escapeNixString(out)
		a.emit("PERF209", app.Span,
			fmt.Sprintf("`%s` on a trivial constant literal invokes JSON serialization and allocates a string at eval time.", fnName),
			fmt.Sprintf("Replace with constant literal `%s`.", repl),
			&Fix{
				Title: "Fold trivial `builtins.toJSON` into string literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "typeOf":
		var out string
		switch e := u.(type) {
		case *nixparse.AttrSetExpr:
			if e.Rec {
				return
			}
			out = "set"
		case *nixparse.ListExpr:
			out = "list"
		default:
			return
		}
		repl := escapeNixString(out)
		a.emit("PERF209", app.Span,
			fmt.Sprintf("`%s` on a literal `%s` allocates the literal container just to return `%s`.", fnName, out, repl),
			fmt.Sprintf("Replace with constant `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.typeOf` on container literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF213: Empty `lib.zipAttrs [ ]` / `lib.zipAttrsWith f [ ]` -> `{ }` and `lib.toShellVars { }` -> `""`.
func (a *analyzer) checkEmptyZipAttrsOrShellVars(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "zipAttrs":
		if len(args) != 1 || !isEmptyList(args[0]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s [ ]` runs pure-Nix attrset zipping only to return `{ }`.", fnName),
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace empty `lib.zipAttrs [ ]` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "zipAttrsWith":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s f [ ]` runs pure-Nix attrset zipping only to return `{ }`.", fnName),
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace empty `lib.zipAttrsWith f [ ]` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "toShellVars":
		if len(args) != 1 || !isEmptyAttrSet(args[0]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s { }` runs pure-Nix shell variable formatting on an empty attrset.", fnName),
			`Replace with `+"`\"\"`"+`.`,
			&Fix{
				Title: `Replace empty lib.toShellVars { } with ""`,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
	}
}

// PERF218: `builtins.genList f 0` -> `[ ]`.
func (a *analyzer) checkEmptyGenListZero(app *nixparse.AppExpr, fnName string, countArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) || !isIntLitValue(countArg, "0") {
		return
	}
	a.emit("PERF218", app.Span,
		fmt.Sprintf("`%s f 0` invokes `genList` with count 0 and always returns `[ ]`.", fnName),
		"Replace with `[ ]`.",
		&Fix{
			Title: "Replace `builtins.genList f 0` with `[ ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
		})
}

// PERF219: Empty recursive attrset helpers:
//   - `lib.updateManyAttrsByPath [ ] s` -> `s`
//   - `lib.filterAttrsRecursive p { }` -> `{ }`
//   - `lib.mapAttrsRecursive f { }` -> `{ }`
//   - `lib.mapAttrsRecursiveCond c f { }` -> `{ }`
func (a *analyzer) checkEmptyRecursiveAttrsetOps(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "updateManyAttrsByPath":
		if len(args) != 2 {
			return
		}
		lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) != 0 {
			return
		}
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(args[1].GetSpan())))
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s [ ] s` invokes pure-Nix recursive path-update scaffolding on an empty update list.", fnName),
			fmt.Sprintf("Replace directly with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `updateManyAttrsByPath [ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "filterAttrsRecursive", "mapAttrsRecursive":
		if len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return
		}
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s f { }` invokes pure-Nix recursive attrset traversal on an empty attrset only to return `{ }`.", fnName),
			"Replace directly with `{ }`.",
			&Fix{
				Title: fmt.Sprintf("Replace `%s` on `{ }` with `{ }`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "mapAttrsRecursiveCond":
		if len(args) != 3 || !isEmptyAttrSet(args[2]) {
			return
		}
		a.emit("PERF219", app.Span,
			fmt.Sprintf("`%s cond f { }` invokes pure-Nix recursive attrset traversal on an empty attrset only to return `{ }`.", fnName),
			"Replace directly with `{ }`.",
			&Fix{
				Title: "Replace `mapAttrsRecursiveCond` on `{ }` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	}
}

func (a *analyzer) checkEmptyPureNixFold(app *nixparse.AppExpr, fnName string, initExpr, listExpr nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	sh := shortFnName(fnName)
	if sh != "foldr" && sh != "foldl" && sh != "fold" {
		return false
	}
	if !isEmptyList(listExpr) {
		return false
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(initExpr.GetSpan())))
	a.emit("PERF224", app.Span,
		fmt.Sprintf("Pure-Nix `%s` on an empty list `[ ]` allocates closures only to return the initial accumulator.", fnName),
		fmt.Sprintf("Replace directly with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s` on `[ ]` with initial value", sh),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF225: Emptiness comparison over an allocation-heavy length-preserving transform:
//   - `map f xs == [ ]` / `!= [ ]` -> `xs == [ ]` / `xs != [ ]`
//   - `reverseList xs == [ ]` / `unique xs == [ ]` / `sort cmp xs == [ ]` -> `xs == [ ]`
//   - `listToAttrs xs == { }` / `!= { }` -> `xs == [ ]` / `xs != [ ]`
//   - `mapAttrs f s == { }` / `!= { }` -> `s == { }` / `s != { }`
func (a *analyzer) checkLengthPreservingTransformEmptyCmp(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	if a.hasOverlappingFix(b.Span) {
		return false
	}
	opStr := "=="
	if b.Op == nixparse.TokNeq {
		opStr = "!="
	}
	checkPair := func(callSide, emptySide nixparse.Expr) bool {
		if isEmptyList(emptySide) {
			var inner nixparse.Expr
			var label string
			if _, args, ok := matchCall(callSide, "map"); ok && len(args) == 2 {
				inner, label = args[1], "map"
			} else if _, args, ok := matchCall(callSide, "reverseList"); ok && len(args) == 1 {
				inner, label = args[0], "reverseList"
			} else if _, args, ok := matchCall(callSide, "unique"); ok && len(args) == 1 {
				inner, label = args[0], "unique"
			} else if _, args, ok := matchCall(callSide, "sort"); ok && len(args) == 2 {
				inner, label = args[1], "sort"
			}
			if inner == nil {
				return false
			}
			repl := a.maybeWrapCompound(fmt.Sprintf("%s %s [ ]", formatAsEqOperand(a.file, inner), opStr), false)
			a.emit("PERF225", b.Span,
				fmt.Sprintf("Checking emptiness on `%s` allocates a transformed list only to compare against `[ ]`.", label),
				fmt.Sprintf("Compare the input list directly: `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Check emptiness before `%s`", label),
					Safe:  true,
					Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
				})
			return true
		}
		if isEmptyAttrSet(emptySide) {
			if _, args, ok := matchCall(callSide, "listToAttrs"); ok && len(args) == 1 {
				repl := a.maybeWrapCompound(fmt.Sprintf("%s %s [ ]", formatAsEqOperand(a.file, args[0]), opStr), false)
				a.emit("PERF225", b.Span,
					"`builtins.listToAttrs xs == { }` allocates an attrset only to check whether `xs` is empty.",
					fmt.Sprintf("Compare the input list directly: `%s`.", repl),
					&Fix{
						Title: "Check list emptiness before `listToAttrs`",
						Safe:  true,
						Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
					})
				return true
			}
			if _, args, ok := matchCall(callSide, "mapAttrs"); ok && len(args) == 2 {
				repl := a.maybeWrapCompound(fmt.Sprintf("%s %s { }", formatAsEqOperand(a.file, args[1]), opStr), false)
				a.emit("PERF225", b.Span,
					"`builtins.mapAttrs f s == { }` allocates a mapped attrset only to check whether `s` is empty.",
					fmt.Sprintf("Compare the input attrset directly: `%s`.", repl),
					&Fix{
						Title: "Check attrset emptiness before `mapAttrs`",
						Safe:  true,
						Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
					})
				return true
			}
		}
		return false
	}
	return checkPair(b.Left, b.Right) || checkPair(b.Right, b.Left)
}

// PERF226: Empty-list indexed/zip/exclusivity combinators:
//   - `lib.zipLists [ ] ys` / `xs [ ]` -> `[ ]`
//   - `lib.zipListsWith f [ ] ys` / `f xs [ ]` -> `[ ]`
//   - `lib.imap0 f [ ]` / `lib.imap1 f [ ]` -> `[ ]`
//   - `lib.concatImapStrings f [ ]` / `lib.concatImapStringsSep sep f [ ]` -> `""`
//   - `lib.mutuallyExclusive [ ] ys` / `xs [ ]` -> `true`
func (a *analyzer) checkEmptyIndexedOrZipCombinator(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var repl string
	switch short {
	case "zipLists":
		if len(args) == 2 && (isEmptyList(args[0]) || isEmptyList(args[1])) {
			repl = "[ ]"
		}
	case "zipListsWith":
		if len(args) == 3 && (isEmptyList(args[1]) || isEmptyList(args[2])) {
			repl = "[ ]"
		}
	case "imap0", "imap1":
		if len(args) == 2 && isEmptyList(args[1]) {
			repl = "[ ]"
		}
	case "concatImapStrings":
		if len(args) == 2 && isEmptyList(args[1]) {
			repl = `""`
		}
	case "concatImapStringsSep":
		if len(args) == 3 && isEmptyList(args[2]) {
			repl = `""`
		}
	case "mutuallyExclusive":
		if len(args) == 2 && (isEmptyList(args[0]) || isEmptyList(args[1])) {
			repl = "true"
		}
	}
	if repl == "" {
		return
	}
	a.emit("PERF226", app.Span,
		fmt.Sprintf("`%s` on an empty list `[ ]` allocates pure-Nix closures only to return `%s`.", fnName, repl),
		fmt.Sprintf("Replace directly with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace empty `%s` with `%s`", short, repl),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF232: Empty combinatorial / attrset helpers:
//   - `lib.cartesianProduct { }` -> `[ { } ]`
//   - `lib.cartesianProduct { ... k = [ ]; ... }` -> `[ ]`
//   - `lib.attrsToList { }` -> `[ ]`
//   - `lib.crossLists f [ ... [ ] ... ]` -> `[ ]`
func (a *analyzer) checkEmptyCombinatorialOrAttrsHelper(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "attrsToList":
		if len(args) != 1 || !isEmptyAttrSet(args[0]) {
			return
		}
		a.emit("PERF232", app.Span,
			fmt.Sprintf("`%s { }` invokes pure-Nix attrset conversion on an empty attrset only to return `[ ]`.", fnName),
			"Replace directly with `[ ]`.",
			&Fix{
				Title: "Replace `attrsToList { }` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	case "cartesianProduct":
		if len(args) != 1 {
			return
		}
		as, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr)
		if !ok || as.Rec || as.Legacy {
			return
		}
		if len(as.Bindings) == 0 {
			a.emit("PERF232", app.Span,
				fmt.Sprintf("`%s { }` invokes pure-Nix combinatorial folding on an empty attrset only to return `[ { } ]`.", fnName),
				"Replace directly with `[ { } ]`.",
				&Fix{
					Title: "Replace `cartesianProduct { }` with `[ { } ]`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ { } ]"}},
				})
			return
		}
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && isEmptyList(ab.Value) {
				a.emit("PERF232", app.Span,
					fmt.Sprintf("`%s` with an empty list dimension `[ ]` always produces `[ ]`.", fnName),
					"Replace directly with `[ ]`.",
					&Fix{
						Title: "Replace empty-dimension `cartesianProduct` with `[ ]`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
					})
				return
			}
		}
	case "crossLists":
		if len(args) != 2 {
			return
		}
		lst, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) == 0 {
			return
		}
		for _, el := range lst.Elems {
			if isEmptyList(el) {
				a.emit("PERF232", app.Span,
					fmt.Sprintf("`%s` with an empty input list `[ ]` always produces `[ ]`.", fnName),
					"Replace directly with `[ ]`.",
					&Fix{
						Title: "Replace empty-dimension `crossLists` with `[ ]`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
					})
				return
			}
		}
	}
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
		var fix *Fix
		if !spanHasNixComment(a.file, app.Span) {
			fix = &Fix{
				Title: "Remove empty `lib.pipe`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF069", app.Span,
			"`lib.pipe x [ ]` invokes pure-Nix `foldl'` on an empty stage list.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return
	}
	// Case 2: 1-stage `lib.pipe x [ f ]` -> `f x`
	if len(lst.Elems) == 1 {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s %s", formatAsArg(a.file, lst.Elems[0]), formatAsArg(a.file, valArg)))
		var fix *Fix
		if !spanHasNixComment(a.file, app.Span) {
			fix = &Fix{
				Title: "Unwrap 1-stage `lib.pipe` into direct function call",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF069", app.Span,
			"`lib.pipe x [ f ]` allocates a 1-element list and runs `foldl'` for a single function call.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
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
			var fix *Fix
			if !spanHasNixComment(a.file, app.Span) {
				fix = &Fix{
					Title: title,
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF069", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), fix)
			return
		}
		var fix *Fix
		if !spanHasNixComment(a.file, span) {
			fix = &Fix{
				Title: title,
				Safe:  true,
				Edits: []TextEdit{{Start: span.Start, End: span.End, Replacement: fusedStage}},
			}
		}
		a.emit("PERF069", span, msg, fmt.Sprintf("Fuse into `%s`.", fusedStage), fix)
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

// PERF076: Identity/redundant collection transforms.
func (a *analyzer) checkIdentityMap(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	if !isIdentityFn(fnArg, true) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`map (x: x)` / `map lib.id` allocates a redundant copy of the list.",
		fmt.Sprintf("Remove the identity `map`: `%s`.", repl),
		&Fix{
			Title: "Remove redundant identity `map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkIdentityMapAttrs(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	// Skip if parent is `attrValues` (PERF030 handles `attrValues (mapAttrs (_: v: v) s)` -> `builtins.attrValues s`).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, avArgs, ok := matchCall(pApp, "attrValues"); ok && len(avArgs) == 1 && nixparse.UnwrapParen(avArgs[0]) == app {
			return
		}
	}
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == vParam {
		return
	}
	if !isIdentNamed(body, vParam) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(setArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`mapAttrs (_: v: v) s` allocates a redundant copy of the attrset with identity thunks.",
		fmt.Sprintf("Remove the identity `mapAttrs`: `%s`.", repl),
		&Fix{
			Title: "Remove redundant identity `mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkConcatListsSingleton(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF076", app.Span,
			"`concatLists [ ]` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace empty `concatLists [ ]` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	if len(lst.Elems) != 1 {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(lst.Elems[0].GetSpan())))
	a.emit("PERF076", app.Span,
		"`concatLists [ xs ]` allocates a 1-element wrapper list and copies `xs` unnecessarily.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant singleton `concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLengthOfLengthPreserving(app *nixparse.AppExpr, arg nixparse.Expr) {
	// Verify inner expression is a real AppExpr (not a field select like `b.map`).
	if _, isApp := nixparse.UnwrapParen(arg).(*nixparse.AppExpr); !isApp {
		return
	}
	var innerList nixparse.Expr
	var kind string
	if _, mArgs, ok := matchCall(arg, "map"); ok && len(mArgs) == 2 {
		kind, innerList = "map", mArgs[1]
	} else if _, sArgs, ok := matchCall(arg, "sort"); ok && len(sArgs) == 2 {
		kind, innerList = "sort", sArgs[1]
	} else if _, rArgs, ok := matchCall(arg, "reverseList"); ok && len(rArgs) == 1 {
		kind, innerList = "reverseList", rArgs[0]
	} else if _, scArgs, ok := matchCall(arg, "stringToCharacters"); ok && len(scArgs) == 1 {
		repl := a.maybeWrapExpr("builtins.stringLength " + formatAsArg(a.file, scArgs[0]))
		a.emit("PERF076", app.Span,
			"`length (lib.stringToCharacters s)` allocates N 1-byte substrings in pure Nix just to measure string length.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `length (stringToCharacters s)` with `builtins.stringLength s`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	} else {
		return
	}
	repl := a.maybeWrapExpr("builtins.length " + formatAsArg(a.file, innerList))
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`length (%s ...)` allocates a transformed copy just to measure its unchanged length.", kind),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove length-preserving `%s` inside `length`", kind),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkAttrValsOfAttrNames(app *nixparse.AppExpr, namesArg, setArg nixparse.Expr) {
	_, anArgs, ok := matchCall(namesArg, "attrNames")
	if !ok || len(anArgs) != 1 {
		return
	}
	p1, ok1 := nixparse.StaticCallPath(anArgs[0])
	p2, ok2 := nixparse.StaticCallPath(setArg)
	if !ok1 || !ok2 || p1 != p2 {
		return
	}
	repl := a.maybeWrapExpr("builtins.attrValues " + formatAsArg(a.file, setArg))
	a.emit("PERF076", app.Span,
		"`lib.attrVals (attrNames s) s` allocates all keys and performs N binary searches instead of `builtins.attrValues s`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `attrVals (attrNames s) s` with `builtins.attrValues s`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkDoubleReverseList(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, innerArgs, ok := matchCall(arg, "reverseList")
	if !ok || len(innerArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(innerArgs[0].GetSpan())))
	a.emit("PERF076", app.Span,
		"`reverseList (reverseList xs)` allocates two reversed copies for a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant double `reverseList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkElemOfReverseList(app *nixparse.AppExpr, valArg, listArg nixparse.Expr) {
	_, innerArgs, ok := matchCall(listArg, "reverseList")
	if !ok || len(innerArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elem %s %s",
		formatAsArg(a.file, valArg), formatAsArg(a.file, innerArgs[0])))
	a.emit("PERF076", app.Span,
		"`elem x (reverseList xs)` allocates a full reversed copy just to test membership.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `reverseList` inside `elem`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkZeroTakeOrDrop(app *nixparse.AppExpr, fnShort string, countArg, listArg nixparse.Expr) {
	if !isIntLitValue(countArg, "0") {
		return
	}
	if fnShort == "take" {
		a.emit("PERF076", app.Span,
			"`lib.take 0 xs` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace `lib.take 0 xs` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`lib.drop 0 xs` allocates a full copy of `xs` for a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove no-op `lib.drop 0`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkTrivialFilterTrue(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals {
		return
	}
	if isIdentNamed(lam.Body, "true") {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
		a.emit("PERF076", app.Span,
			"`filter (_: true) xs` allocates a full copy of `xs` for a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `filter (_: true)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if isIdentNamed(lam.Body, "false") {
		a.emit("PERF076", app.Span,
			"`filter (_: false) xs` scans every element only to return `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace constant-false `filter` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	}
}

func (a *analyzer) checkTrivialFilterAttrsTrue(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) {
	_, _, body, ok := extractTwoArgLambda(predArg)
	if !ok {
		return
	}
	if isIdentNamed(body, "true") {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(setArg.GetSpan())))
		a.emit("PERF076", app.Span,
			"`filterAttrs (_: _: true) s` rebuilds the entire attrset in pure Nix for a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `filterAttrs (_: _: true)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if isIdentNamed(body, "false") {
		a.emit("PERF076", app.Span,
			"`filterAttrs (_: _: false) s` walks every attribute only to return `{ }`.",
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace constant-false `filterAttrs` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	}
}

func (a *analyzer) checkAttrNamesOfMapAttrs(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, maArgs, ok := matchCall(arg, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	repl := a.maybeWrapExpr("builtins.attrNames " + formatAsArg(a.file, maArgs[1]))
	a.emit("PERF076", app.Span,
		"`attrNames (mapAttrs f s)` allocates a mapped attrset whose keys are identical to `s`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` inside `attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkHasAttrOfMapAttrs(app *nixparse.AppExpr, keyArg, setArg nixparse.Expr) {
	_, maArgs, ok := matchCall(setArg, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.hasAttr %s %s",
		formatAsArg(a.file, keyArg), formatAsArg(a.file, maArgs[1])))
	a.emit("PERF076", app.Span,
		"`hasAttr k (mapAttrs f s)` allocates a mapped attrset just to check whether key `k` exists.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` inside `hasAttr`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkHasAttrOpOfMapAttrs(h *nixparse.HasAttrExpr) {
	// Only single-segment `? k` is guaranteed independent of `mapAttrs`'s value transform.
	if len(h.Path) != 1 {
		return
	}
	_, maArgs, ok := matchCall(h.Target, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	segSrc := strings.TrimSpace(a.file.Slice(h.Path[0].Span))
	repl := a.maybeWrapExpr(fmt.Sprintf("%s ? %s", formatAsSelectTarget(a.file, maArgs[1]), segSrc))
	a.emit("PERF076", h.Span,
		"`(mapAttrs f s) ? k` allocates a mapped attrset just to check whether top-level key `k` exists.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` before `?`",
			Safe:  true,
			Edits: []TextEdit{{Start: h.Span.Start, End: h.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkToStringOnStringLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	u := nixparse.UnwrapParen(arg)
	if _, ok := u.(*nixparse.StringExpr); ok {
		repl := strings.TrimSpace(a.file.Slice(u.GetSpan()))
		a.emit("PERF076", app.Span,
			"`builtins.toString` on a string literal or string interpolation is a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove redundant `builtins.toString` on string expression",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if il, ok := u.(*nixparse.IntLit); ok {
		repl := escapeNixString(il.Raw)
		a.emit("PERF076", app.Span,
			"`builtins.toString` on a static integer literal allocates a string at eval time instead of using a string literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.toString` on integer literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

func (a *analyzer) checkNoopReplaceStrings(app *nixparse.AppExpr, fromArg, toArg, strArg nixparse.Expr) bool {
	l1, ok1 := nixparse.UnwrapParen(fromArg).(*nixparse.ListExpr)
	l2, ok2 := nixparse.UnwrapParen(toArg).(*nixparse.ListExpr)
	if !ok1 || !ok2 || len(l1.Elems) != len(l2.Elems) {
		return false
	}
	noop := false
	if len(l1.Elems) == 0 {
		noop = true
	} else {
		allSame := true
		for i := range l1.Elems {
			s1, okA := nixparse.StaticString(l1.Elems[i])
			s2, okB := nixparse.StaticString(l2.Elems[i])
			if !okA || !okB || s1 != s2 {
				allSame = false
				break
			}
		}
		noop = allSame
	}
	if !noop {
		return false
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(strArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`builtins.replaceStrings` with empty or identical from/to lists is a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove no-op `builtins.replaceStrings`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkNoopRemovePrefixSuffix(app *nixparse.AppExpr, fnName, short string, affixArg, strArg nixparse.Expr) {
	affix, ok := nixparse.StaticString(affixArg)
	if !ok || affix != "" {
		return
	}
	// Skip if parent is `if hasPrefix "" s then removePrefix "" s else s` (handled by PERF141 without overlap).
	if pIf, ok := a.enclosingNonParenParent().(*nixparse.IfExpr); ok && nixparse.UnwrapParen(pIf.Then) == app {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(strArg.GetSpan())))
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s \"\" s` runs pure-Nix length/substring logic for a no-op.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove no-op `%s \"\"`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkZeroSublist(app *nixparse.AppExpr, fnName string, countArg nixparse.Expr) {
	if !isIntLitValue(countArg, "0") {
		return
	}
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s start 0 xs` always returns `[ ]`.", fnName),
		"Replace with `[ ]`.",
		&Fix{
			Title: "Replace zero-count `lib.sublist` with `[ ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
		})
}

// PERF114: Redundant non-empty guard in `lib.optionals`/`optionalString`/`optionalAttrs`:
//   - `optionals (xs != []) xs` -> `xs`
//   - `optionals (xs != []) (map/filter/concatMap f xs)` -> `map/filter/concatMap f xs`
//   - `optionalString (s != "") s` -> `s`
//   - `optionalString (xs != []) (concatStringsSep sep xs)` -> `concatStringsSep sep xs`
//   - `optionalAttrs (s != {}) s` -> `s`
func (a *analyzer) checkRedundantNonEmptyOptional(app *nixparse.AppExpr, short string, condArg, bodyArg nixparse.Expr) bool {
	b, ok := nixparse.UnwrapParen(condArg).(*nixparse.BinaryExpr)
	if !ok || b.Op != nixparse.TokNeq {
		return false
	}
	var checkedExpr nixparse.Expr
	var emptyKind string
	checkEmpty := func(e nixparse.Expr) string {
		u := nixparse.UnwrapParen(e)
		switch n := u.(type) {
		case *nixparse.ListExpr:
			if len(n.Elems) == 0 {
				return "list"
			}
		case *nixparse.StringExpr:
			if v, ok := n.StaticString(); ok && v == "" {
				return "string"
			}
		case *nixparse.AttrSetExpr:
			if !n.Rec && !n.Legacy && len(n.Bindings) == 0 {
				return "attrs"
			}
		}
		return ""
	}
	if k := checkEmpty(b.Right); k != "" {
		checkedExpr, emptyKind = b.Left, k
	} else if k := checkEmpty(b.Left); k != "" {
		checkedExpr, emptyKind = b.Right, k
	} else {
		return false
	}
	checkedPath, ok := nixparse.StaticCallPath(checkedExpr)
	if !ok {
		return false
	}

	body := nixparse.UnwrapParen(bodyArg)
	matched := false
	switch short {
	case "optionals":
		if emptyKind != "list" {
			return false
		}
		if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
			matched = true
		} else if bApp, ok := body.(*nixparse.AppExpr); ok {
			bfn, bArgs := nixparse.FlattenApp(bApp)
			if bfnName, ok := nixparse.StaticCallPath(bfn); ok && len(bArgs) == 2 {
				bs := shortFnName(bfnName)
				if bs == "map" || bs == "filter" || bs == "concatMap" {
					if lp, ok := nixparse.StaticCallPath(bArgs[1]); ok && lp == checkedPath {
						matched = true
					}
				}
			}
		}
	case "optionalString":
		if emptyKind == "string" {
			if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
				matched = true
			}
		} else if emptyKind == "list" {
			if bApp, ok := body.(*nixparse.AppExpr); ok {
				bfn, bArgs := nixparse.FlattenApp(bApp)
				if bfnName, ok := nixparse.StaticCallPath(bfn); ok {
					bs := shortFnName(bfnName)
					if bs == "concatStringsSep" && len(bArgs) == 2 {
						if lp, ok := nixparse.StaticCallPath(bArgs[1]); ok && lp == checkedPath {
							matched = true
						}
					} else if bs == "concatStrings" && len(bArgs) == 1 {
						if lp, ok := nixparse.StaticCallPath(bArgs[0]); ok && lp == checkedPath {
							matched = true
						}
					}
				}
			}
		}
	case "optionalAttrs":
		if emptyKind == "attrs" {
			if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
				matched = true
			}
		}
	}
	if !matched {
		return false
	}

	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(body.GetSpan())))
	a.emit("PERF114", app.Span,
		fmt.Sprintf("Redundant non-empty guard in `%s`: the body already evaluates to the empty value when `%s` is empty.", short, checkedPath),
		fmt.Sprintf("Remove the redundant `%s` wrapper: `%s`.", short, repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` non-empty guard", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF126: `lib.boolToString b` -> `if b then "true" else "false"`.
func (a *analyzer) checkLibBoolToString(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "boolToString" && a.withDepth == 0 {
		return
	}
	argSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(arg).GetSpan()))
	repl := a.maybeWrapLetOrIf(fmt.Sprintf(`if %s then "true" else "false"`, argSrc))
	a.emit("PERF126", app.Span,
		"`lib.boolToString` wraps a trivial `if` expression in a pure-Nix function call and `Env` allocation.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.boolToString` with inline `if ... then \"true\" else \"false\"`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF127: `lib.defaultTo d x` -> `if x == null then d else x` (when `x` is a pure atom / static select).
func (a *analyzer) checkLibDefaultTo(app *nixparse.AppExpr, fnName string, defArg, valArg nixparse.Expr) {
	if fnName == "defaultTo" && a.withDepth == 0 {
		return
	}
	if !isPureAtomOrSimpleSelect(valArg) {
		return
	}
	xSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(valArg).GetSpan()))
	dSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(defArg).GetSpan()))
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if %s == null then %s else %s", xSrc, dSrc, xSrc))
	a.emit("PERF127", app.Span,
		"`lib.defaultTo` wraps a null check in a curried pure-Nix closure, allocating two `Env` frames per call.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.defaultTo` with inline `if x == null then d else x`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
