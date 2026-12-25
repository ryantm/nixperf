package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isCheapExprForAny(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit:
		return true
	case *nixparse.StringExpr:
		_, ok := n.StaticString()
		return ok
	case *nixparse.SelectExpr:
		return isPureAtomOrSimpleSelect(n)
	}
	return false
}

// formatAttrBindingKey formats a static string key for use as a Nix attrset binding LHS.
func formatAttrBindingKey(name string) string {
	if isNixIdentBare(name) {
		return name
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$':
			if i+1 < len(name) && name[i+1] == '{' {
				b.WriteString(`\${`)
				i++
			} else {
				b.WriteByte('$')
			}
		default:
			b.WriteByte(name[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// PERF134: `builtins.any (x: x == val) xs` -> `builtins.elem val xs`,
// `builtins.all (x: x != val) xs` -> `!(builtins.elem val xs)`.
func (a *analyzer) checkAnyEqOrAllNeqOverElem(app *nixparse.AppExpr, kind string, predArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	bin, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr)
	if !ok {
		return
	}
	if kind == "any" && bin.Op != nixparse.TokEq {
		return
	}
	if kind == "all" && bin.Op != nixparse.TokNeq {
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
	elemCall := fmt.Sprintf("builtins.elem %s %s", formatAsArg(a.file, valExpr), formatAsArg(a.file, listArg))
	if kind == "any" {
		repl := a.maybeWrapExpr(elemCall)
		a.emit("PERF134", app.Span,
			"`any (x: x == val) xs` dispatches a Nix closure and allocates an `Env` per element instead of C++ `builtins.elem`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `any (x: x == val) xs` with `builtins.elem val xs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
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
	// Let PERF076 handle identity `map (x: x)` or `map lib.id`.
	if isIdentityFnExpr(mapArgs[0]) {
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
func (a *analyzer) checkNestedFilter(app *nixparse.AppExpr, outerPred, listArg nixparse.Expr) {
	// Skip inner `filter` when parent is an outer fusable `filter`, so 3+ deep chains fuse cleanly from outside in.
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
	outerLam, ok1 := nixparse.UnwrapParen(outerPred).(*nixparse.LambdaExpr)
	if !ok1 || outerLam.HasFormals || outerLam.Param == "" {
		return
	}
	_, innerArgs, ok := matchCall(listArg, "filter")
	if !ok || len(innerArgs) != 2 {
		return
	}
	innerLam, ok2 := nixparse.UnwrapParen(innerArgs[0]).(*nixparse.LambdaExpr)
	if !ok2 || innerLam.HasFormals || innerLam.Param == "" {
		return
	}
	// Only auto-fuse when parameter names match (or outer doesn't reference its param) so no renaming bugs occur.
	pParam := innerLam.Param
	if outerLam.Param != innerLam.Param {
		if outerLam.Param != "_" && usesIdent(outerLam.Body, outerLam.Param) {
			return
		}
	}
	// Collect any further nested inline-lambda filters with compatible param names.
	conds := []nixparse.Expr{outerLam.Body, innerLam.Body}
	curList := innerArgs[1]
	for {
		_, nextArgs, ok := matchCall(curList, "filter")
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
}

// PERF137: `builtins.removeAttrs (builtins.removeAttrs s a) b` -> `builtins.removeAttrs s (a ++ b)`
// (or merged list literal `[ a1 b1 ... ]`).
func (a *analyzer) checkNestedRemoveAttrs(app *nixparse.AppExpr, setArg, keysArg nixparse.Expr) {
	// Skip inner call when parent is an outer `removeAttrs` whose first arg is this call.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "removeAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[0]) == app {
			return
		}
	}
	_, innerArgs, ok := matchCall(setArg, "removeAttrs")
	if !ok || len(innerArgs) != 2 {
		return
	}
	// Flatten arbitrary chain: removeAttrs (removeAttrs (removeAttrs s k1) k2) k3
	keyLists := []nixparse.Expr{keysArg, innerArgs[1]}
	baseSet := innerArgs[0]
	for {
		_, nextArgs, ok := matchCall(baseSet, "removeAttrs")
		if !ok || len(nextArgs) != 2 {
			break
		}
		keyLists = append(keyLists, nextArgs[1])
		baseSet = nextArgs[0]
	}
	// Reverse to original inner-to-outer order
	for i, j := 0, len(keyLists)-1; i < j; i, j = i+1, j-1 {
		keyLists[i], keyLists[j] = keyLists[j], keyLists[i]
	}

	allLiterals := true
	var mergedElems []string
	for _, kl := range keyLists {
		lst, ok := nixparse.UnwrapParen(kl).(*nixparse.ListExpr)
		if !ok {
			allLiterals = false
			break
		}
		for _, el := range lst.Elems {
			mergedElems = append(mergedElems, formatAsListElem(a.file, el))
		}
	}

	var combinedKeys string
	if allLiterals {
		if len(mergedElems) == 0 {
			combinedKeys = "[ ]"
		} else {
			combinedKeys = "[ " + strings.Join(mergedElems, " ") + " ]"
		}
	} else {
		parts := make([]string, len(keyLists))
		for i, kl := range keyLists {
			parts[i] = formatAsEqOperand(a.file, kl)
		}
		combinedKeys = "(" + strings.Join(parts, " ++ ") + ")"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s %s", formatAsArg(a.file, baseSet), combinedKeys))
	a.emit("PERF137", app.Span,
		"Nested `builtins.removeAttrs` copies the entire attrset binding array multiple times instead of removing all keys in one pass.",
		fmt.Sprintf("Combine into one call: `%s`.", repl),
		&Fix{
			Title: "Combine nested `builtins.removeAttrs` into a single call",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF138: `lib.concatLines (map (x: "...") xs)` -> `builtins.concatStringsSep "" (builtins.map (x: "...\n") xs)`.
func (a *analyzer) checkConcatLinesOfMapString(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, mapArgs, ok := matchCall(arg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	lam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	se, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.StringExpr)
	if !ok || se.Indented {
		return
	}
	rawStr := a.file.Slice(se.Span)
	if len(rawStr) < 2 || rawStr[0] != '"' || rawStr[len(rawStr)-1] != '"' {
		return
	}
	withNL := rawStr[:len(rawStr)-1] + `\n"`
	repl := a.maybeWrapExpr(fmt.Sprintf(`builtins.concatStringsSep "" (builtins.map (%s: %s) %s)`,
		lam.Param, withNL, formatAsArg(a.file, mapArgs[1])))
	a.emit("PERF138", app.Span,
		"`lib.concatLines (map (x: \"...\") xs)` runs two `map` passes (mapping strings, then appending `\"\\n\"` to each) instead of a single `builtins.map`.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse `lib.concatLines (map ...)` into single-pass `builtins.concatStringsSep \"\"`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF139: `builtins.listToAttrs [ { name = "a"; value = v1; } ... ]` (all static distinct keys) -> `{ a = v1; ... }`.
func (a *analyzer) checkStaticListToAttrsLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	seen := make(map[string]bool, len(lst.Elems))
	bindings := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		u := nixparse.UnwrapParen(el)
		var keyStr string
		var valExpr nixparse.Expr
		if as, ok := u.(*nixparse.AttrSetExpr); ok && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
			hasKey := false
			for _, b := range as.Bindings {
				ab, ok := b.(*nixparse.AttrBinding)
				if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
					return
				}
				switch ab.Path[0].Static {
				case "name":
					k, ok := staticStringOf(ab.Value)
					if !ok {
						return
					}
					keyStr, hasKey = k, true
				case "value":
					valExpr = ab.Value
				default:
					return
				}
			}
			if !hasKey || valExpr == nil {
				return
			}
		} else if _, nvpArgs, ok := matchCall(u, "nameValuePair"); ok && len(nvpArgs) == 2 {
			k, ok := staticStringOf(nvpArgs[0])
			if !ok {
				return
			}
			keyStr, valExpr = k, nvpArgs[1]
		} else {
			return
		}
		if seen[keyStr] {
			return
		}
		seen[keyStr] = true
		bindings = append(bindings, fmt.Sprintf("%s = %s;", formatAttrBindingKey(keyStr), strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))))
	}
	repl := "{ " + strings.Join(bindings, " ") + " }"
	a.emit("PERF139", app.Span,
		"`builtins.listToAttrs` on a static list of `{ name; value; }` literals allocates a list, N wrapper attrsets, and sorts keys at eval time instead of using an attrset literal.",
		fmt.Sprintf("Replace with literal attrset `%s`.", repl),
		&Fix{
			Title: "Replace static `builtins.listToAttrs` with direct attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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

// PERF016 upgrade: `builtins.path { path = ./.; ... }` without a `filter` attribute.
func (a *analyzer) checkUnfilteredBuiltinsPath(app *nixparse.AppExpr, arg nixparse.Expr) {
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok || as.Legacy {
		return
	}
	var rootLit string
	hasFilter := false
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				if nb.Path[0].Static == "path" {
					if p, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
						if lit, static := p.StaticPath(); static && isRootOrParentPath(lit) {
							rootLit = lit
						}
					}
				} else if nb.Path[0].Static == "filter" {
					hasFilter = true
				}
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == "filter" {
					hasFilter = true
				}
			}
		}
	}
	if rootLit != "" && !hasFilter {
		a.emit("PERF016", app.Span,
			fmt.Sprintf("Unfiltered `builtins.path { path = %s; ... }` without `filter` copies the entire working/parent tree into `/nix/store` on evaluation.", rootLit),
			fmt.Sprintf("Add a `filter = ...;` predicate or use `lib.fileset.toSource` / `lib.cleanSource %s`.", rootLit),
			nil)
	}
}
