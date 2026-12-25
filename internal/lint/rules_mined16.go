package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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
	pref, ok := staticStringOf(prefArg)
	if !ok || len(pref) == 0 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.substring 0 %d %s == %s",
		len(pref), formatAsArg(a.file, strArg), formatNixStringLit(pref)))
	a.emit("PERF159", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop allocates curried closures and computes `stringLength` on every element.", fnName, pref),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasPrefix` as `builtins.substring` comparison",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF160: `lib.concatLines [ ... ]` on empty or small static-string list literals.
func (a *analyzer) checkLibConcatLinesSmallLiteral(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "concatLines" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 8 {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF160", app.Span,
			"`lib.concatLines [ ]` always evaluates to `\"\"`.",
			`Replace with "".`,
			&Fix{
				Title: `Replace empty lib.concatLines [ ] with ""`,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
		return
	}
	var sb strings.Builder
	for _, el := range lst.Elems {
		s, ok := staticStringOf(el)
		if !ok {
			return
		}
		sb.WriteString(s)
		sb.WriteByte('\n')
	}
	repl := formatNixStringLit(sb.String())
	a.emit("PERF160", app.Span,
		fmt.Sprintf("`%s` on a static %d-element string list allocates a list and runs `concatStringsSep` at eval time.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with constant string literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.concatLines` list into string literal",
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
		fnName, optArgs, ok := matchCall(op, "optionalString")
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
		s, ok := staticStringOf(optArgs[1])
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
					item0.fnName, formatAsArg(a.file, item0.cond), formatNixStringLit(sb.String())))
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
	a.emit("PERF161", b.Span,
		"Adjacent `optionalString` calls guarded by the same condition evaluate the condition repeatedly and concatenate intermediate strings.",
		fmt.Sprintf("Merge into one `optionalString`: `%s`.", repl),
		&Fix{
			Title: "Merge adjacent same-condition `optionalString` static literals",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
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
	sepElem := formatAsListElem(a.file, sepArg)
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
