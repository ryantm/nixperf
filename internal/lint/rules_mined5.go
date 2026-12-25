package lint

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

func isProvablyNonNullExpr(e nixparse.Expr) bool {
	switch nixparse.UnwrapParen(e).(type) {
	case *nixparse.StringExpr, *nixparse.IntLit, *nixparse.FloatLit,
		*nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.PathExpr, *nixparse.LambdaExpr:
		return true
	case *nixparse.Ident:
		id := nixparse.UnwrapParen(e).(*nixparse.Ident)
		return id.Name == "true" || id.Name == "false"
	}
	return false
}

// PERF073: `lib.findFirst pred null xs != null` / `== null` -> `builtins.elem` / `builtins.any`.
func (a *analyzer) checkFindFirstNullCheck(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	var ffArgs []nixparse.Expr
	check := func(callSide, nullSide nixparse.Expr) bool {
		if !isIdentNamed(nullSide, "null") {
			return false
		}
		if _, args, ok := matchCall(callSide, "findFirst"); ok && len(args) == 3 && isIdentNamed(args[1], "null") {
			ffArgs = args
			return true
		}
		return false
	}
	if !check(b.Left, b.Right) && !check(b.Right, b.Left) {
		return false
	}
	predArg, listArg := ffArgs[0], ffArgs[2]
	isNotFound := b.Op == nixparse.TokEq

	// Check if pred is `(x: x == target)` where target is provably non-null -> `builtins.elem target xs`!
	var core string
	safe := false
	if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok {
		if lam.HasFormals {
			// Attrset formal lambda `{ a, ... }: ...` can never match `null`.
			core = fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, predArg), formatAsArg(a.file, listArg))
			safe = true
		} else if lam.Param != "" && lam.Param != "_" {
			if eq, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr); ok && eq.Op == nixparse.TokEq {
				var target nixparse.Expr
				if isIdentNamed(eq.Left, lam.Param) && !usesIdent(eq.Right, lam.Param) {
					target = eq.Right
				} else if isIdentNamed(eq.Right, lam.Param) && !usesIdent(eq.Left, lam.Param) {
					target = eq.Left
				}
				if target != nil {
					core = fmt.Sprintf("builtins.elem %s %s", formatAsArg(a.file, target), formatAsArg(a.file, listArg))
					if isProvablyNonNullExpr(target) {
						safe = true
					}
				}
			}
		}
	}
	if core == "" {
		core = fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, predArg), formatAsArg(a.file, listArg))
	}
	repl := core
	if isNotFound {
		repl = "!(" + core + ")"
	} else {
		repl = a.maybeWrapExpr(core)
	}
	var fix *Fix
	if safe {
		fix = &Fix{
			Title: "Replace `lib.findFirst ... null xs != null` with short-circuiting `builtins.elem`/`builtins.any`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF073", b.Span,
		"`lib.findFirst pred null xs` runs pure-Nix `foldl'` over the entire list just to check existence.",
		fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
		fix)
	return true
}

