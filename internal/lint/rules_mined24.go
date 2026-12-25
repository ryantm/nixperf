package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

// PERF189: Static `lib.removePrefix` / `lib.removeSuffix` / `lib.hasPrefix` / `lib.hasSuffix` / `lib.hasInfix`
// on constant double-quoted strings, plus empty-prefix/suffix `removePrefix "" s` / `removeSuffix "" s` -> `s`.
func (a *analyzer) checkStaticRemoveOrHasStringOp(app *nixparse.AppExpr, fnName, short string, firstArg, secondArg nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	st1, ok := nixparse.UnwrapParen(firstArg).(*nixparse.StringExpr)
	if !ok || st1.Indented {
		return false
	}
	raw1, ok := st1.StaticString()
	if !ok {
		return false
	}
	pat := unescapeNixDoubleQuoted(raw1)

	// No-op empty prefix/suffix removal for any target expression `s`:
	if (short == "removePrefix" || short == "removeSuffix") && pat == "" {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(secondArg.GetSpan())))
		a.emit("PERF189", app.Span,
			fmt.Sprintf("`%s \"\" s` runs pure-Nix string slicing for an empty affix (always a no-op).", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Remove no-op `%s \"\"`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	// Both arguments static double-quoted strings: fold at lint time.
	st2, ok := nixparse.UnwrapParen(secondArg).(*nixparse.StringExpr)
	if !ok || st2.Indented {
		return false
	}
	raw2, ok := st2.StaticString()
	if !ok {
		return false
	}
	s := unescapeNixDoubleQuoted(raw2)

	var repl string
	switch short {
	case "removePrefix":
		repl = formatNixStringLit(strings.TrimPrefix(s, pat))
	case "removeSuffix":
		repl = formatNixStringLit(strings.TrimSuffix(s, pat))
	case "hasPrefix":
		if strings.HasPrefix(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	case "hasSuffix":
		if strings.HasSuffix(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	case "hasInfix":
		if strings.Contains(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	default:
		return false
	}
	a.emit("PERF189", app.Span,
		fmt.Sprintf("`%s` on constant string literals runs pure-Nix string inspection at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into constant literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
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
	if !isIntLitZero(countArg) {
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
