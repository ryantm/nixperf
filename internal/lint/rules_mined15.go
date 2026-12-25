package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func formatAsConcatOperand(file *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(file.Slice(e.GetSpan()))
	u := nixparse.UnwrapParen(e)
	if u != e {
		return raw
	}
	switch n := u.(type) {
	case *nixparse.IfExpr, *nixparse.LetExpr, *nixparse.WithExpr, *nixparse.AssertExpr, *nixparse.LambdaExpr:
		return "(" + raw + ")"
	case *nixparse.UnaryExpr:
		if n.Op == nixparse.TokNot {
			return "(" + raw + ")"
		}
	case *nixparse.BinaryExpr:
		if n.Op != nixparse.TokConcat {
			return "(" + raw + ")"
		}
	}
	return raw
}

func (a *analyzer) maybeWrapConcatExpr(expr string) string {
	p := a.parent()
	switch pn := p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.ListExpr, *nixparse.UnaryExpr, *nixparse.HasAttrExpr:
		return "(" + expr + ")"
	case *nixparse.BinaryExpr:
		if pn.Op == nixparse.TokConcat {
			return "(" + expr + ")"
		}
	}
	return expr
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

func extractSignedIntLit(e nixparse.Expr) (int64, bool) {
	u := nixparse.UnwrapParen(e)
	if il, ok := u.(*nixparse.IntLit); ok {
		v, err := strconv.ParseInt(il.Raw, 10, 64)
		return v, err == nil
	}
	if un, ok := u.(*nixparse.UnaryExpr); ok && un.Op == nixparse.TokMinus {
		if il, ok := nixparse.UnwrapParen(un.Expr).(*nixparse.IntLit); ok {
			v, err := strconv.ParseInt("-"+il.Raw, 10, 64)
			return v, err == nil
		}
	}
	return 0, false
}

// PERF158: Small static `lib.range a b` (<= 17 elements) and static decimal `lib.toInt "42"` / `lib.toIntBase10 "42"`.
func (a *analyzer) checkStaticLibRange(app *nixparse.AppExpr, fnName string, firstArg, lastArg nixparse.Expr) {
	if fnName == "range" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	first, ok1 := extractSignedIntLit(firstArg)
	last, ok2 := extractSignedIntLit(lastArg)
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
	s, ok := staticStringOf(arg)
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
