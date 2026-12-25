package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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
	a.emit("PERF175", b.Span,
		fmt.Sprintf("Complementary `%s c a` and `%s (!c) b` evaluate both branches and run `%s` instead of a single native `if ... then ... else ...`.", wantFn, wantFn, strings.TrimSpace(opSep)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace complementary `%s` pair with native `if ... then ... else ...`", wantFn),
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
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
	if isIntLitZero(initExpr) {
		repl = a.maybeWrapExpr("builtins.length " + formatAsArg(a.file, listExpr))
	} else if _, isInt := extractSignedIntLit(initExpr); isInt {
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

// PERF177: `builtins.concatStringsSep sep (lib.optional c s)` -> `if c then s else ""`.
func (a *analyzer) checkConcatStringsSepOfOptional(app *nixparse.AppExpr, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	optFn, optArgs, ok := matchCall(listArg, "optional")
	if !ok || len(optArgs) != 2 {
		return
	}
	if optFn != "optional" && optFn != "lib.optional" && optFn != "lib.lists.optional" && optFn != "lists.optional" {
		return
	}
	if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
		return
	}
	repl := a.maybeWrapLetOrIf(fmt.Sprintf(`if %s then %s else ""`,
		strings.TrimSpace(a.file.Slice(optArgs[0].GetSpan())),
		strings.TrimSpace(a.file.Slice(optArgs[1].GetSpan()))))
	a.emit("PERF177", app.Span,
		"`concatStringsSep sep (lib.optional cond s)` allocates a singleton list and runs `concatStringsSep` for at most one string.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `concatStringsSep` over `lib.optional` with `if ... then ... else \"\"`",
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
	litStr, ok := staticStringOf(litExpr)
	if !ok {
		return
	}
	litNix := formatNixStringLit(litStr)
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

func isSimpleDotNumericVersion(s string) bool {
	if s == "" || s[0] == '.' || s[len(s)-1] == '.' {
		return false
	}
	prevDot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if prevDot {
				return false
			}
			prevDot = true
		} else if c >= '0' && c <= '9' {
			prevDot = false
		} else {
			return false
		}
	}
	return true
}

// PERF179: Static `lib.versions.major`/`minor`/`patch`/`majorMinor` on constant dotted-numeric version strings.
func (a *analyzer) checkStaticLibVersions(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	v, ok := staticStringOf(arg)
	if !ok || !isSimpleDotNumericVersion(v) {
		return
	}
	parts := strings.Split(v, ".")
	var out string
	switch short {
	case "major":
		if len(parts) < 1 {
			return
		}
		out = parts[0]
	case "minor":
		if len(parts) < 2 {
			return
		}
		out = parts[1]
	case "patch":
		if len(parts) < 3 {
			return
		}
		out = parts[2]
	case "majorMinor":
		if len(parts) < 2 {
			return
		}
		out = parts[0] + "." + parts[1]
	default:
		return
	}
	repl := formatNixStringLit(out)
	a.emit("PERF179", app.Span,
		fmt.Sprintf("`%s %q` runs `splitVersion` and pure-Nix list slicing at evaluation time for a constant version string.", fnName, v),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `lib.versions.%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
