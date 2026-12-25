package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

// PERF181: `lib.mapAttrsToList (k: _: expr) (lib.filterAttrs (k: _: pred) s)` ->
// `builtins.map (k: expr) (builtins.filter (k: pred) (builtins.attrNames s))` (or `builtins.filter` when `expr == k`).
func (a *analyzer) checkMapAttrsToListFilterAttrsUnusedValue(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	k1, v1, body1, ok1 := extractTwoArgLambda(fnArg)
	if !ok1 || k1 == "_" || k1 == v1 || usesIdent(body1, v1) {
		return false
	}
	_, faArgs, ok := matchCall(setArg, "filterAttrs")
	if !ok || len(faArgs) != 2 {
		return false
	}
	k2, v2, predBody, ok2 := extractTwoArgLambda(faArgs[0])
	if !ok2 || k2 == "_" || k2 == v2 || usesIdent(predBody, v2) {
		return false
	}
	if isIdentNamed(predBody, "true") || isIdentNamed(predBody, "false") {
		return false
	}
	filteredKeys := fmt.Sprintf("builtins.filter (%s: %s) (builtins.attrNames %s)",
		k2, strings.TrimSpace(a.file.Slice(predBody.GetSpan())), formatAsArg(a.file, faArgs[1]))
	var repl string
	if isIdentNamed(body1, k1) {
		repl = a.maybeWrapExpr(filteredKeys)
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (%s)",
			k1, strings.TrimSpace(a.file.Slice(body1.GetSpan())), filteredKeys))
	}
	a.emit("PERF181", app.Span,
		"`mapAttrsToList (k: _: ...) (filterAttrs (k: _: ...) s)` allocates two throwaway attrsets even though attribute values are never used.",
		fmt.Sprintf("Filter and map `builtins.attrNames` directly: `%s`.", repl),
		&Fix{
			Title: "Replace value-ignoring `mapAttrsToList` over `filterAttrs` with `builtins.attrNames` pipeline",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF182: Static `lib.trim "  s  "` and empty `lib.makeBinPath [ ]` / `makeLibraryPath [ ]` /
// `makeSearchPath _ [ ]` / `escapeShellArgs [ ]`.
func (a *analyzer) checkStaticLibTrim(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "trim" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	// Skip when parent is also `trim` (PERF150 unwraps outer without overlap).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, "trim"); ok && len(pArgs) == 1 &&
			nixparse.UnwrapParen(pArgs[0]) == app && isIdempotentLibCall(pFn, "trim", a.withDepth) {
			return
		}
	}
	st, ok := nixparse.UnwrapParen(arg).(*nixparse.StringExpr)
	if !ok || st.Indented {
		return
	}
	raw, ok := st.StaticString()
	if !ok {
		return
	}
	s := unescapeNixDoubleQuoted(raw)
	trimmed := strings.Trim(s, " \t\n\r")
	repl := formatNixStringLit(trimmed)
	a.emit("PERF182", app.Span,
		fmt.Sprintf("`%s` on a static string literal runs regex trimming at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.trim` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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

// PERF183: `lib.filterAttrs (k: _: pred) (builtins.mapAttrs f s)` -> `builtins.mapAttrs f (lib.filterAttrs (k: _: pred) s)`.
func (a *analyzer) checkFilterAttrsKeyOnlyOfMapAttrs(app *nixparse.AppExpr, fnName string, predArg, setArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	kParam, vParam, body, ok := extractTwoArgLambda(predArg)
	if !ok || kParam == "_" || kParam == vParam || usesIdent(body, vParam) {
		return false
	}
	if isIdentNamed(body, "true") || isIdentNamed(body, "false") {
		return false
	}
	maFn, maArgs, ok := matchCall(setArg, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return false
	}
	// Skip identity mapAttrs (PERF076 handles inner first).
	if k2, v2, b2, ok2 := extractTwoArgLambda(maArgs[0]); ok2 && k2 != v2 && isIdentNamed(b2, v2) {
		return false
	}
	_ = maFn
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs %s (%s %s %s)",
		formatAsArg(a.file, maArgs[0]), fnName, formatAsArg(a.file, predArg), formatAsArg(a.file, maArgs[1])))
	a.emit("PERF183", app.Span,
		"`filterAttrs (k: _: pred) (mapAttrs f s)` allocates thunks for every mapped attribute before discarding filtered-out keys.",
		fmt.Sprintf("Filter keys before mapping: `%s`.", repl),
		&Fix{
			Title: "Push key-only `filterAttrs` inside `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// unescapeNixDoubleQuoted decodes Nix double-quoted string escapes (\n, \r, \t, \x -> x).
func unescapeNixDoubleQuoted(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var sb strings.Builder
	sb.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			switch raw[i] {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			default:
				sb.WriteByte(raw[i])
			}
			continue
		}
		sb.WriteByte(raw[i])
	}
	return sb.String()
}
