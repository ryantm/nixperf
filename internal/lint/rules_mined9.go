package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// isPureAtomOrSimpleSelect returns true for an Ident or a static field select
// rooted at an Ident without a default (e.g., `x`, `cfg.host`, `p.path`).
// Re-referencing such an expression in `if x == null then d else x` does not
// duplicate arbitrary computation because attrset selections are memoized thunks.
func isPureAtomOrSimpleSelect(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		return true
	case *nixparse.SelectExpr:
		if n.Default != nil {
			return false
		}
		for _, seg := range n.Path {
			if seg.IsDynamic {
				return false
			}
		}
		return isPureAtomOrSimpleSelect(n.Target)
	}
	return false
}

// libPrefixFor extracts the qualifier prefix (e.g., "lib.", "pkgs.lib.", "lib.attrsets.")
// from a function call path, or falls back to "lib." if `lib` is in scope.
func (a *analyzer) libPrefixFor(fnName string, subModule string) (string, bool) {
	if idx := strings.LastIndexByte(fnName, '.'); idx >= 0 {
		prefix := fnName[:idx+1]
		// If prefix is e.g. "lib.attrsets." and caller wants a function in another submodule (like hasInfix in strings),
		// normalize "lib.strings." -> "lib." when subModule doesn't match.
		if subModule != "" && strings.HasSuffix(prefix, "."+subModule+".") {
			return prefix, true
		}
		if strings.HasSuffix(prefix, ".attrsets.") || strings.HasSuffix(prefix, ".strings.") || strings.HasSuffix(prefix, ".lists.") || strings.HasSuffix(prefix, ".trivial.") {
			// Strip submodule to get "lib." or "pkgs.lib."
			trimmed := prefix[:len(prefix)-1]
			if j := strings.LastIndexByte(trimmed, '.'); j >= 0 {
				return trimmed[:j+1], true
			}
		}
		if prefix == "attrsets." || prefix == "strings." || prefix == "lists." || prefix == "trivial." {
			if subModule != "" && prefix == subModule+"." {
				return prefix, true
			}
			if a.inScope("lib") {
				return "lib.", true
			}
			return "", false
		}
		return prefix, true
	}
	if a.inScope("lib") {
		return "lib.", true
	}
	return "", false
}

// isSingleDynKeyAttrset checks if e is `{ ${kName} = val; }` (non-rec, single binding).
func isSingleDynKeyAttrset(e nixparse.Expr, kName string) (nixparse.Expr, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) != 1 {
		return nil, false
	}
	ab, ok := as.Bindings[0].(*nixparse.AttrBinding)
	if !ok || len(ab.Path) != 1 || !ab.Path[0].IsDynamic || ab.Path[0].Dynamic == nil {
		return nil, false
	}
	if isIdentNamed(ab.Path[0].Dynamic, kName) {
		return ab.Value, true
	}
	return nil, false
}

