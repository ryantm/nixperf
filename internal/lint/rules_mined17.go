package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isPrintableASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// escapeNixRegex matches nixpkgs `lib.strings.escapeRegex` exactly:
// escapes \ [ { ( ) ^ $ ? * + | .
func escapeNixRegex(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '[', '{', '(', ')', '^', '$', '?', '*', '+', '|', '.':
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// PERF163: `lib.mkIf true body` -> `body`, and `lib.mkMerge` containing `lib.mkIf false ...` branches.
func (a *analyzer) checkMkIfConstTrue(app *nixparse.AppExpr, fnName string, condArg, bodyArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	if !isIdentNamed(condArg, "true") {
		return false
	}
	// Skip when inside a `mkMerge` that will handle/rewrite it cleanly? No, `mkIf true body` inside `mkMerge`
	// can safely unwrap to `body` unless `mkMerge` already emitted a fix on the outer span (checked by hasOverlappingFix).
	repl := strings.TrimSpace(a.file.Slice(bodyArg.GetSpan()))
	a.emit("PERF163", app.Span,
		fmt.Sprintf("`%s true ...` wraps the module definition in a constant-true `_type = \"if\"` node that `evalModules` must discharge.", fnName),
		fmt.Sprintf("Unwrap directly: `%s`.", repl),
		&Fix{
			Title: "Remove redundant `lib.mkIf true` wrapper",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkMkMergeWithMkIfFalse(app *nixparse.AppExpr, fn nixparse.Expr, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 2 {
		return false
	}
	var kept []nixparse.Expr
	removed := 0
	for _, el := range lst.Elems {
		if mFn, mArgs, ok := matchCall(el, "mkIf"); ok && len(mArgs) == 2 &&
			(mFn == "mkIf" || mFn == "lib.mkIf" || mFn == "lib.modules.mkIf") &&
			isIdentNamed(mArgs[0], "false") {
			removed++
			continue
		}
		kept = append(kept, el)
	}
	if removed == 0 || len(kept) == 0 {
		return false
	}
	var repl string
	if len(kept) == 1 {
		repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(kept[0].GetSpan())))
	} else {
		elems := make([]string, len(kept))
		for i, k := range kept {
			elems[i] = strings.TrimSpace(a.file.Slice(k.GetSpan()))
		}
		repl = a.maybeWrapExpr(fmt.Sprintf("%s [ %s ]",
			strings.TrimSpace(a.file.Slice(fn.GetSpan())), strings.Join(elems, " ")))
	}
	a.emit("PERF163", app.Span,
		fmt.Sprintf("`lib.mkMerge` contains %d constant-false `mkIf false` branch(es) that `evalModules` still allocates and discards.", removed),
		fmt.Sprintf("Remove dead `mkIf false` branches: `%s`.", repl),
		&Fix{
			Title: "Remove dead `mkIf false` branch from `lib.mkMerge`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF164: `lib.hasSuffix "lit" s` inside a traversal loop -> `builtins.match ".*<escaped>" s != null`.
func (a *analyzer) checkLibHasSuffixStaticInLoop(app *nixparse.AppExpr, fnName string, sufArg, strArg nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == "hasSuffix" && a.withDepth == 0 {
		return
	}
	// Do not interfere with PERF094 eta-reduction (`x: lib.hasSuffix "lit" x`).
	if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" && isIdentNamed(strArg, pLam.Param) {
		return
	}
	suf, ok := staticStringOf(sufArg)
	if !ok || !isPrintableASCII(suf) {
		return
	}
	regexLit := formatNixStringLit(".*" + escapeNixRegex(suf))
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.match %s %s != null", regexLit, formatAsArg(a.file, strArg)))
	a.emit("PERF164", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop allocates curried closures and computes string lengths on every element.", fnName, suf),
		fmt.Sprintf("Replace with native C++ `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasSuffix` as `builtins.match`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF165: `lib.hasInfix "lit" s` inside a traversal loop -> `builtins.match ".*<escaped>.*" "${s}" != null`.
func (a *analyzer) checkLibHasInfixStaticInLoop(app *nixparse.AppExpr, fnName string, infArg, strArg nixparse.Expr) {
	if a.loopDepth == 0 || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == "hasInfix" && a.withDepth == 0 {
		return
	}
	// Do not interfere with PERF094 eta-reduction (`x: lib.hasInfix "lit" x`).
	if pLam, ok := a.enclosingNonParenParent().(*nixparse.LambdaExpr); ok && !pLam.HasFormals && pLam.Param != "" && isIdentNamed(strArg, pLam.Param) {
		return
	}
	inf, ok := staticStringOf(infArg)
	if !ok || !isPrintableASCII(inf) {
		return
	}
	regexLit := formatNixStringLit(".*" + escapeNixRegex(inf) + ".*")
	var target string
	if _, isStr := nixparse.UnwrapParen(strArg).(*nixparse.StringExpr); isStr {
		target = formatAsArg(a.file, strArg)
	} else {
		target = fmt.Sprintf(`"${%s}"`, strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(strArg).GetSpan())))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.match %s %s != null", regexLit, target))
	a.emit("PERF165", app.Span,
		fmt.Sprintf("`%s %q ...` inside a traversal loop re-runs `escapeRegex` and allocates curried closures on every element.", fnName, inf),
		fmt.Sprintf("Replace with native C++ `%s`.", repl),
		&Fix{
			Title: "Inline loop-body static `lib.hasInfix` as `builtins.match`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