// PERF074: `builtins.elem x [ a ]` -> `x == a`, `builtins.elem x [ ]` -> `false`.
func (a *analyzer) checkElemSingletonOrEmpty(app *nixparse.AppExpr, needle, haystack nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(haystack).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 1 {
		return false
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF074", app.Span,
			"`elem x [ ]` is always `false`.",
			"Replace with `false`.",
			&Fix{
				Title: "Replace `elem x [ ]` with `false`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "false"}},
			})
		return true
	}
	repl := a.maybeWrapCompound(fmt.Sprintf("%s == %s",
		formatAsEqOperand(a.file, needle), formatAsEqOperand(a.file, lst.Elems[0])), true)
	a.emit("PERF074", app.Span,
		"`elem x [ a ]` allocates a 1-element list and dispatches `elem` instead of a direct `==` comparison.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace singleton `elem x [ a ]` with `x == a`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF075: `filter (x: x != null) (map (x: if cond then expr else null) xs)`.
func (a *analyzer) checkFilterNonNullOfMapIf(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	fLam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || fLam.HasFormals || fLam.Param == "" || fLam.Param == "_" {
		return
	}
	neq, ok := nixparse.UnwrapParen(fLam.Body).(*nixparse.BinaryExpr)
	if !ok || neq.Op != nixparse.TokNeq {
		return
	}
	if !((isIdentNamed(neq.Left, fLam.Param) && isIdentNamed(neq.Right, "null")) ||
		(isIdentNamed(neq.Right, fLam.Param) && isIdentNamed(neq.Left, "null"))) {
		return
	}
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mLam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
	if !ok || mLam.HasFormals || mLam.Param == "" || mLam.Param == "_" {
		return
	}
	ie, ok := nixparse.UnwrapParen(mLam.Body).(*nixparse.IfExpr)
	if !ok {
		return
	}
	var condSrc string
	var valExpr nixparse.Expr
	if isIdentNamed(ie.Else, "null") && !isIdentNamed(ie.Then, "null") {
		condSrc = strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan()))
		valExpr = ie.Then
	} else if isIdentNamed(ie.Then, "null") && !isIdentNamed(ie.Else, "null") {
		condSrc = fmt.Sprintf("!(%s)", strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan())))
		valExpr = ie.Else
	} else {
		return
	}
	xsArg := formatAsArg(a.file, mapArgs[1])
	var repl string
	var safe bool
	if isIdentNamed(valExpr, mLam.Param) {
		// Safe when `cond` is a filter keeping `x` — wait: if `x` itself could be `null` and `cond` is true for `null`,
		// we must keep `x != null` unless `cond` doesn't allow null. Adding `&& (x != null)`? No, only mark safe when valExpr is provably non-null!
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s", mLam.Param, condSrc, xsArg))
		// Check if cond already implies non-null (e.g. `x ? ...`, `x > ...`, `x < ...`, `x != null`)
		if _, isHa := nixparse.UnwrapParen(ie.Cond).(*nixparse.HasAttrExpr); isHa && isIdentNamed(ie.Else, "null") {
			safe = true
		} else if bin, ok := nixparse.UnwrapParen(ie.Cond).(*nixparse.BinaryExpr); ok &&
			(bin.Op == nixparse.TokGt || bin.Op == nixparse.TokLt || bin.Op == nixparse.TokGeq || bin.Op == nixparse.TokLeq) {
			safe = true
		}
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
			mLam.Param, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())), mLam.Param, condSrc, xsArg))
		safe = isProvablyNonNullExpr(valExpr)
	}
	var fix *Fix
	if safe {
		fix = &Fix{
			Title: "Filter before mapping instead of allocating `null` sentinels",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF075", app.Span,
		"`filter (x: x != null) (map (x: if cond then expr else null) xs)` allocates an intermediate list containing `null` sentinels.",
		fmt.Sprintf("Filter first: `%s`.", repl),
		fix)
}