// PERF125: `lib.concatMapAttrs` returning single `{ ${k} = expr; }` or
// `optionalAttrs`/`if cond then { ${k} = ...; } else {}` -> `builtins.mapAttrs` / `lib.filterAttrs`.
func (a *analyzer) checkConcatMapAttrsSingleKey(app *nixparse.AppExpr, fnName string, fnArg, setArg nixparse.Expr) {
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return
	}
	uBody := nixparse.UnwrapParen(body)

	// Case A: `concatMapAttrs (k: v: { ${k} = expr; }) s` -> `builtins.mapAttrs (k: v: expr) s`
	if valExpr, ok := isSingleDynKeyAttrset(uBody, kParam); ok {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
			kParam, vParam, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())), formatAsArg(a.file, setArg)))
		a.emit("PERF125", app.Span,
			"`lib.concatMapAttrs (k: v: { ${k} = ...; }) s` allocates a singleton attrset per key and merges them via `zipAttrsWith` instead of native `builtins.mapAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace single-key `concatMapAttrs` with `builtins.mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case B/C: `optionalAttrs cond { ${k} = val; }` or `if cond then { ${k} = val; } else { }`
	var condExpr, valExpr nixparse.Expr
	if _, oaArgs, ok := matchCall(uBody, "optionalAttrs"); ok && len(oaArgs) == 2 {
		if v, ok := isSingleDynKeyAttrset(oaArgs[1], kParam); ok {
			condExpr, valExpr = oaArgs[0], v
		}
	} else if ie, ok := uBody.(*nixparse.IfExpr); ok {
		if isEmptyAttrSet(ie.Else) {
			if v, ok := isSingleDynKeyAttrset(ie.Then, kParam); ok {
				condExpr, valExpr = ie.Cond, v
			}
		}
	}
	if condExpr == nil || valExpr == nil {
		return
	}

	libPfx, hasLib := a.libPrefixFor(fnName, "attrsets")
	filterFn := "lib.filterAttrs"
	if hasLib {
		filterFn = libPfx + "filterAttrs"
	}
	condSrc := strings.TrimSpace(a.file.Slice(condExpr.GetSpan()))
	setArgSrc := formatAsArg(a.file, setArg)

	if isIdentNamed(valExpr, vParam) {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s: %s: %s) %s", filterFn, kParam, vParam, condSrc, setArgSrc))
		var fix *Fix
		if hasLib {
			fix = &Fix{
				Title: "Replace filtering `concatMapAttrs` with `lib.filterAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF125", app.Span,
			"`lib.concatMapAttrs` filtering via singleton `{ ${k} = v; }` allocates per-key attrsets and merges via `zipAttrsWith`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return
	}

	// Filter + map: `builtins.mapAttrs (k: v: valExpr) (lib.filterAttrs (k: v: cond) s)`
	valSrc := strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) (%s (%s: %s: %s) %s)",
		kParam, vParam, valSrc, filterFn, kParam, vParam, condSrc, setArgSrc))
	var fix *Fix
	if hasLib {
		fix = &Fix{
			Title: "Replace filter+map `concatMapAttrs` with `builtins.mapAttrs` over `lib.filterAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF125", app.Span,
		"`lib.concatMapAttrs` with conditional `{ ${k} = expr; }` allocates singleton attrsets and merges via `zipAttrsWith`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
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

// PERF128: `builtins.length (lib.splitString sep s) > 1` (or `!= 1`, `>= 2`, `== 1`, `<= 1`, `< 2`)
// with a static non-empty `sep` -> `lib.hasInfix sep s` / `!(lib.hasInfix sep s)`.
func (a *analyzer) checkLengthSplitStringInfix(b *nixparse.BinaryExpr) bool {
	checkSide := func(lenSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		_, lenArgs, ok := matchCall(lenSide, "length")
		if !ok || len(lenArgs) != 1 {
			return false
		}
		spFnName, spArgs, ok := matchCall(lenArgs[0], "splitString")
		if !ok || len(spArgs) != 2 {
			return false
		}
		// Require a static non-empty separator: `splitString "" ""` has length 1 whereas `hasInfix "" ""` is true.
		sepVal, ok := staticStringOf(spArgs[0])
		if !ok || sepVal == "" {
			return false
		}
		var negate bool
		switch {
		case (op == nixparse.TokGt || op == nixparse.TokNeq) && isIntLitValue(numSide, "1"):
			negate = false
		case op == nixparse.TokGeq && isIntLitValue(numSide, "2"):
			negate = false
		case (op == nixparse.TokEq || op == nixparse.TokLeq) && isIntLitValue(numSide, "1"):
			negate = true
		case op == nixparse.TokLt && isIntLitValue(numSide, "2"):
			negate = true
		default:
			return false
		}
		libPfx, hasLib := a.libPrefixFor(spFnName, "strings")
		infixFn := "lib.hasInfix"
		if hasLib {
			infixFn = libPfx + "hasInfix"
		}
		callExpr := fmt.Sprintf("%s %s %s", infixFn, formatAsArg(a.file, spArgs[0]), formatAsArg(a.file, spArgs[1]))
		repl := a.maybeWrapExpr(callExpr)
		if negate {
			repl = "!(" + callExpr + ")"
		}
		var fix *Fix
		if hasLib {
			fix = &Fix{
				Title: "Replace `length (splitString sep s)` infix check with `lib.hasInfix`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF128", b.Span,
			"`length (lib.splitString sep s)` runs double-pass C++ regex splitting and allocates every substring just to test whether `sep` occurs in `s`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return true
	}
	if checkSide(b.Left, b.Right, b.Op) {
		return true
	}
	return checkSide(b.Right, b.Left, flipComparison(b.Op))
}

// isParentListToAttrsOfMapAttrsToList returns true when `matlApp` is the direct argument
// of a `listToAttrs` call handled by PERF129, preventing overlapping edits from PERF030/PERF097.
func (a *analyzer) isParentListToAttrsOfMapAttrsToList(matlApp *nixparse.AppExpr) bool {
	pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr)
	if !ok {
		return false
	}
	_, ltaArgs, ok := matchCall(pApp, "listToAttrs")
	if !ok || len(ltaArgs) != 1 || nixparse.UnwrapParen(ltaArgs[0]) != matlApp {
		return false
	}
	_, mArgs := nixparse.FlattenApp(matlApp)
	if len(mArgs) != 2 {
		return false
	}
	_, _, _, _, _, ok = extractNameValueFromMapAttrsToList(mArgs[0])
	return ok
}

// extractNameValueFromMapAttrsToList checks if fnArg is `k: v: { name = ...; value = ...; }` or `k: v: nameValuePair ... ...`.
func extractNameValueFromMapAttrsToList(fnArg nixparse.Expr) (kParam, vParam string, nameExpr, valExpr nixparse.Expr, isNVP bool, ok bool) {
	kParam, vParam, body, ok2 := extractTwoArgLambda(fnArg)
	if !ok2 || kParam == vParam {
		return "", "", nil, nil, false, false
	}
	uBody := nixparse.UnwrapParen(body)
	if _, nvpArgs, ok3 := matchCall(uBody, "nameValuePair"); ok3 && len(nvpArgs) == 2 {
		return kParam, vParam, nvpArgs[0], nvpArgs[1], true, true
	}
	if as, ok3 := uBody.(*nixparse.AttrSetExpr); ok3 && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
		var nExpr, vExpr nixparse.Expr
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
					if nb.Path[0].Static == "name" {
						nExpr = nb.Value
					} else if nb.Path[0].Static == "value" {
						vExpr = nb.Value
					}
				}
			case *nixparse.InheritBinding:
				if nb.From == nil {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic && seg.Static == "name" && kParam == "name" {
							nExpr = &nixparse.Ident{Span: seg.Span, Name: "name"}
						}
						if !seg.IsDynamic && seg.Static == "value" && vParam == "value" {
							vExpr = &nixparse.Ident{Span: seg.Span, Name: "value"}
						}
					}
				}
			}
		}
		if nExpr != nil && vExpr != nil {
			return kParam, vParam, nExpr, vExpr, false, true
		}
	}
	return "", "", nil, nil, false, false
}

