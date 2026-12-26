package lint

// NixOS module & nixpkgs evaluation rules: mkIf/mkMerge, strictAttrsOf, overlays, flakes, and generators.

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

// PERF203: `lib.generators.toJSON { } x` -> `builtins.toJSON x`.
func (a *analyzer) checkGeneratorsToJSONWrapper(app *nixparse.AppExpr, fnName string, cfgArg, valArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) || !isEmptyAttrSet(cfgArg) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.toJSON %s", formatAsArg(a.file, valArg)))
	a.emit("PERF203", app.Span,
		fmt.Sprintf("`%s { } x` wraps `builtins.toJSON` in a curried pure-Nix function that ignores `{ }`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.generators.toJSON { }` with `builtins.toJSON`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF066: `lib.overrideExisting a b` -> `a // builtins.intersectAttrs a b`.
func (a *analyzer) checkOverrideExisting(app *nixparse.AppExpr, baseArg, overArg nixparse.Expr) {
	_, isSimpleBase := nixparse.StaticCallPath(baseArg)
	var repl string
	var fix *Fix
	if isSimpleBase {
		baseStr := formatAsArg(a.file, baseArg)
		repl = a.maybeWrapCompound(fmt.Sprintf("%s // builtins.intersectAttrs %s %s",
			baseStr, baseStr, formatAsArg(a.file, overArg)), true)
		if isSyntacticallyPureAttrSetExpr(overArg) {
			fix = &Fix{
				Title: "Replace `lib.overrideExisting` with `a // builtins.intersectAttrs a b`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	} else {
		repl = fmt.Sprintf("let base = %s; in base // builtins.intersectAttrs base %s",
			strings.TrimSpace(a.file.Slice(baseArg.GetSpan())), formatAsArg(a.file, overArg))
	}
	a.emit("PERF066", app.Span,
		"`lib.overrideExisting` runs pure-Nix `mapAttrs` lookup per key instead of native `builtins.intersectAttrs` + `//`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
}

// PERF070: `lib.types.attrsOf` on package, str, submodule, or nested attrsOf
func (a *analyzer) checkStrictAttrsOf(app *nixparse.AppExpr, fnName string, elemTypeArg nixparse.Expr) {
	if !(fnName == "types.attrsOf" || fnName == "lib.types.attrsOf") {
		return
	}
	if cp, ok := nixparse.StaticCallPath(elemTypeArg); ok {
		if cp == "types.package" || cp == "lib.types.package" || cp == "package" {
			a.emit("PERF070", app.Span,
				"`types.attrsOf types.package` strictly evaluates every package entry whenever any single key is accessed.",
				"Consider `lib.types.lazyAttrsOf lib.types.package` if entries do not rely on cross-module `mkIf`/`mkMerge`.",
				nil)
			return
		}
		if cp == "types.str" || cp == "lib.types.str" || cp == "str" {
			a.emit("PERF070", app.Span,
				"`types.attrsOf types.str` strictly evaluates every string entry (and any interpolated derivations) whenever any single key is accessed.",
				"Consider `lib.types.lazyAttrsOf lib.types.str` if entries do not rely on cross-module `mkIf`/`mkMerge`.",
				nil)
			return
		}
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "attrsOf"); ok && len(innerArgs) == 1 &&
		(innerFn == "types.attrsOf" || innerFn == "lib.types.attrsOf" || innerFn == "attrsOf") {
		a.emit("PERF070", app.Span,
			"Nested `types.attrsOf (types.attrsOf ...)` strictly evaluates all inner entries whenever any outer key is accessed.",
			"Consider `lib.types.lazyAttrsOf` to defer evaluation of unused keys.",
			nil)
		return
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "submodule"); ok && len(innerArgs) >= 1 &&
		(innerFn == "types.submodule" || innerFn == "lib.types.submodule" || innerFn == "submodule") {
		a.emit("PERF070", app.Span,
			"`types.attrsOf (types.submodule ...)` strictly evaluates every submodule entry whenever any single key is accessed.",
			"Consider `lib.types.lazyAttrsOf (lib.types.submodule ...)` when entries do not rely on cross-module `mkIf` conditions.",
			nil)
		return
	}
	if innerFn, innerArgs, ok := matchCall(elemTypeArg, "submoduleWith"); ok && len(innerArgs) >= 1 &&
		(innerFn == "types.submoduleWith" || innerFn == "lib.types.submoduleWith" || innerFn == "submoduleWith") {
		a.emit("PERF070", app.Span,
			"`types.attrsOf (types.submoduleWith ...)` strictly evaluates every submodule entry whenever any single key is accessed.",
			"Consider `lib.types.lazyAttrsOf (lib.types.submoduleWith ...)` when entries do not rely on cross-module `mkIf` conditions.",
			nil)
	}
}

// PERF072: `import nixpkgs { inherit system; }` (no config/overlays) in a flake -> `nixpkgs.legacyPackages.${system}`.
func (a *analyzer) checkFlakeImportNixpkgsSystemOnly(app *nixparse.AppExpr, args []nixparse.Expr) {
	if len(args) != 2 {
		return
	}
	targetPath, ok := nixparse.StaticCallPath(args[0])
	if !ok {
		return
	}
	isFlakeTarget := targetPath == "inputs.nixpkgs" || strings.HasSuffix(targetPath, ".nixpkgs")
	if !isFlakeTarget {
		// Bare `nixpkgs` only counts inside `flake.nix` (where nixpkgs is a flake input).
		if targetPath != "nixpkgs" || filepath.Base(a.file.Path) != "flake.nix" {
			return
		}
	}
	as, ok := nixparse.UnwrapParen(args[1]).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) != 1 {
		return
	}
	var sysExpr nixparse.Expr
	switch b := as.Bindings[0].(type) {
	case *nixparse.AttrBinding:
		if len(b.Path) == 1 && !b.Path[0].IsDynamic && b.Path[0].Static == "system" {
			sysExpr = b.Value
		}
	case *nixparse.InheritBinding:
		if b.From == nil && len(b.Attrs) == 1 && !b.Attrs[0].IsDynamic && b.Attrs[0].Static == "system" {
			sysExpr = &nixparse.Ident{Span: b.Attrs[0].Span, Name: "system"}
		}
	}
	if sysExpr == nil {
		return
	}
	sysSrc := strings.TrimSpace(a.file.Slice(sysExpr.GetSpan()))
	repl := fmt.Sprintf("%s.legacyPackages.${%s}", targetPath, sysSrc)
	a.emit("PERF072", app.Span,
		fmt.Sprintf("`import %s { system = ...; }` re-evaluates Nixpkgs instead of reusing flake-cached `legacyPackages`.", targetPath),
		fmt.Sprintf("Replace with `%s` (only use `import` when passing `config`, `overlays`, or `crossSystem`).", repl),
		&Fix{
			Title: "Replace system-only `import nixpkgs` with `legacyPackages.${system}`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF116: `lib.mkIf c1 (lib.mkIf c2 body)` -> `lib.mkIf (c1 && c2) body`.
func (a *analyzer) checkNestedMkIf(app *nixparse.AppExpr, fnExpr nixparse.Expr, cond1, body1 nixparse.Expr) {
	// Skip if parent is also an outer `mkIf` so a 3-deep nest is collapsed cleanly from the outside in.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "mkIf"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	_, innerArgs, ok := matchCall(body1, "mkIf")
	if !ok || len(innerArgs) != 2 {
		return
	}
	conds := []nixparse.Expr{cond1, innerArgs[0]}
	curBody := innerArgs[1]
	for {
		_, nextArgs, ok := matchCall(curBody, "mkIf")
		if !ok || len(nextArgs) != 2 {
			break
		}
		conds = append(conds, nextArgs[0])
		curBody = nextArgs[1]
	}
	condParts := make([]string, len(conds))
	for i, c := range conds {
		condParts[i] = formatForBoolAnd(a.file, c)
	}
	mkIfHead := strings.TrimSpace(a.file.Slice(fnExpr.GetSpan()))
	repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s) %s",
		mkIfHead, strings.Join(condParts, " && "), formatAsArg(a.file, curBody)))
	a.emit("PERF116", app.Span,
		fmt.Sprintf("Nested `%s` wrappers (%d levels) allocate extra `_type = \"if\"` attrsets and module merge passes.", mkIfHead, len(conds)),
		fmt.Sprintf("Combine conditions into a single `%s`: `%s`.", mkIfHead, repl),
		&Fix{
			Title: "Combine nested `mkIf` conditions with `&&`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
