package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isStrictUnaryBuiltinForIndex(path string) bool {
	switch path {
	case "builtins.toString", "toString",
		"builtins.stringLength", "lib.stringLength",
		"builtins.attrNames", "lib.attrNames",
		"builtins.attrValues", "lib.attrValues",
		"builtins.baseNameOf", "baseNameOf",
		"builtins.dirOf", "dirOf",
		"builtins.typeOf", "lib.typeOf":
		return true
	}
	return false
}

// extractParamSelectSuffix checks whether e is strictly `param.a.b...` (non-empty select chain with no `or` default).
func extractParamSelectSuffix(file *nixparse.File, param string, e nixparse.Expr) (string, bool) {
	sel, ok := nixparse.UnwrapParen(e).(*nixparse.SelectExpr)
	if !ok || sel.Default != nil || len(sel.Path) == 0 {
		return "", false
	}
	if !isIdentNamed(sel.Target, param) {
		return "", false
	}
	// Ensure none of the dynamic path segments reference anything else unsafe (actually `sel.Target` is forced first by `.`,
	// so evaluating `(head xs).${k}` still forces `head xs` first; reject dynamic segments referencing param to avoid duplication).
	for _, seg := range sel.Path {
		if seg.IsDynamic && usesIdent(seg.Dynamic, param) {
			return "", false
		}
	}
	suffix := strings.TrimSpace(file.Slice(nixparse.Span{Start: sel.Target.GetSpan().End, End: sel.Span.End}))
	if !strings.HasPrefix(suffix, ".") {
		return "", false
	}
	return suffix, true
}

// PERF231: `builtins.head (builtins.map f xs)`, `lib.last (builtins.map f xs)`, or `builtins.elemAt (builtins.map f xs) idx`
// allocates an entire N-element mapped list only to extract a single element.
func (a *analyzer) checkIndexOfMap(app *nixparse.AppExpr, fnExpr nixparse.Expr, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var listArg, idxArg nixparse.Expr
	switch short {
	case "head", "last":
		if len(args) != 1 {
			return
		}
		listArg = args[0]
	case "elemAt":
		if len(args) != 2 {
			return
		}
		listArg, idxArg = args[0], args[1]
	default:
		return
	}
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mapFn, innerList := mapArgs[0], mapArgs[1]
	// Let PERF076 handle identity map.
	if isIdentityFnExpr(mapFn) {
		return
	}
	var indexedExpr string
	switch short {
	case "head":
		indexedExpr = fmt.Sprintf("builtins.head %s", formatAsArg(a.file, innerList))
	case "last":
		headFn := strings.TrimSpace(a.file.Slice(fnExpr.GetSpan()))
		indexedExpr = fmt.Sprintf("%s %s", headFn, formatAsArg(a.file, innerList))
	case "elemAt":
		indexedExpr = fmt.Sprintf("builtins.elemAt %s %s", formatAsArg(a.file, innerList), formatAsArg(a.file, idxArg))
	}

	var fix *Fix
	suggestion := fmt.Sprintf("Index first (`%s`) and apply the transform only to that single element.", indexedExpr)
	if lam, ok := nixparse.UnwrapParen(mapFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
		if suffix, ok := extractParamSelectSuffix(a.file, lam.Param, lam.Body); ok {
			repl := a.maybeWrapExpr(fmt.Sprintf("(%s)%s", indexedExpr, suffix))
			suggestion = fmt.Sprintf("Replace with `%s`.", repl)
			fix = &Fix{
				Title: fmt.Sprintf("Index before `map` in `%s`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	} else if cp, ok := nixparse.StaticCallPath(mapFn); ok && isStrictUnaryBuiltinForIndex(cp) {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s)", cp, indexedExpr))
		suggestion = fmt.Sprintf("Replace with `%s`.", repl)
		fix = &Fix{
			Title: fmt.Sprintf("Index before `map` in `%s`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}

	a.emit("PERF231", app.Span,
		fmt.Sprintf("`%s (map f xs)` allocates an entire mapped list of thunks only to extract a single element.", short),
		suggestion, fix)
}

// PERF232: Empty combinatorial / attrset helpers:
//   - `lib.cartesianProduct { }` -> `[ { } ]`
//   - `lib.cartesianProduct { ... k = [ ]; ... }` -> `[ ]`
//   - `lib.attrsToList { }` -> `[ ]`
//   - `lib.crossLists f [ ... [ ] ... ]` -> `[ ]`
func (a *analyzer) checkEmptyCombinatorialOrAttrsHelper(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "attrsToList":
		if len(args) != 1 || !isEmptyAttrSet(args[0]) {
			return
		}
		a.emit("PERF232", app.Span,
			fmt.Sprintf("`%s { }` invokes pure-Nix attrset conversion on an empty attrset only to return `[ ]`.", fnName),
			"Replace directly with `[ ]`.",
			&Fix{
				Title: "Replace `attrsToList { }` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	case "cartesianProduct":
		if len(args) != 1 {
			return
		}
		as, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr)
		if !ok || as.Rec || as.Legacy {
			return
		}
		if len(as.Bindings) == 0 {
			a.emit("PERF232", app.Span,
				fmt.Sprintf("`%s { }` invokes pure-Nix combinatorial folding on an empty attrset only to return `[ { } ]`.", fnName),
				"Replace directly with `[ { } ]`.",
				&Fix{
					Title: "Replace `cartesianProduct { }` with `[ { } ]`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ { } ]"}},
				})
			return
		}
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && isEmptyList(ab.Value) {
				a.emit("PERF232", app.Span,
					fmt.Sprintf("`%s` with an empty list dimension `[ ]` always produces `[ ]`.", fnName),
					"Replace directly with `[ ]`.",
					&Fix{
						Title: "Replace empty-dimension `cartesianProduct` with `[ ]`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
					})
				return
			}
		}
	case "crossLists":
		if len(args) != 2 {
			return
		}
		lst, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) == 0 {
			return
		}
		for _, el := range lst.Elems {
			if isEmptyList(el) {
				a.emit("PERF232", app.Span,
					fmt.Sprintf("`%s` with an empty input list `[ ]` always produces `[ ]`.", fnName),
					"Replace directly with `[ ]`.",
					&Fix{
						Title: "Replace empty-dimension `crossLists` with `[ ]`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
					})
				return
			}
		}
	}
}