// PERF129: `builtins.listToAttrs (lib.mapAttrsToList (k: v: ...) s)`.
//   - Same key (`name = k`): -> `builtins.mapAttrs (k: v: valExpr) s`
//   - Renamed key with `nameValuePair`: -> `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (k: v: { name = nameExpr; value = valExpr; }) s))`
func (a *analyzer) checkListToAttrsOfMapAttrsToList(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, mArgs, ok := matchCall(arg, "mapAttrsToList")
	if !ok || len(mArgs) != 2 {
		return
	}
	kParam, vParam, nameExpr, valExpr, isNVP, ok := extractNameValueFromMapAttrsToList(mArgs[0])
	if !ok {
		return
	}
	setArg := mArgs[1]
	valSrc := strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))

	if kParam != "_" && isIdentNamed(nameExpr, kParam) {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
			kParam, vParam, valSrc, formatAsArg(a.file, setArg)))
		a.emit("PERF129", app.Span,
			"`listToAttrs (mapAttrsToList (k: v: { name = k; value = ...; }) s)` allocates an intermediate attrset, value list, and re-sorts keys via `listToAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace key-preserving `listToAttrs (mapAttrsToList ...)` with `builtins.mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	if isNVP {
		nameSrc := strings.TrimSpace(a.file.Slice(nameExpr.GetSpan()))
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (%s: %s: { name = %s; value = %s; }) %s))",
			kParam, vParam, nameSrc, valSrc, formatAsArg(a.file, setArg)))
		a.emit("PERF129", app.Span,
			"`listToAttrs (mapAttrsToList (k: v: lib.nameValuePair ...) s)` pays pure-Nix `mapAttrsToList` and curried `nameValuePair` closure overhead per key.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Inline `mapAttrsToList` and `nameValuePair` into `builtins.listToAttrs`/`attrValues`/`mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF130: `lib.compareLists lib.compare a b <op> 0` -> `a <op> b` (and advisory on bare `lib.compareLists lib.compare`).
func (a *analyzer) checkCompareListsZeroCmp(b *nixparse.BinaryExpr) bool {
	checkSide := func(cmpSide, zeroSide nixparse.Expr, op nixparse.TokenKind) bool {
		if !isIntLitZero(zeroSide) {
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
			if (nixparse.UnwrapParen(pBin.Left) == app && isIntLitZero(pBin.Right)) ||
				(nixparse.UnwrapParen(pBin.Right) == app && isIntLitZero(pBin.Left)) {
				return
			}
		}
	}
	a.emit("PERF130", app.Span,
		"`lib.compareLists lib.compare` runs O(n^2) pure-Nix `tail` recursion instead of native C++ lexicographical list comparison.",
		"Compare lists directly with `<`, `>`, `<=`, `>=`, `==`, or `!=` (99.5%–100% fewer GC allocations).",
		nil)
}

// PERF131: `lib.isDerivation x` inside a traversal loop -> `(x.type or null) == "derivation"`.
func (a *analyzer) checkLibIsDerivationInLoop(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if a.loopDepth == 0 {
		return
	}
	if fnName == "isDerivation" && a.withDepth == 0 {
		return
	}
	target := formatAsSelectTarget(a.file, arg)
	repl := a.maybeWrapExpr(fmt.Sprintf(`(%s.type or null) == "derivation"`, target))
	a.emit("PERF131", app.Span,
		"`lib.isDerivation` inside a traversal loop adds a pure-Nix function call and `Env` frame on every element.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.isDerivation` as `(x.type or null) == \"derivation\"`",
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

// isInjectiveKeyExpr returns true if `e` is an interpolated string with static prefix/suffix
// around `kParam` (e.g. `"nixos-${n}"` or `"${n}-dev"`), guaranteeing 1-to-1 key renaming.
func isInjectiveKeyExpr(e nixparse.Expr, kParam string) bool {
	se, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return false
	}
	sawParam := false
	for _, p := range se.Parts {
		if p.IsExpr {
			if isIdentNamed(p.Expr, kParam) && !sawParam {
				sawParam = true
			} else {
				return false
			}
		}
	}
	return sawParam
}

// isParentMapAttrsOfGenAttrs returns true when `nvpApp` is inside a `mapAttrs' ... (genAttrs ...)`
// handled by PERF133, so PERF057 does not emit an overlapping edit.
func (a *analyzer) isParentMapAttrsOfGenAttrs(mapPrimeApp *nixparse.AppExpr) bool {
	_, args := nixparse.FlattenApp(mapPrimeApp)
	if len(args) != 2 {
		return false
	}
	_, gaArgs, ok := matchCall(args[1], "genAttrs")
	return ok && len(gaArgs) == 2
}

// PERF133: `lib.mapAttrs` / `lib.mapAttrs'` over `lib.genAttrs xs f` allocates two attrsets via `listToAttrs`.
func (a *analyzer) checkMapAttrsOfGenAttrs(app *nixparse.AppExpr, isPrime bool, outerFn, setArg nixparse.Expr) bool {
	_, gaArgs, ok := matchCall(setArg, "genAttrs")
	if !ok || len(gaArgs) != 2 {
		return false
	}
	xsArg, innerFn := gaArgs[0], gaArgs[1]
	xsArgSrc := formatAsArg(a.file, xsArg)

	if !isPrime {
		// `mapAttrs (k: v: gBody) (genAttrs xs innerFn)`
		kParam, vParam, gBody, ok := extractTwoArgLambda(outerFn)
		if !ok || kParam == vParam {
			a.emit("PERF133", app.Span,
				"`mapAttrs` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` and immediately copies it.",
				"Compute the final value in a single `builtins.listToAttrs (builtins.map (k: { name = k; value = ...; }) xs)` pass.",
				nil)
			return true
		}
		used := freeVars(gBody)
		for k := range freeVars(innerFn) {
			used[k] = true
		}
		kVar := kParam
		if kVar == "_" {
			kVar = freshParam("k", used)
		}
		valCompute := fmt.Sprintf("%s %s", formatAsArg(a.file, innerFn), kVar)
		if lam, ok := nixparse.UnwrapParen(innerFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
			if lam.Param == kVar {
				valCompute = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
			} else if !usesIdent(lam.Body, kVar) {
				valCompute = fmt.Sprintf("let %s = %s; in %s", lam.Param, kVar, strings.TrimSpace(a.file.Slice(lam.Body.GetSpan())))
			}
		}
		gBodySrc := strings.TrimSpace(a.file.Slice(gBody.GetSpan()))
		var valRHS string
		if !usesIdent(gBody, vParam) || vParam == "_" {
			valRHS = gBodySrc
		} else {
			valRHS = fmt.Sprintf("let %s = %s; in %s", vParam, valCompute, gBodySrc)
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.map (%s: { name = %s; value = %s; }) %s)",
			kVar, kVar, valRHS, xsArgSrc))
		a.emit("PERF133", app.Span,
			"`mapAttrs` over `lib.genAttrs` constructs an intermediate attrset via `listToAttrs` and immediately copies it.",
			fmt.Sprintf("Fuse into one pass: `%s`.", repl),
			&Fix{
				Title: "Fuse `mapAttrs` over `lib.genAttrs` into a single `listToAttrs`/`map` pass",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	// `mapAttrs' outerFn (genAttrs xs innerFn)`
	var kVar string
	var nameExpr, valExpr nixparse.Expr
	var vParam string
	// Form 1: curried 1-arg lambda `n: lib.nameValuePair "prefix-${n}"` (like Mic92_dotfiles!)
	if lam1, ok := nixparse.UnwrapParen(outerFn).(*nixparse.LambdaExpr); ok && !lam1.HasFormals && lam1.Param != "" {
		if _, nvpArgs, ok2 := matchCall(lam1.Body, "nameValuePair"); ok2 && len(nvpArgs) == 1 {
			kVar = lam1.Param
			nameExpr = nvpArgs[0]
		}
	}
	// Form 2: 2-arg lambda `k: v: nameValuePair kExpr vExpr` or `{ name = kExpr; value = vExpr; }`
	if nameExpr == nil {
		kp, vp, ne, ve, _, ok2 := extractNameValueFromMapAttrsToList(outerFn)
		if ok2 {
			kVar, vParam, nameExpr, valExpr = kp, vp, ne, ve
		}
	}

	if nameExpr != nil && kVar != "_" && isInjectiveKeyExpr(nameExpr, kVar) {
		valCompute := fmt.Sprintf("%s %s", formatAsArg(a.file, innerFn), kVar)
		if lam, ok := nixparse.UnwrapParen(innerFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
			if lam.Param == kVar {
				valCompute = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
			} else if !usesIdent(lam.Body, kVar) {
				valCompute = fmt.Sprintf("let %s = %s; in %s", lam.Param, kVar, strings.TrimSpace(a.file.Slice(lam.Body.GetSpan())))
			}
		}
		var valRHS string
		if valExpr == nil || (vParam != "" && isIdentNamed(valExpr, vParam)) {
			valRHS = valCompute
		} else if vParam == "_" || !usesIdent(valExpr, vParam) {
			valRHS = strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))
		} else {
			valRHS = fmt.Sprintf("let %s = %s; in %s", vParam, valCompute, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())))
		}
		nameSrc := strings.TrimSpace(a.file.Slice(nameExpr.GetSpan()))
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.map (%s: { name = %s; value = %s; }) %s)",
			kVar, nameSrc, valRHS, xsArgSrc))
		a.emit("PERF133", app.Span,
			"`lib.mapAttrs'` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` only to extract keys and call `listToAttrs` a second time.",
			fmt.Sprintf("Fuse into one pass: `%s`.", repl),
			&Fix{
				Title: "Fuse `mapAttrs'` over `lib.genAttrs` into a single `listToAttrs`/`map` pass",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	a.emit("PERF133", app.Span,
		"`lib.mapAttrs'` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` only to extract keys and rebuild it a second time.",
		"Fuse into a single `builtins.listToAttrs (builtins.map ... xs)` pass.",
		nil)
	return true
}
