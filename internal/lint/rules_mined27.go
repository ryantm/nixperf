package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isIdentityLambdaOrLibID(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if lam, ok := u.(*nixparse.LambdaExpr); ok && lam.Formals == nil && lam.Param != "" && lam.Param != "_" {
		return isIdentNamed(nixparse.UnwrapParen(lam.Body), lam.Param)
	}
	if p, ok := nixparse.StaticCallPath(u); ok {
		return p == "lib.id" || p == "lib.trivial.id"
	}
	return false
}

// PERF199: Identity `concatMap (x: x) xs` / `concatMap lib.id xs` -> `builtins.concatLists xs`.
func (a *analyzer) checkIdentityConcatMap(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) || short != "concatMap" || len(args) != 2 || isEmptyList(args[1]) || !isIdentityLambdaOrLibID(args[0]) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, args[1])))
	a.emit("PERF199", app.Span,
		fmt.Sprintf("`%s` with an identity callback invokes N Nix closures instead of native C++ `builtins.concatLists`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace identity `concatMap` with `builtins.concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF200: Empty-collection combinators (`genAttrs [ ] f`, `filterAttrs p { }`, `mapAttrsToList f { }`,
// `mapAttrs' f { }`, `concatMapAttrs f { }`, `concatMapStrings f [ ]`, `concatMapStringsSep sep f [ ]`,
// `foldl'/foldr f init [ ]`, `concatMap f [ ]`, `filter p [ ]`, `any p [ ]`, `all p [ ]`).
func (a *analyzer) checkEmptyCollectionCombinator(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	var repl, msg string
	switch short {
	case "genAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyList(args[0]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s [ ] f` runs pure-Nix `listToAttrs` scaffolding only to return `{ }`.", fnName)
	case "filterAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s p { }` runs pure-Nix attrset filtering on an empty attrset.", fnName)
	case "mapAttrsToList":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "[ ]", fmt.Sprintf("`%s f { }` allocates attrset traversal scaffolding on an empty attrset.", fnName)
	case "mapAttrs'", "concatMapAttrs":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyAttrSet(args[1]) {
			return false
		}
		repl, msg = "{ }", fmt.Sprintf("`%s f { }` runs pure-Nix attrset traversal on an empty attrset.", fnName)
	case "concatMapStrings":
		if (fnName == short && a.withDepth == 0) || len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = `""`, fmt.Sprintf("`%s f [ ]` always returns `\"\"`.", fnName)
	case "concatMapStringsSep":
		if (fnName == short && a.withDepth == 0) || len(args) != 3 || !isEmptyList(args[2]) {
			return false
		}
		repl, msg = `""`, fmt.Sprintf("`%s sep f [ ]` always returns `\"\"`.", fnName)
	case "concatMap", "filter":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "[ ]", fmt.Sprintf("`%s f [ ]` always returns `[ ]`.", fnName)
	case "any":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "false", fmt.Sprintf("`%s p [ ]` always returns `false`.", fnName)
	case "all":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return false
		}
		repl, msg = "true", fmt.Sprintf("`%s p [ ]` always returns `true`.", fnName)
	default:
		if isFoldFn(fnName) && len(args) == 3 && isEmptyList(args[2]) {
			repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(args[1].GetSpan())))
			msg = fmt.Sprintf("`%s f init [ ]` on an empty list always returns `init`.", fnName)
		} else {
			return false
		}
	}
	a.emit("PERF200", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), &Fix{
		Title: fmt.Sprintf("Simplify empty-collection `%s`", short),
		Safe:  true,
		Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
	})
	return true
}

// PERF201: `builtins.concatStringsSep sep [ "str" ]` / `lib.concatStrings [ "str" ]`
// when the single element is a Nix string expression (static or interpolated) -> `"str"`.
func (a *analyzer) checkSingletonStringConcatStringsSep(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) != 1 || lst.Elems[0] == nil {
		return false
	}
	el := nixparse.UnwrapParen(lst.Elems[0])
	if _, ok := el.(*nixparse.StringExpr); !ok {
		return false
	}
	repl := strings.TrimSpace(a.file.Slice(el.GetSpan()))
	a.emit("PERF201", app.Span,
		fmt.Sprintf("`%s` on a single-element string list allocates a temporary list and invokes a primop without inserting any separator.", fnName),
		fmt.Sprintf("Replace with `%s` directly.", repl),
		&Fix{
			Title: "Unwrap singleton string list in `concatStringsSep`/`concatStrings`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF202: Deprecated `lib.overrideDerivation` and no-op `pkg.override { }` / `pkg.overrideAttrs { }` / `pkg.overrideAttrs (_: { })`.
func (a *analyzer) checkDeprecatedOverrideDerivationOrNoop(app *nixparse.AppExpr, fn nixparse.Expr, fnName string, args []nixparse.Expr) {
	if len(args) == 2 && (fnName == "lib.overrideDerivation" || fnName == "pkgs.lib.overrideDerivation" || (fnName == "overrideDerivation" && a.withDepth > 0)) {
		a.emit("PERF202", app.Span,
			"`lib.overrideDerivation` forces `drv.drvAttrs`, breaks `finalAttrs`, and duplicates derivation evaluation.",
			"Use `drv.overrideAttrs (finalAttrs: previousAttrs: { ... })` instead.",
			nil)
		return
	}
	sel, ok := nixparse.UnwrapParen(fn).(*nixparse.SelectExpr)
	if !ok || len(sel.Path) == 0 || sel.Path[len(sel.Path)-1].IsDynamic || len(args) != 1 {
		return
	}
	last := sel.Path[len(sel.Path)-1].Static
	if last == "override" && isEmptyAttrSet(args[0]) {
		a.emit("PERF202", app.Span,
			"`.override { }` re-evaluates `callPackage` and `mkDerivation` from scratch with zero overridden arguments.",
			"Remove the no-op `.override { }` call unless intentionally forcing a fresh evaluation scope.",
			nil)
		return
	}
	if last == "overrideAttrs" {
		if isEmptyAttrSet(args[0]) {
			a.emit("PERF202", app.Span,
				"`.overrideAttrs { }` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
				"Remove the no-op `.overrideAttrs { }` call.",
				nil)
			return
		}
		if lam, ok := nixparse.UnwrapParen(args[0]).(*nixparse.LambdaExpr); ok && lam.Formals == nil {
			body := nixparse.UnwrapParen(lam.Body)
			if isEmptyAttrSet(body) {
				a.emit("PERF202", app.Span,
					"`.overrideAttrs (_: { })` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
					"Remove the no-op `.overrideAttrs` call.",
					nil)
				return
			}
			if lam2, ok := body.(*nixparse.LambdaExpr); ok && lam2.Formals == nil && isEmptyAttrSet(nixparse.UnwrapParen(lam2.Body)) {
				a.emit("PERF202", app.Span,
					"`.overrideAttrs (_: _: { })` re-evaluates `mkDerivation` and its setup hooks with zero attribute changes.",
					"Remove the no-op `.overrideAttrs` call.",
					nil)
			}
		}
	}
}
