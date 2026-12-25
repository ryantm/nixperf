package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// normalizedCondKey returns a canonical whitespace-collapsed string for comparing pure conditions,
// returning ("", false) if the expression contains comments or trace calls.
func normalizedCondKey(file *nixparse.File, e nixparse.Expr) (string, bool) {
	u := nixparse.UnwrapParen(e)
	raw := strings.TrimSpace(file.Slice(u.GetSpan()))
	if raw == "" || strings.Contains(raw, "#") || strings.Contains(raw, "/*") || strings.Contains(raw, "trace") {
		return "", false
	}
	return strings.Join(strings.Fields(raw), " "), true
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