// PERF076: Identity/redundant collection transforms.
func (a *analyzer) checkIdentityMap(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	if !isIdentityFnExpr(fnArg) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`map (x: x)` / `map lib.id` allocates a redundant copy of the list.",
		fmt.Sprintf("Remove the identity `map`: `%s`.", repl),
		&Fix{
			Title: "Remove redundant identity `map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkIdentityMapAttrs(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	// Skip if parent is `attrValues` (PERF030 handles `attrValues (mapAttrs (_: v: v) s)` -> `builtins.attrValues s`).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, avArgs, ok := matchCall(pApp, "attrValues"); ok && len(avArgs) == 1 && nixparse.UnwrapParen(avArgs[0]) == app {
			return
		}
	}
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == vParam {
		return
	}
	if !isIdentNamed(body, vParam) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(setArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`mapAttrs (_: v: v) s` allocates a redundant copy of the attrset with identity thunks.",
		fmt.Sprintf("Remove the identity `mapAttrs`: `%s`.", repl),
		&Fix{
			Title: "Remove redundant identity `mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkConcatListsSingleton(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF076", app.Span,
			"`concatLists [ ]` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace empty `concatLists [ ]` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	if len(lst.Elems) != 1 {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(lst.Elems[0].GetSpan())))
	a.emit("PERF076", app.Span,
		"`concatLists [ xs ]` allocates a 1-element wrapper list and copies `xs` unnecessarily.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant singleton `concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLengthOfLengthPreserving(app *nixparse.AppExpr, arg nixparse.Expr) {
	// Verify inner expression is a real AppExpr (not a field select like `b.map`).
	if _, isApp := nixparse.UnwrapParen(arg).(*nixparse.AppExpr); !isApp {
		return
	}
	var innerList nixparse.Expr
	var kind string
	if _, mArgs, ok := matchCall(arg, "map"); ok && len(mArgs) == 2 {
		kind, innerList = "map", mArgs[1]
	} else if _, sArgs, ok := matchCall(arg, "sort"); ok && len(sArgs) == 2 {
		kind, innerList = "sort", sArgs[1]
	} else if _, rArgs, ok := matchCall(arg, "reverseList"); ok && len(rArgs) == 1 {
		kind, innerList = "reverseList", rArgs[0]
	} else if _, scArgs, ok := matchCall(arg, "stringToCharacters"); ok && len(scArgs) == 1 {
		repl := a.maybeWrapExpr("builtins.stringLength " + formatAsArg(a.file, scArgs[0]))
		a.emit("PERF076", app.Span,
			"`length (lib.stringToCharacters s)` allocates N 1-byte substrings in pure Nix just to measure string length.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `length (stringToCharacters s)` with `builtins.stringLength s`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	} else {
		return
	}
	repl := a.maybeWrapExpr("builtins.length " + formatAsArg(a.file, innerList))
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`length (%s ...)` allocates a transformed copy just to measure its unchanged length.", kind),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove length-preserving `%s` inside `length`", kind),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkAttrValsOfAttrNames(app *nixparse.AppExpr, namesArg, setArg nixparse.Expr) {
	_, anArgs, ok := matchCall(namesArg, "attrNames")
	if !ok || len(anArgs) != 1 {
		return
	}
	p1, ok1 := nixparse.StaticCallPath(anArgs[0])
	p2, ok2 := nixparse.StaticCallPath(setArg)
	if !ok1 || !ok2 || p1 != p2 {
		return
	}
	repl := a.maybeWrapExpr("builtins.attrValues " + formatAsArg(a.file, setArg))
	a.emit("PERF076", app.Span,
		"`lib.attrVals (attrNames s) s` allocates all keys and performs N binary searches instead of `builtins.attrValues s`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `attrVals (attrNames s) s` with `builtins.attrValues s`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkDoubleReverseList(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, innerArgs, ok := matchCall(arg, "reverseList")
	if !ok || len(innerArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(innerArgs[0].GetSpan())))
	a.emit("PERF076", app.Span,
		"`reverseList (reverseList xs)` allocates two reversed copies for a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant double `reverseList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkElemOfReverseList(app *nixparse.AppExpr, valArg, listArg nixparse.Expr) {
	_, innerArgs, ok := matchCall(listArg, "reverseList")
	if !ok || len(innerArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elem %s %s",
		formatAsArg(a.file, valArg), formatAsArg(a.file, innerArgs[0])))
	a.emit("PERF076", app.Span,
		"`elem x (reverseList xs)` allocates a full reversed copy just to test membership.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `reverseList` inside `elem`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkZeroTakeOrDrop(app *nixparse.AppExpr, fnShort string, countArg, listArg nixparse.Expr) {
	if !isIntLitZero(countArg) {
		return
	}
	if fnShort == "take" {
		a.emit("PERF076", app.Span,
			"`lib.take 0 xs` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace `lib.take 0 xs` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`lib.drop 0 xs` allocates a full copy of `xs` for a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove no-op `lib.drop 0`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkTrivialFilterTrue(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals {
		return
	}
	if isIdentNamed(lam.Body, "true") {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(listArg.GetSpan())))
		a.emit("PERF076", app.Span,
			"`filter (_: true) xs` allocates a full copy of `xs` for a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `filter (_: true)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if isIdentNamed(lam.Body, "false") {
		a.emit("PERF076", app.Span,
			"`filter (_: false) xs` scans every element only to return `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace constant-false `filter` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	}
}

func (a *analyzer) checkTrivialFilterAttrsTrue(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) {
	_, _, body, ok := extractTwoArgLambda(predArg)
	if !ok {
		return
	}
	if isIdentNamed(body, "true") {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(setArg.GetSpan())))
		a.emit("PERF076", app.Span,
			"`filterAttrs (_: _: true) s` rebuilds the entire attrset in pure Nix for a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `filterAttrs (_: _: true)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if isIdentNamed(body, "false") {
		a.emit("PERF076", app.Span,
			"`filterAttrs (_: _: false) s` walks every attribute only to return `{ }`.",
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace constant-false `filterAttrs` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	}
}

func (a *analyzer) checkAttrNamesOfMapAttrs(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, maArgs, ok := matchCall(arg, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	repl := a.maybeWrapExpr("builtins.attrNames " + formatAsArg(a.file, maArgs[1]))
	a.emit("PERF076", app.Span,
		"`attrNames (mapAttrs f s)` allocates a mapped attrset whose keys are identical to `s`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` inside `attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkHasAttrOfMapAttrs(app *nixparse.AppExpr, keyArg, setArg nixparse.Expr) {
	_, maArgs, ok := matchCall(setArg, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.hasAttr %s %s",
		formatAsArg(a.file, keyArg), formatAsArg(a.file, maArgs[1])))
	a.emit("PERF076", app.Span,
		"`hasAttr k (mapAttrs f s)` allocates a mapped attrset just to check whether key `k` exists.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` inside `hasAttr`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkHasAttrOpOfMapAttrs(h *nixparse.HasAttrExpr) {
	// Only single-segment `? k` is guaranteed independent of `mapAttrs`'s value transform.
	if len(h.Path) != 1 {
		return
	}
	_, maArgs, ok := matchCall(h.Target, "mapAttrs")
	if !ok || len(maArgs) != 2 {
		return
	}
	segSrc := strings.TrimSpace(a.file.Slice(h.Path[0].Span))
	repl := a.maybeWrapExpr(fmt.Sprintf("%s ? %s", formatAsSelectTarget(a.file, maArgs[1]), segSrc))
	a.emit("PERF076", h.Span,
		"`(mapAttrs f s) ? k` allocates a mapped attrset just to check whether top-level key `k` exists.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove redundant `mapAttrs` before `?`",
			Safe:  true,
			Edits: []TextEdit{{Start: h.Span.Start, End: h.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkToStringOnStringLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	u := nixparse.UnwrapParen(arg)
	if _, ok := u.(*nixparse.StringExpr); ok {
		repl := strings.TrimSpace(a.file.Slice(u.GetSpan()))
		a.emit("PERF076", app.Span,
			"`builtins.toString` on a string literal or string interpolation is a no-op.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove redundant `builtins.toString` on string expression",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if il, ok := u.(*nixparse.IntLit); ok {
		repl := formatNixStringLit(il.Raw)
		a.emit("PERF076", app.Span,
			"`builtins.toString` on a static integer literal allocates a string at eval time instead of using a string literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.toString` on integer literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

func (a *analyzer) checkNoopReplaceStrings(app *nixparse.AppExpr, fromArg, toArg, strArg nixparse.Expr) bool {
	l1, ok1 := nixparse.UnwrapParen(fromArg).(*nixparse.ListExpr)
	l2, ok2 := nixparse.UnwrapParen(toArg).(*nixparse.ListExpr)
	if !ok1 || !ok2 || len(l1.Elems) != len(l2.Elems) {
		return false
	}
	noop := false
	if len(l1.Elems) == 0 {
		noop = true
	} else {
		allSame := true
		for i := range l1.Elems {
			s1, okA := staticStringOf(l1.Elems[i])
			s2, okB := staticStringOf(l2.Elems[i])
			if !okA || !okB || s1 != s2 {
				allSame = false
				break
			}
		}
		noop = allSame
	}
	if !noop {
		return false
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(strArg.GetSpan())))
	a.emit("PERF076", app.Span,
		"`builtins.replaceStrings` with empty or identical from/to lists is a no-op.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Remove no-op `builtins.replaceStrings`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkNoopRemovePrefixSuffix(app *nixparse.AppExpr, fnName, short string, affixArg, strArg nixparse.Expr) {
	affix, ok := staticStringOf(affixArg)
	if !ok || affix != "" {
		return
	}
	// Skip if parent is `if hasPrefix "" s then removePrefix "" s else s` (handled by PERF141 without overlap).
	if pIf, ok := a.enclosingNonParenParent().(*nixparse.IfExpr); ok && nixparse.UnwrapParen(pIf.Then) == app {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(strArg.GetSpan())))
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s \"\" s` runs pure-Nix length/substring logic for a no-op.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove no-op `%s \"\"`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkZeroSublist(app *nixparse.AppExpr, fnName string, countArg nixparse.Expr) {
	if !isIntLitZero(countArg) {
		return
	}
	a.emit("PERF076", app.Span,
		fmt.Sprintf("`%s start 0 xs` always returns `[ ]`.", fnName),
		"Replace with `[ ]`.",
		&Fix{
			Title: "Replace zero-count `lib.sublist` with `[ ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
		})
}

// PERF077: `builtins.fetchTarball` without `sha256` / `hash`.
func (a *analyzer) checkUnpinnedFetchTarball(app *nixparse.AppExpr, arg nixparse.Expr) {
	u := nixparse.UnwrapParen(arg)
	if _, isStr := u.(*nixparse.StringExpr); isStr {
		a.emit("PERF077", app.Span,
			"`builtins.fetchTarball` with a plain URL (no `sha256`) re-downloads on `tarball-ttl` expiry during evaluation.",
			"Pin a `sha256` in `builtins.fetchTarball { url = ...; sha256 = ...; }` or move to flake inputs.",
			nil)
		return
	}
	if as, ok := u.(*nixparse.AttrSetExpr); ok && len(as.Bindings) > 0 {
		hasHash := false
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic && (nb.Path[0].Static == "sha256" || nb.Path[0].Static == "hash") {
					hasHash = true
				}
			case *nixparse.InheritBinding:
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && (seg.Static == "sha256" || seg.Static == "hash") {
						hasHash = true
					}
				}
			}
		}
		if !hasHash {
			a.emit("PERF077", app.Span,
				"`builtins.fetchTarball { ... }` without `sha256` re-downloads on `tarball-ttl` expiry during evaluation.",
				"Add `sha256 = ...;` or move the dependency to a flake input.",
				nil)
		}
	}
}
