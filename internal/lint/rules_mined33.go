package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF222: `lib.filterAttrs (k: _: k == "key") s` -> `if s ? key then { inherit (s) key; } else { }`
// (or `if builtins.hasAttr "a.b" s then { "a.b" = s."a.b"; } else { }` for non-identifier static keys).
func (a *analyzer) checkFilterAttrsSingleKeyEq(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	// Skip if parent is `attrNames`, `attrValues`, or another `filterAttrs`.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "attrNames"); ok && len(pArgs) == 1 && nixparse.UnwrapParen(pArgs[0]) == app {
			return false
		}
		if _, pArgs, ok := matchCall(pApp, "attrValues"); ok && len(pArgs) == 1 && nixparse.UnwrapParen(pArgs[0]) == app {
			return false
		}
		if _, pArgs, ok := matchCall(pApp, "filterAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return false
		}
	}
	keyParam, valParam, body, ok := extractTwoArgLambda(predArg)
	if !ok || usesIdent(body, valParam) {
		return false
	}
	b, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr)
	if !ok || b.Op != nixparse.TokEq {
		return false
	}
	var keyExpr nixparse.Expr
	if isIdentNamed(b.Left, keyParam) && !usesIdent(b.Right, keyParam) {
		keyExpr = b.Right
	} else if isIdentNamed(b.Right, keyParam) && !usesIdent(b.Left, keyParam) {
		keyExpr = b.Left
	} else {
		return false
	}
	// Only auto-fix when setArg is a pure static path (safe to reference twice)
	// and keyExpr is a static string literal (guaranteed string type for `?` / `hasAttr`).
	setPath, ok := nixparse.StaticCallPath(setArg)
	if !ok {
		return false
	}
	keyStr, ok := staticDoubleQuotedString(keyExpr)
	if !ok {
		return false
	}
	var repl string
	if isValidNixIdentifier(keyStr) {
		repl = a.maybeWrapExpr(fmt.Sprintf("if %s ? %s then { inherit (%s) %s; } else { }", setPath, keyStr, setPath, keyStr))
	} else {
		qKey := escapeNixString(keyStr)
		repl = a.maybeWrapExpr(fmt.Sprintf("if builtins.hasAttr %s %s then { %s = %s.%s; } else { }", qKey, setPath, qKey, setPath, qKey))
	}
	a.emit("PERF222", app.Span,
		"`lib.filterAttrs (k: _: k == \"key\") s` traverses every key in `s` in O(n) instead of an O(log n) lookup.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace single-key `filterAttrs` equality check with O(log n) attribute lookup",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF223: `builtins.any pred (builtins.filter cond xs)` -> `builtins.any (x: (cond) && (pred)) xs`,
// and `builtins.all pred (builtins.filter cond xs)` -> `builtins.all (x: !(cond) || (pred)) xs`.
func (a *analyzer) checkAnyAllOfFilter(app *nixparse.AppExpr, fnShort string, predArg, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	_, filterArgs, ok := matchCall(listArg, "filter")
	if !ok || len(filterArgs) != 2 {
		return false
	}
	condArg, innerList := filterArgs[0], filterArgs[1]
	condLam, ok := nixparse.UnwrapParen(condArg).(*nixparse.LambdaExpr)
	if !ok || condLam.HasFormals || condLam.Param == "" || condLam.Param == "_" {
		return false
	}
	condSrc := strings.TrimSpace(a.file.Slice(condLam.Body.GetSpan()))

	var predSrc string
	if predLam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !predLam.HasFormals && predLam.Param != "" {
		if predLam.Param == condLam.Param {
			predSrc = strings.TrimSpace(a.file.Slice(predLam.Body.GetSpan()))
		} else if !usesIdent(predLam.Body, predLam.Param) {
			predSrc = strings.TrimSpace(a.file.Slice(predLam.Body.GetSpan()))
		} else {
			return false
		}
	} else if _, ok := nixparse.StaticCallPath(predArg); ok && !usesIdent(predArg, condLam.Param) {
		predSrc = fmt.Sprintf("%s %s", formatAsArg(a.file, predArg), condLam.Param)
	} else {
		return false
	}

	var combined string
	if fnShort == "any" {
		combined = fmt.Sprintf("(%s) && (%s)", condSrc, predSrc)
	} else {
		combined = fmt.Sprintf("!(%s) || (%s)", condSrc, predSrc)
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s (%s: %s) %s",
		fnShort, condLam.Param, combined, formatAsArg(a.file, innerList)))
	a.emit("PERF223", app.Span,
		fmt.Sprintf("`%s pred (filter cond xs)` allocates an intermediate filtered list instead of fusing into short-circuiting `builtins.%s`.", fnShort, fnShort),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fuse `%s` over `filter` into single-pass `builtins.%s`", fnShort, fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF224: `lib.strings.normalizePath "const"` -> collapse consecutive slashes,
// and pure-Nix `lib.foldr`/`lib.foldl`/`lib.fold` on empty list `[ ]` -> `init`.
func (a *analyzer) checkStaticNormalizePath(app *nixparse.AppExpr, fnName string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(strArg)
	if !ok || !isPlainASCII(s) || len(s) > 256 {
		return
	}
	// Exact mirror of `nixpkgs/lib/strings.nix:normalizePath`: collapse runs of '/'.
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if !prevSlash {
				b.WriteByte('/')
				prevSlash = true
			}
		} else {
			b.WriteByte(s[i])
			prevSlash = false
		}
	}
	repl := escapeNixString(b.String())
	a.emit("PERF224", app.Span,
		fmt.Sprintf("`%s` on a constant string literal splits the string into characters and folds in pure Nix at eval time.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fold constant `normalizePath`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkEmptyPureNixFold(app *nixparse.AppExpr, fnName string, initExpr, listExpr nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	sh := shortFnName(fnName)
	if sh != "foldr" && sh != "foldl" && sh != "fold" {
		return false
	}
	if !isEmptyList(listExpr) {
		return false
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(initExpr.GetSpan())))
	a.emit("PERF224", app.Span,
		fmt.Sprintf("Pure-Nix `%s` on an empty list `[ ]` allocates closures only to return the initial accumulator.", fnName),
		fmt.Sprintf("Replace directly with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s` on `[ ]` with initial value", sh),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}
