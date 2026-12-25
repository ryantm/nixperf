package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func matchKeyHasAttrOther(e nixparse.Expr, kParam, vParam string) (other nixparse.Expr, negated bool, ok bool) {
	u := nixparse.UnwrapParen(e)
	if un, isUn := u.(*nixparse.UnaryExpr); isUn && un.Op == nixparse.TokNot {
		negated = true
		u = nixparse.UnwrapParen(un.Expr)
	}
	// Pattern A: `other ? ${k}`
	if ha, isHa := u.(*nixparse.HasAttrExpr); isHa && len(ha.Path) == 1 && ha.Path[0].IsDynamic {
		if isIdentNamed(ha.Path[0].Dynamic, kParam) && !usesIdent(ha.Target, kParam) && !usesIdent(ha.Target, vParam) {
			return ha.Target, negated, true
		}
	}
	// Pattern B: `builtins.hasAttr k other`
	if _, haArgs, isCall := matchCall(u, "hasAttr"); isCall && len(haArgs) == 2 {
		if isIdentNamed(haArgs[0], kParam) && !usesIdent(haArgs[1], kParam) && !usesIdent(haArgs[1], vParam) {
			return haArgs[1], negated, true
		}
	}
	return nil, false, false
}

// PERF166: `lib.filterAttrs (k: _: other ? ${k}) s` -> `builtins.intersectAttrs other s`
// and `lib.filterAttrs (k: _: !(other ? ${k})) s` -> `builtins.removeAttrs s (builtins.attrNames other)`.
func (a *analyzer) checkFilterAttrsHasAttrOther(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return false
	}
	if usesIdent(body, vParam) {
		return false
	}
	otherExpr, negated, ok := matchKeyHasAttrOther(body, kParam, vParam)
	if !ok {
		return false
	}
	if !negated {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.intersectAttrs %s %s",
			formatAsArg(a.file, otherExpr), formatAsArg(a.file, setArg)))
		a.emit("PERF166", app.Span,
			"`filterAttrs (k: _: other ? ${k}) s` runs pure-Nix key filtering and `listToAttrs` instead of native C++ `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with O(min(|other|,|s|) log max) `%s`.", repl),
			&Fix{
				Title: "Replace key-intersection `filterAttrs` with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s (builtins.attrNames %s)",
		formatAsArg(a.file, setArg), formatAsArg(a.file, otherExpr)))
	a.emit("PERF166", app.Span,
		"`filterAttrs (k: _: !(other ? ${k})) s` runs pure-Nix key filtering and `listToAttrs` instead of native C++ `builtins.removeAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-difference `filterAttrs` with `builtins.removeAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func isCheapConstValue(e nixparse.Expr) bool {
	if isCheapExprForAny(e) {
		return true
	}
	u := nixparse.UnwrapParen(e)
	if id, ok := u.(*nixparse.Ident); ok && (id.Name == "true" || id.Name == "false" || id.Name == "null") {
		return true
	}
	return isEmptyList(u) || isEmptyAttrSet(u)
}

// PERF167: `lib.genAttrs [ "k1" "k2" ... ] fn` / `(_: val)` on empty or small distinct static string lists (<= 8 keys).
func (a *analyzer) checkGenAttrsSmallStaticList(app *nixparse.AppExpr, fnName string, keysArg, fnArg nixparse.Expr) {
	if fnName == "genAttrs" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	// Skip when parent is `mapAttrs`/`mapAttrs'` (handled by PERF133).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "mapAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
		if _, pArgs, ok := matchCall(pApp, "mapAttrs'"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	lst, ok := nixparse.UnwrapParen(keysArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 8 {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF167", app.Span,
			"`lib.genAttrs [ ] f` always returns `{ }`.",
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace empty `lib.genAttrs [ ]` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
		return
	}
	keys := make([]string, 0, len(lst.Elems))
	seen := make(map[string]bool, len(lst.Elems))
	for _, el := range lst.Elems {
		s, ok := staticStringOf(el)
		if !ok || seen[s] {
			return
		}
		seen[s] = true
		keys = append(keys, s)
	}

	var bindings []string
	// Case A: `(_: val)` where param is unused and val is cheap (or single key).
	if lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		if lam.Param == "_" || !usesIdent(lam.Body, lam.Param) {
			if len(keys) == 1 || isCheapConstValue(lam.Body) {
				valSrc := strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
				for _, k := range keys {
					bindings = append(bindings, fmt.Sprintf("%s = %s;", formatAttrBindingKey(k), valSrc))
				}
			}
		}
	} else if _, isPath := nixparse.StaticCallPath(fnArg); isPath {
		// Case B: direct function identifier/select `f` -> `{ k1 = f "k1"; ... }`.
		fnSrc := formatAsArg(a.file, fnArg)
		for _, k := range keys {
			bindings = append(bindings, fmt.Sprintf("%s = %s %s;", formatAttrBindingKey(k), fnSrc, formatNixStringLit(k)))
		}
	}
	if len(bindings) == 0 {
		return
	}
	repl := "{ " + strings.Join(bindings, " ") + " }"
	a.emit("PERF167", app.Span,
		fmt.Sprintf("`%s` on a static %d-key list allocates an intermediate `{ name; value; }` list and runs `builtins.listToAttrs`.", fnName, len(keys)),
		fmt.Sprintf("Write the attrset literal directly: `%s`.", repl),
		&Fix{
			Title: "Inline small static-key `lib.genAttrs` as attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF168: `lib.composeManyExtensions [ ]` / `lib.composeManyExtensions [ f ]`.
func (a *analyzer) checkComposeManyExtensionsTrivial(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "composeManyExtensions" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	if len(lst.Elems) == 0 {
		repl := a.maybeWrapLetOrIf("final: prev: { }")
		a.emit("PERF168", app.Span,
			"`lib.composeManyExtensions [ ]` invokes pure-Nix `foldr` on an empty overlay list.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace empty `lib.composeManyExtensions [ ]` with identity overlay",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if len(lst.Elems) == 1 {
		repl := strings.TrimSpace(a.file.Slice(lst.Elems[0].GetSpan()))
		a.emit("PERF168", app.Span,
			"`lib.composeManyExtensions [ f ]` wraps a single overlay in `foldr composeExtensions` overhead.",
			fmt.Sprintf("Use the overlay directly: `%s`.", repl),
			&Fix{
				Title: "Unwrap singleton `lib.composeManyExtensions [ f ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}
