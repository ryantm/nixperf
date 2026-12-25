package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

// asciiFoldCase mirrors Nixpkgs' `lib.toLower`/`lib.toUpper` which only transform ASCII A-Z / a-z.
func asciiToLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func asciiToUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}

// PERF146: `lib.stringToCharacters "ascii"` -> `[ "a" "s" "c" "i" "i" ]`.
func (a *analyzer) checkStaticStringToCharacters(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "stringToCharacters" && a.withDepth == 0 {
		return
	}
	// Skip `length (stringToCharacters s)` which PERF076 already simplifies to `builtins.stringLength s`.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, lArgs, ok := matchCall(pApp, "length"); ok && len(lArgs) == 1 && nixparse.UnwrapParen(lArgs[0]) == app {
			return
		}
	}
	s, ok := staticStringOf(arg)
	if !ok || !isASCII(s) || len(s) > 128 {
		return
	}
	var repl string
	if len(s) == 0 {
		repl = "[ ]"
	} else {
		chars := make([]string, len(s))
		for i := 0; i < len(s); i++ {
			chars[i] = formatNixStringLit(s[i : i+1])
		}
		repl = "[ " + strings.Join(chars, " ") + " ]"
	}
	a.emit("PERF146", app.Span,
		"`lib.stringToCharacters` on a static string literal allocates `genList` + N `substring` thunks on every evaluation.",
		fmt.Sprintf("Replace with literal character list `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.stringToCharacters` into a literal list",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF147: `lib.lists.findFirstIndex (x: x == val) default [ "a" "b" "c" ... ]`
// -> `(if builtins.isString val then { a = 0; b = 1; c = 2; ... }.${val} or default else default)`.
func (a *analyzer) checkFindFirstIndexStaticEnum(app *nixparse.AppExpr, fnName string, predArg, defArg, listArg nixparse.Expr) {
	if fnName == "findFirstIndex" && a.withDepth == 0 {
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
	var valExpr nixparse.Expr
	if isIdentNamed(bin.Left, lam.Param) && !usesIdent(bin.Right, lam.Param) {
		valExpr = bin.Right
	} else if isIdentNamed(bin.Right, lam.Param) && !usesIdent(bin.Left, lam.Param) {
		valExpr = bin.Left
	} else {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 3 {
		return
	}
	seen := make(map[string]bool, len(lst.Elems))
	entries := make([]string, 0, len(lst.Elems))
	for i, el := range lst.Elems {
		k, ok := staticStringOf(el)
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		entries = append(entries, fmt.Sprintf("%s = %d;", formatAttrBindingKey(k), i))
	}
	tableSrc := "{ " + strings.Join(entries, " ") + " }"
	if !isPureAtomOrSimpleSelect(valExpr) {
		a.emit("PERF147", app.Span,
			"`lib.lists.findFirstIndex` linearly scans a static enum list in pure Nix instead of O(log n) attrset lookup.",
			fmt.Sprintf("Index via a lookup attrset `%s.${val} or default`.", tableSrc),
			nil)
		return
	}
	valSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(valExpr).GetSpan()))
	defArgSrc := formatAsArg(a.file, defArg)
	defElseSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(defArg).GetSpan()))
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if builtins.isString %s then %s.${%s} or %s else %s",
		formatAsArg(a.file, valExpr), tableSrc, valSrc, defArgSrc, defElseSrc))
	a.emit("PERF147", app.Span,
		"`lib.lists.findFirstIndex` linearly scans a static string list in pure Nix instead of O(log n) attrset indexing.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace static-list `findFirstIndex` with O(log n) attrset index lookup",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF148: `lib.toLower "STATIC"` / `lib.toUpper "STATIC"` -> folded string literal.
func (a *analyzer) checkStaticToLowerUpper(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	// Skip when parent is the same `toLower`/`toUpper` call so PERF150 unwraps outer first without overlapping edits.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, short); ok && len(pArgs) == 1 &&
			nixparse.UnwrapParen(pArgs[0]) == app && isIdempotentLibCall(pFn, short, a.withDepth) {
			return
		}
	}
	s, ok := staticStringOf(arg)
	if !ok {
		return
	}
	var folded string
	if short == "toLower" {
		folded = asciiToLower(s)
	} else {
		folded = asciiToUpper(s)
	}
	repl := formatNixStringLit(folded)
	a.emit("PERF148", app.Span,
		fmt.Sprintf("`%s` on a static string literal runs 26-entry `builtins.replaceStrings` on every evaluation.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// extractKeyEqChain extracts `k == e1 || k == e2 || ...` into the list of RHS key expressions.
func extractKeyEqChain(e nixparse.Expr, keyParam string) ([]nixparse.Expr, bool) {
	u := nixparse.UnwrapParen(e)
	bin, ok := u.(*nixparse.BinaryExpr)
	if !ok {
		return nil, false
	}
	if bin.Op == nixparse.TokEq {
		if isIdentNamed(bin.Left, keyParam) && !usesIdent(bin.Right, keyParam) && !isNonStringLiteral(bin.Right) {
			return []nixparse.Expr{bin.Right}, true
		}
		if isIdentNamed(bin.Right, keyParam) && !usesIdent(bin.Left, keyParam) && !isNonStringLiteral(bin.Left) {
			return []nixparse.Expr{bin.Left}, true
		}
		return nil, false
	}
	if bin.Op == nixparse.TokOrOr {
		left, okL := extractKeyEqChain(bin.Left, keyParam)
		right, okR := extractKeyEqChain(bin.Right, keyParam)
		if okL && okR {
			return append(left, right...), true
		}
	}
	return nil, false
}

// extractKeyNeqChain extracts `k != e1 && k != e2 && ...` (2+ clauses) into the list of excluded key expressions.
func extractKeyNeqChain(e nixparse.Expr, keyParam string) ([]nixparse.Expr, bool) {
	u := nixparse.UnwrapParen(e)
	bin, ok := u.(*nixparse.BinaryExpr)
	if !ok {
		return nil, false
	}
	if bin.Op == nixparse.TokNeq {
		if isIdentNamed(bin.Left, keyParam) && !usesIdent(bin.Right, keyParam) && !isNonStringLiteral(bin.Right) {
			return []nixparse.Expr{bin.Right}, true
		}
		if isIdentNamed(bin.Right, keyParam) && !usesIdent(bin.Left, keyParam) && !isNonStringLiteral(bin.Left) {
			return []nixparse.Expr{bin.Left}, true
		}
		return nil, false
	}
	if bin.Op == nixparse.TokAndAnd {
		left, okL := extractKeyNeqChain(bin.Left, keyParam)
		right, okR := extractKeyNeqChain(bin.Right, keyParam)
		if okL && okR {
			return append(left, right...), true
		}
	}
	return nil, false
}
