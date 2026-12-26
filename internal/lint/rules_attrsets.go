package lint

// Attrset lint rules: filterAttrs, mapAttrs, genAttrs, listToAttrs, attrNames/Values, merge/remove/path ops.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF031 & PERF032: key-only `filterAttrs` -> `builtins.removeAttrs` / `builtins.intersectAttrs`.
func (a *analyzer) checkFilterAttrsBuiltins(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) {
	// Skip if parent is `attrNames`, `attrValues` (PERF033), or another `filterAttrs` (PERF067).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "attrNames"); ok && len(pArgs) == 1 && nixparse.UnwrapParen(pArgs[0]) == app {
			return
		}
		if _, pArgs, ok := matchCall(pApp, "attrValues"); ok && len(pArgs) == 1 && nixparse.UnwrapParen(pArgs[0]) == app {
			return
		}
		if _, pArgs, ok := matchCall(pApp, "filterAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	keyParam, valParam, body, ok := extractTwoArgLambda(predArg)
	if !ok {
		return
	}
	if usesIdent(body, valParam) {
		return
	}
	body = nixparse.UnwrapParen(body)

	// PERF031 Case 1: `filterAttrs (k: _: k != key) s`
	if b, ok := body.(*nixparse.BinaryExpr); ok && b.Op == nixparse.TokNeq {
		var keyExpr nixparse.Expr
		if isIdentNamed(b.Left, keyParam) && !usesIdent(b.Right, keyParam) {
			keyExpr = b.Right
		} else if isIdentNamed(b.Right, keyParam) && !usesIdent(b.Left, keyParam) {
			keyExpr = b.Left
		}
		if keyExpr != nil && !isNonStringLiteral(keyExpr) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s [ %s ]",
				formatAsArg(a.file, setArg), formatAsSelectTarget(a.file, keyExpr)))
			var fix *Fix
			// Auto-fix is provably safe when keyExpr is a static string literal (never null/non-string).
			if hasStaticString(keyExpr) {
				fix = &Fix{
					Title: "Replace key-exclusion `filterAttrs` with `builtins.removeAttrs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF031", app.Span,
				"`filterAttrs` excluding a single key rebuilds the attrset in pure Nix instead of native `builtins.removeAttrs`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
	}

	// PERF031 Case 1b: `k != "a" && k != "b" && ...` -> `builtins.removeAttrs s [ "a" "b" ... ]`
	if b, ok := body.(*nixparse.BinaryExpr); ok && b.Op == nixparse.TokAndAnd {
		if keys, ok := extractKeyNeqChain(body, keyParam); ok && len(keys) >= 2 {
			allStatic := true
			elems := make([]string, len(keys))
			for i, ke := range keys {
				if !hasStaticString(ke) {
					allStatic = false
				}
				elems[i] = formatAsSelectTarget(a.file, ke)
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s [ %s ]",
				formatAsArg(a.file, setArg), strings.Join(elems, " ")))
			var fix *Fix
			if allStatic {
				fix = &Fix{
					Title: "Replace multi-key exclusion `filterAttrs` with `builtins.removeAttrs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF031", app.Span,
				"`filterAttrs` excluding multiple keys with `&&` rebuilds the attrset in pure Nix instead of native `builtins.removeAttrs`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
	}

	// Negated forms: `!(elem k keys)` and `!(other ? ${k})` / `!(hasAttr k other)`
	if u, ok := body.(*nixparse.UnaryExpr); ok && u.Op == nixparse.TokNot {
		inner := nixparse.UnwrapParen(u.Expr)
		// PERF031 Case 2: `!(elem k keys)`
		if _, elemArgs, ok := matchCall(inner, "elem"); ok && len(elemArgs) == 2 &&
			isIdentNamed(elemArgs[0], keyParam) && !usesIdent(elemArgs[1], keyParam) {
			keysExpr := elemArgs[1]
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s %s",
				formatAsArg(a.file, setArg), formatAsArg(a.file, keysExpr)))
			var fix *Fix
			if isStringLiteralList(keysExpr) {
				fix = &Fix{
					Title: "Replace `filterAttrs (k: _: !(elem k ...))` with `builtins.removeAttrs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF031", app.Span,
				"`filterAttrs` excluding keys via `!elem` runs O(n * m) in pure Nix instead of native `builtins.removeAttrs`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
		// PERF031 Case 3: `!(other ? ${k})` or `!(hasAttr k other)`
		if other, ok := matchHasAttrKey(inner, keyParam); ok {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s (builtins.attrNames %s)",
				formatAsArg(a.file, setArg), formatAsArg(a.file, other)))
			var fix *Fix
			if isSyntacticallyPureAttrSetExpr(other) {
				fix = &Fix{
					Title: "Replace `filterAttrs` set-difference with `builtins.removeAttrs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF031", app.Span,
				"`filterAttrs` excluding keys from another attrset rebuilds in pure Nix instead of native `builtins.removeAttrs`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
	}

	// PERF032 Case 1: `other ? ${k}` or `hasAttr k other` -> `builtins.intersectAttrs other s`
	if other, ok := matchHasAttrKey(body, keyParam); ok {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.intersectAttrs %s %s",
			formatAsArg(a.file, other), formatAsArg(a.file, setArg)))
		var fix *Fix
		if isSyntacticallyPureAttrSetExpr(other) {
			fix = &Fix{
				Title: "Replace `filterAttrs` key intersection with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF032", app.Span,
			"`filterAttrs` selecting keys present in another attrset runs in pure Nix instead of native `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return
	}

	// PERF032 Case 2: `elem k keys` -> `builtins.intersectAttrs (builtins.listToAttrs (builtins.map (name: { inherit name; value = null; }) keys)) s`
	if _, elemArgs, ok := matchCall(body, "elem"); ok && len(elemArgs) == 2 &&
		isIdentNamed(elemArgs[0], keyParam) && !usesIdent(elemArgs[1], keyParam) {
		keysExpr := elemArgs[1]
		repl := a.maybeWrapExpr(fmt.Sprintf(
			"builtins.intersectAttrs (builtins.listToAttrs (builtins.map (name: { inherit name; value = null; }) %s)) %s",
			formatAsArg(a.file, keysExpr), formatAsArg(a.file, setArg)))
		var fix *Fix
		if isStringLiteralList(keysExpr) {
			fix = &Fix{
				Title: "Replace `filterAttrs (k: _: elem k ...)` with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF032", app.Span,
			"`filterAttrs` selecting keys via `elem` runs O(n * m) in pure Nix instead of native `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return
	}

	// PERF032 Case 3: `k == "a"` or `k == "a" || k == "b" || ...` -> `builtins.intersectAttrs { a = null; b = null; } s`
	if keys, ok := extractKeyEqChain(body, keyParam); ok && len(keys) >= 1 {
		seen := make(map[string]bool, len(keys))
		allStaticUnique := true
		bindings := make([]string, 0, len(keys))
		for _, ke := range keys {
			s, ok := evalStaticString(ke)
			if !ok {
				allStaticUnique = false
				break
			}
			if !seen[s] {
				seen[s] = true
				bindings = append(bindings, fmt.Sprintf("%s = null;", formatNixAttrSegment(s)))
			}
		}
		var repl string
		var fix *Fix
		if allStaticUnique && len(bindings) > 0 {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.intersectAttrs { %s } %s",
				strings.Join(bindings, " "), formatAsArg(a.file, setArg)))
			fix = &Fix{
				Title: "Replace key-equality `filterAttrs` with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		} else {
			repl = fmt.Sprintf("builtins.intersectAttrs { ${%s} = null; } %s",
				strings.TrimSpace(a.file.Slice(keys[0].GetSpan())), formatAsArg(a.file, setArg))
		}
		a.emit("PERF032", app.Span,
			"`filterAttrs` selecting specific keys with `==`/`||` iterates all attributes in pure Nix instead of O(k log n) `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
	}
}

func matchHasAttrKey(e nixparse.Expr, keyParam string) (nixparse.Expr, bool) {
	e = nixparse.UnwrapParen(e)
	if ha, ok := e.(*nixparse.HasAttrExpr); ok && len(ha.Path) == 1 && ha.Path[0].IsDynamic {
		if isIdentNamed(ha.Path[0].Dynamic, keyParam) && !usesIdent(ha.Target, keyParam) {
			return ha.Target, true
		}
	}
	if _, args, ok := matchCall(e, "hasAttr"); ok && len(args) == 2 {
		if isIdentNamed(args[0], keyParam) && !usesIdent(args[1], keyParam) {
			return args[1], true
		}
	}
	return nil, false
}

// PERF033: `attrValues (filterAttrs ...)` -> avoid throwaway intermediate attrset.
func (a *analyzer) checkAttrValuesOfFilterAttrs(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) {
	keyParam, valParam, body, ok := extractTwoArgLambda(predArg)
	if !ok {
		return
	}
	keyUsed := keyParam != valParam && usesIdent(body, keyParam)
	valUsed := usesIdent(body, valParam)
	if !keyUsed {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) (builtins.attrValues %s)",
			valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, setArg)))
		a.emit("PERF033", app.Span,
			"`attrValues (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting values.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `attrValues (filterAttrs ...)` with `builtins.filter` over `builtins.attrValues`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if !valUsed {
		// Key-only predicate: `builtins.map (k: s.${k}) (builtins.filter (k: pred) (builtins.attrNames s))`
		setFV := freeVars(setArg)
		_, isSimpleSet := nixparse.StaticCallPath(setArg)
		bodySrc := strings.TrimSpace(a.file.Slice(body.GetSpan()))
		var repl string
		if isSimpleSet && !setFV[keyParam] {
			sTarget := formatAsSelectTarget(a.file, setArg)
			sArg := formatAsArg(a.file, setArg)
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s.${%s}) (builtins.filter (%s: %s) (builtins.attrNames %s))",
				keyParam, sTarget, keyParam, keyParam, bodySrc, sArg))
		} else {
			used := freeVars(body)
			for k := range setFV {
				used[k] = true
			}
			used[keyParam] = true
			sVar := freshParam("_s", used)
			repl = a.maybeWrapLetOrIf(fmt.Sprintf("let %s = %s; in builtins.map (%s: %s.${%s}) (builtins.filter (%s: %s) (builtins.attrNames %s))",
				sVar, strings.TrimSpace(a.file.Slice(setArg.GetSpan())), keyParam, sVar, keyParam, keyParam, bodySrc, sVar))
		}
		a.emit("PERF033", app.Span,
			"`attrValues (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting values.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `attrValues (filterAttrs ...)` with `builtins.map` + `builtins.filter` over `builtins.attrNames`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF033: `attrNames (filterAttrs ...)` -> `builtins.filter` over `builtins.attrNames` (all 4 key/value combinations!).
func (a *analyzer) checkAttrNamesOfFilterAttrs(app *nixparse.AppExpr, predArg, setArg nixparse.Expr) {
	keyParam, valParam, body, ok := extractTwoArgLambda(predArg)
	if !ok {
		// Also handle function-path predicate `attrNames (filterAttrs cond s)` and
		// curried 1-arg lambda `attrNames (filterAttrs (k: f) s)` when `s` is a static path.
		if _, isSimpleSet := nixparse.StaticCallPath(setArg); !isSimpleSet {
			return
		}
		setFV := freeVars(setArg)
		predFV := freeVars(predArg)
		used := make(map[string]bool, len(setFV)+len(predFV)+2)
		for k := range setFV {
			used[k] = true
		}
		for k := range predFV {
			used[k] = true
		}
		sTarget := formatAsSelectTarget(a.file, setArg)
		sArg := formatAsArg(a.file, setArg)
		if _, isPath := nixparse.StaticCallPath(predArg); isPath {
			kVar := freshParam("k", used)
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s %s %s.${%s}) (builtins.attrNames %s)",
				kVar, formatAsArg(a.file, predArg), kVar, sTarget, kVar, sArg))
			a.emit("PERF033", app.Span,
				"`attrNames (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting names.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `attrNames (filterAttrs ...)` with `builtins.filter` over `builtins.attrNames`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		if lam1, ok1 := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok1 && !lam1.HasFormals && lam1.Param != "" {
			kVar := lam1.Param
			if kVar == "_" || setFV[kVar] {
				kVar = freshParam("k", used)
			}
			bodyStr := strings.TrimSpace(a.file.Slice(lam1.Body.GetSpan()))
			if lam1.Param != "_" && kVar != lam1.Param {
				return
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: (%s) %s.${%s}) (builtins.attrNames %s)",
				kVar, bodyStr, sTarget, kVar, sArg))
			a.emit("PERF033", app.Span,
				"`attrNames (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting names.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `attrNames (filterAttrs ...)` with `builtins.filter` over `builtins.attrNames`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		return
	}
	keyUsed := keyParam != valParam && usesIdent(body, keyParam)
	valUsed := usesIdent(body, valParam)
	bodySrc := strings.TrimSpace(a.file.Slice(body.GetSpan()))

	if !valUsed {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) (builtins.attrNames %s)",
			keyParam, bodySrc, formatAsArg(a.file, setArg)))
		a.emit("PERF033", app.Span,
			"`attrNames (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting names.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `attrNames (filterAttrs ...)` with `builtins.filter` over `builtins.attrNames`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Value is used (with or without key): avoid building a throwaway filtered attrset via `listToAttrs`.
	setFV := freeVars(setArg)
	bodyFV := freeVars(body)
	used := make(map[string]bool, len(setFV)+len(bodyFV)+2)
	for k := range setFV {
		used[k] = true
	}
	for k := range bodyFV {
		used[k] = true
	}
	used[valParam] = true

	kVar := keyParam
	if !keyUsed || kVar == "_" || kVar == valParam {
		kVar = freshParam("k", used)
	}
	_, isSimpleSet := nixparse.StaticCallPath(setArg)
	var repl string
	if isSimpleSet && !setFV[kVar] {
		sTarget := formatAsSelectTarget(a.file, setArg)
		sArg := formatAsArg(a.file, setArg)
		if isIdentNamed(body, valParam) {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s.${%s}) (builtins.attrNames %s)",
				kVar, sTarget, kVar, sArg))
		} else {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: let %s = %s.${%s}; in %s) (builtins.attrNames %s)",
				kVar, valParam, sTarget, kVar, bodySrc, sArg))
		}
	} else {
		used[kVar] = true
		sVar := freshParam("_s", used)
		setSrc := strings.TrimSpace(a.file.Slice(setArg.GetSpan()))
		if isIdentNamed(body, valParam) {
			repl = a.maybeWrapLetOrIf(fmt.Sprintf("let %s = %s; in builtins.filter (%s: %s.${%s}) (builtins.attrNames %s)",
				sVar, setSrc, kVar, sVar, kVar, sVar))
		} else {
			repl = a.maybeWrapLetOrIf(fmt.Sprintf("let %s = %s; in builtins.filter (%s: let %s = %s.${%s}; in %s) (builtins.attrNames %s)",
				sVar, setSrc, kVar, valParam, sVar, kVar, bodySrc, sVar))
		}
	}
	a.emit("PERF033", app.Span,
		"`attrNames (filterAttrs ...)` builds a throwaway filtered attrset in pure Nix before extracting names.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `attrNames (filterAttrs ...)` with `builtins.filter` over `builtins.attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF034: `lib.mapAttrs' (k: v: nameValuePair k val) s` or `{ name = k; value = val; }` -> `builtins.mapAttrs`
func (a *analyzer) checkMapAttrsPrimeSameKey(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	keyParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok {
		return
	}
	unwrappedBody := nixparse.UnwrapParen(body)
	var valExpr nixparse.Expr
	if _, nvpArgs, ok := matchCall(unwrappedBody, "nameValuePair"); ok && len(nvpArgs) == 2 {
		if isIdentNamed(nvpArgs[0], keyParam) {
			valExpr = nvpArgs[1]
		} else if nvpApp, ok := unwrappedBody.(*nixparse.AppExpr); ok {
			// PERF057: `lib.mapAttrs' (k: v: lib.nameValuePair newKey newVal) s` -> inline `{ name = ...; value = ...; }`
			repl := fmt.Sprintf("{ name = %s; value = %s; }",
				strings.TrimSpace(a.file.Slice(nvpArgs[0].GetSpan())),
				strings.TrimSpace(a.file.Slice(nvpArgs[1].GetSpan())))
			a.emit("PERF057", nvpApp.Span,
				"Calling curried pure-Nix `lib.nameValuePair` inside `mapAttrs'` adds per-element thunk overhead.",
				fmt.Sprintf("Replace with inline attrset literal `%s`.", repl),
				&Fix{
					Title: "Replace `lib.nameValuePair` with inline `{ name = ...; value = ...; }` literal",
					Safe:  true,
					Edits: []TextEdit{{Start: nvpApp.Span.Start, End: nvpApp.Span.End, Replacement: repl}},
				})
			return
		}
	} else if as, ok := unwrappedBody.(*nixparse.AttrSetExpr); ok && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
		nameMatches := false
		var foundVal nixparse.Expr
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
					if nb.Path[0].Static == "name" && isIdentNamed(nb.Value, keyParam) {
						nameMatches = true
					} else if nb.Path[0].Static == "value" {
						foundVal = nb.Value
					}
				}
			case *nixparse.InheritBinding:
				if nb.From == nil {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic && seg.Static == "name" && keyParam == "name" {
							nameMatches = true
						}
						if !seg.IsDynamic && seg.Static == "value" && valParam == "value" {
							foundVal = &nixparse.Ident{Span: seg.Span, Name: "value"}
						}
					}
				}
			}
		}
		if nameMatches && foundVal != nil {
			valExpr = foundVal
		}
	}
	if valExpr == nil {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
		keyParam, valParam, a.file.Slice(valExpr.GetSpan()), formatAsArg(a.file, setArg)))
	a.emit("PERF034", app.Span,
		"`mapAttrs'` preserves the attribute name unchanged, allocating unnecessary `{ name; value; }` records and re-sorting via `listToAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-preserving `mapAttrs'` with `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF035: `lib.genAttrs (attrNames s) f` -> `builtins.mapAttrs`
func (a *analyzer) checkGenAttrsOfAttrNames(app *nixparse.AppExpr, listArg, fnArg nixparse.Expr) {
	_, anArgs, ok := matchCall(listArg, "attrNames")
	if !ok || len(anArgs) != 1 {
		return
	}
	setExpr := anArgs[0]
	setPath, hasSetPath := nixparse.StaticCallPath(setExpr)

	var repl string
	var fix *Fix
	if lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		kParam := lam.Param
		fv := freeVars(lam.Body)
		fv[kParam] = true
		vParam := freshParam("_", fv)

		// If setExpr is a static path and body accesses `s.${k}` or `getAttr k s`, replace those with `v`.
		bodySrc := a.file.Slice(lam.Body.GetSpan())
		if hasSetPath {
			vCandidate := freshParam("v", fv)
			var subEdits []TextEdit
			nixparse.Walk(lam.Body, func(n nixparse.Expr) bool {
				if sel, ok := n.(*nixparse.SelectExpr); ok && sel.Default == nil && len(sel.Path) == 1 && sel.Path[0].IsDynamic {
					if tp, ok := nixparse.StaticCallPath(sel.Target); ok && tp == setPath && isIdentNamed(sel.Path[0].Dynamic, kParam) {
						subEdits = append(subEdits, TextEdit{Start: sel.Span.Start - lam.Body.GetSpan().Start, End: sel.Span.End - lam.Body.GetSpan().Start, Replacement: vCandidate})
						return false
					}
				}
				return true
			})
			if len(subEdits) > 0 {
				vParam = vCandidate
				bodySrc = applyRelativeEdits(bodySrc, subEdits)
			}
		}
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
			kParam, vParam, bodySrc, formatAsArg(a.file, setExpr)))
		fix = &Fix{
			Title: "Replace `genAttrs (attrNames ...)` with `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	} else if _, ok := nixparse.StaticCallPath(fnArg); ok {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (name: _: %s name) %s",
			formatAsArg(a.file, fnArg), formatAsArg(a.file, setExpr)))
		fix = &Fix{
			Title: "Replace `genAttrs (attrNames ...)` with `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	} else {
		return
	}

	a.emit("PERF035", app.Span,
		"`genAttrs (attrNames s)` allocates a key list, temporary `{ name; value; }` records, and re-sorts via `listToAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
}

// PERF039: `subtractLists (attrNames s) xs` / `intersectLists (attrNames s) xs`
func (a *analyzer) checkListSetOpAttrNames(app *nixparse.AppExpr, fnShort string, firstArg, secondArg nixparse.Expr) {
	// Skip if parent is `== []` or `!= []` (handled cleanly in one pass by PERF050).
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && (pBin.Op == nixparse.TokEq || pBin.Op == nixparse.TokNeq) {
		if isEmptyList(pBin.Left) || isEmptyList(pBin.Right) {
			return
		}
	}
	_, anArgs, ok := matchCall(firstArg, "attrNames")
	if !ok || len(anArgs) != 1 {
		return
	}
	setExpr := anArgs[0]
	// Fast C++ path when BOTH sides are `attrNames`:
	//   `intersectLists (attrNames a) (attrNames b)` -> `builtins.attrNames (builtins.intersectAttrs a b)`
	//   `subtractLists (attrNames a) (attrNames b)`  -> `builtins.attrNames (builtins.removeAttrs b (builtins.attrNames a))`
	if _, anArgs2, ok2 := matchCall(secondArg, "attrNames"); ok2 && len(anArgs2) == 1 {
		setExpr2 := anArgs2[0]
		var repl, title string
		if fnShort == "intersectLists" {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.attrNames (builtins.intersectAttrs %s %s)",
				formatAsArg(a.file, setExpr), formatAsArg(a.file, setExpr2)))
			title = "Replace `intersectLists (attrNames a) (attrNames b)` with `builtins.attrNames (builtins.intersectAttrs a b)`"
		} else {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.attrNames (builtins.removeAttrs %s (builtins.attrNames %s))",
				formatAsArg(a.file, setExpr2), formatAsArg(a.file, setExpr)))
			title = "Replace `subtractLists (attrNames a) (attrNames b)` with `builtins.attrNames (builtins.removeAttrs b (builtins.attrNames a))`"
		}
		a.emit("PERF039", app.Span,
			fmt.Sprintf("`%s (attrNames a) (attrNames b)` allocates both key lists and scans in O(n * m) instead of native C++ attrset set operations.", fnShort),
			fmt.Sprintf("Replace with O(n log m) `%s`.", repl),
			&Fix{
				Title: title,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	fv := freeVars(setExpr)
	p := freshParam("x", fv)
	cond := fmt.Sprintf("builtins.isString %s && builtins.hasAttr %s %s", p, p, formatAsArg(a.file, setExpr))
	if fnShort == "subtractLists" {
		cond = "!(" + cond + ")"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s", p, cond, formatAsArg(a.file, secondArg)))
	a.emit("PERF039", app.Span,
		fmt.Sprintf("`%s (attrNames s) xs` allocates all keys and performs an O(n * m) linear scan.", fnShort),
		fmt.Sprintf("Replace with O(n log m) `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s (attrNames ...)` with `builtins.filter` + `builtins.hasAttr`", fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF137: `builtins.removeAttrs (builtins.removeAttrs s a) b` -> `builtins.removeAttrs s (a ++ b)`
// (or merged list literal `[ a1 b1 ... ]`).
func (a *analyzer) checkNestedRemoveAttrs(app *nixparse.AppExpr, setArg, keysArg nixparse.Expr) {
	// Skip inner call when parent is an outer `removeAttrs` whose first arg is this call.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "removeAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[0]) == app {
			return
		}
	}
	_, innerArgs, ok := matchCall(setArg, "removeAttrs")
	if !ok || len(innerArgs) != 2 {
		return
	}
	// Flatten arbitrary chain: removeAttrs (removeAttrs (removeAttrs s k1) k2) k3
	keyLists := []nixparse.Expr{keysArg, innerArgs[1]}
	baseSet := innerArgs[0]
	for {
		_, nextArgs, ok := matchCall(baseSet, "removeAttrs")
		if !ok || len(nextArgs) != 2 {
			break
		}
		keyLists = append(keyLists, nextArgs[1])
		baseSet = nextArgs[0]
	}
	// Reverse to original inner-to-outer order
	for i, j := 0, len(keyLists)-1; i < j; i, j = i+1, j-1 {
		keyLists[i], keyLists[j] = keyLists[j], keyLists[i]
	}

	allLiterals := true
	var mergedElems []string
	for _, kl := range keyLists {
		lst, ok := nixparse.UnwrapParen(kl).(*nixparse.ListExpr)
		if !ok {
			allLiterals = false
			break
		}
		for _, el := range lst.Elems {
			mergedElems = append(mergedElems, formatAsSelectTarget(a.file, el))
		}
	}

	var combinedKeys string
	if allLiterals {
		if len(mergedElems) == 0 {
			combinedKeys = "[ ]"
		} else {
			combinedKeys = "[ " + strings.Join(mergedElems, " ") + " ]"
		}
	} else {
		parts := make([]string, len(keyLists))
		for i, kl := range keyLists {
			parts[i] = formatAsEqOperand(a.file, kl)
		}
		combinedKeys = "(" + strings.Join(parts, " ++ ") + ")"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s %s", formatAsArg(a.file, baseSet), combinedKeys))
	a.emit("PERF137", app.Span,
		"Nested `builtins.removeAttrs` copies the entire attrset binding array multiple times instead of removing all keys in one pass.",
		fmt.Sprintf("Combine into one call: `%s`.", repl),
		&Fix{
			Title: "Combine nested `builtins.removeAttrs` into a single call",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF139: `builtins.listToAttrs [ { name = "a"; value = v1; } ... ]` (all static distinct keys) -> `{ a = v1; ... }`.
func (a *analyzer) checkStaticListToAttrsLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	seen := make(map[string]bool, len(lst.Elems))
	bindings := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		u := nixparse.UnwrapParen(el)
		var keyStr string
		var valExpr nixparse.Expr
		if as, ok := u.(*nixparse.AttrSetExpr); ok && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
			hasKey := false
			for _, b := range as.Bindings {
				ab, ok := b.(*nixparse.AttrBinding)
				if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
					return
				}
				switch ab.Path[0].Static {
				case "name":
					k, ok := nixparse.StaticString(ab.Value)
					if !ok {
						return
					}
					keyStr, hasKey = k, true
				case "value":
					valExpr = ab.Value
				default:
					return
				}
			}
			if !hasKey || valExpr == nil {
				return
			}
		} else if _, nvpArgs, ok := matchCall(u, "nameValuePair"); ok && len(nvpArgs) == 2 {
			k, ok := nixparse.StaticString(nvpArgs[0])
			if !ok {
				return
			}
			keyStr, valExpr = k, nvpArgs[1]
		} else {
			return
		}
		if seen[keyStr] {
			return
		}
		seen[keyStr] = true
		bindings = append(bindings, fmt.Sprintf("%s = %s;", formatNixAttrSegment(keyStr), strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))))
	}
	repl := "{ " + strings.Join(bindings, " ") + " }"
	a.emit("PERF139", app.Span,
		"`builtins.listToAttrs` on a static list of `{ name; value; }` literals allocates a list, N wrapper attrsets, and sorts keys at eval time instead of using an attrset literal.",
		fmt.Sprintf("Replace with literal attrset `%s`.", repl),
		&Fix{
			Title: "Replace static `builtins.listToAttrs` with direct attrset literal",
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

// PERF151: `lib.mergeAttrs a b` -> `a // b`.
func (a *analyzer) checkLibMergeAttrs(app *nixparse.AppExpr, fnName string, lhs, rhs nixparse.Expr) {
	if fnName == "mergeAttrs" && a.withDepth == 0 {
		return
	}
	// Skip when PERF002 already flagged the enclosing fold.
	if a.foldDepth > 0 && a.hasOverlappingRule(app.Span, "PERF002") {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	repl := a.maybeWrapUpdateExpr(fmt.Sprintf("%s // %s",
		formatAsUpdateOperand(a.file, lhs), formatAsUpdateOperand(a.file, rhs)))
	a.emit("PERF151", app.Span,
		fmt.Sprintf("`%s a b` calls a curried pure-Nix wrapper around the native C++ `//` operator.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.mergeAttrs` with native `//`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF057 upgrade: `lib.mapAttrsToList lib.nameValuePair s` ->
// `builtins.attrValues (builtins.mapAttrs (name: value: { inherit name value; }) s)`.
func (a *analyzer) checkMapAttrsToListNameValuePair(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	p, ok := nixparse.StaticCallPath(fnArg)
	if !ok {
		return
	}
	if p != "lib.nameValuePair" && p != "lib.attrsets.nameValuePair" && p != "attrsets.nameValuePair" &&
		!(p == "nameValuePair" && a.withDepth > 0) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.attrValues (builtins.mapAttrs (name: value: { inherit name value; }) %s)",
		formatAsArg(a.file, setArg)))
	a.emit("PERF057", app.Span,
		"`mapAttrsToList nameValuePair s` calls pure-Nix `mapAttrsToList` and curried `nameValuePair` on every attribute.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `mapAttrsToList nameValuePair` with `builtins.attrValues (builtins.mapAttrs ...)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF057 upgrade: `lib.nameValuePair k v` inside any traversal loop (when not already covered by a parent fix).
func (a *analyzer) checkNameValuePairInLoop(app *nixparse.AppExpr, fnName string, nameArg, valArg nixparse.Expr) {
	if a.loopDepth == 0 {
		return
	}
	if fnName == "nameValuePair" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) || a.hasOverlappingRule(app.Span, "PERF057") {
		return
	}
	repl := fmt.Sprintf("{ name = %s; value = %s; }",
		strings.TrimSpace(a.file.Slice(nameArg.GetSpan())),
		strings.TrimSpace(a.file.Slice(valArg.GetSpan())))
	a.emit("PERF057", app.Span,
		fmt.Sprintf("Calling curried pure-Nix `%s` inside a traversal loop allocates extra closures and thunks per element.", fnName),
		fmt.Sprintf("Replace with inline attrset literal `%s`.", repl),
		&Fix{
			Title: "Replace `lib.nameValuePair` with inline `{ name = ...; value = ...; }` literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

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
		var fix *Fix
		if isSyntacticallyPureAttrSetExpr(otherExpr) {
			fix = &Fix{
				Title: "Replace key-intersection `filterAttrs` with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF166", app.Span,
			"`filterAttrs (k: _: other ? ${k}) s` runs pure-Nix key filtering and `listToAttrs` instead of native C++ `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with O(min(|other|,|s|) log max) `%s`.", repl),
			fix)
		return true
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s (builtins.attrNames %s)",
		formatAsArg(a.file, setArg), formatAsArg(a.file, otherExpr)))
	var fix *Fix
	if isSyntacticallyPureAttrSetExpr(otherExpr) {
		fix = &Fix{
			Title: "Replace key-difference `filterAttrs` with `builtins.removeAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF166", app.Span,
		"`filterAttrs (k: _: !(other ? ${k})) s` runs pure-Nix key filtering and `listToAttrs` instead of native C++ `builtins.removeAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
	return true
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
		s, ok := nixparse.StaticString(el)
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
					bindings = append(bindings, fmt.Sprintf("%s = %s;", formatNixAttrSegment(k), valSrc))
				}
			}
		}
	} else if _, isPath := nixparse.StaticCallPath(fnArg); isPath {
		// Case B: direct function identifier/select `f` -> `{ k1 = f "k1"; ... }`.
		fnSrc := formatAsArg(a.file, fnArg)
		for _, k := range keys {
			bindings = append(bindings, fmt.Sprintf("%s = %s %s;", formatNixAttrSegment(k), fnSrc, escapeNixString(k)))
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

// PERF171: Nested inline-lambda `builtins.mapAttrs (k: v: body1) (builtins.mapAttrs (k: v: body2) s)` -> single `builtins.mapAttrs`.
func (a *analyzer) checkNestedInlineMapAttrs(app *nixparse.AppExpr, outerFn, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "mapAttrs"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	k1, v1, body1, ok := extractTwoArgLambda(outerFn)
	if !ok || k1 == v1 {
		return
	}
	_, innerArgs, ok := matchCall(setArg, "mapAttrs")
	if !ok || len(innerArgs) != 2 {
		return
	}
	k2, v2, body2, ok := extractTwoArgLambda(innerArgs[0])
	if !ok || k2 == v2 {
		return
	}
	// Require compatible key param names (same name, or outer key unused).
	if k1 != k2 && k1 != "_" && usesIdent(body1, k1) {
		return
	}
	// Avoid capturing k2/v2 if outer body references them freely from outer scope.
	if v2 != v1 && v2 != "_" && usesIdent(body1, v2) {
		return
	}
	if k2 != k1 && k2 != "_" && usesIdent(body1, k2) {
		return
	}
	fv2 := freeVars(body2)
	occ, cnt, safe := findSingleSafeIdentUse(body1, v1, fv2)
	if !safe || cnt > 1 {
		return
	}
	var fusedBody string
	if cnt == 0 {
		fusedBody = strings.TrimSpace(a.file.Slice(body1.GetSpan()))
	} else {
		fusedBody = spliceExprText(a.file, body1, occ, formatAsArg(a.file, body2))
	}
	outK := k2
	if k2 == "_" && k1 != "_" {
		outK = k1
	}
	outV := v2
	if cnt == 0 {
		outV = "_"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
		outK, outV, fusedBody, formatAsArg(a.file, innerArgs[1])))
	a.emit("PERF171", app.Span,
		"Nested inline-lambda `mapAttrs` calls allocate an intermediate attrset and dispatch separate closures per attribute.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested inline-lambda `mapAttrs` into a single `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF045: static string-literal path passed to attrByPath / hasAttrByPath / getAttrFromPath / setAttrByPath.
func (a *analyzer) checkStaticAttrPathHelper(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	short := isStaticAttrPathFn(fnName)
	if short == "" {
		return
	}
	switch short {
	case "attrByPath":
		if len(args) != 3 {
			return
		}
		segs, ok := extractStaticStringList(args[0])
		if !ok {
			return
		}
		pathStr := formatStaticAttrPath(segs)
		targetStr := formatAsSelectTarget(a.file, args[2])
		defStr := formatAsOrDefault(a.file, args[1])
		repl := a.maybeWrapCompound(fmt.Sprintf("%s.%s or %s", targetStr, pathStr, defStr), true)
		a.emit("PERF045", app.Span,
			"`attrByPath` with a static literal path evaluates recursive pure Nix instead of native attribute selection.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace static `attrByPath` with native `.` / `or` selection",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})

	case "hasAttrByPath":
		if len(args) != 2 {
			return
		}
		segs, ok := extractStaticStringList(args[0])
		if !ok {
			return
		}
		pathStr := formatStaticAttrPath(segs)
		targetStr := formatAsSelectTarget(a.file, args[1])
		repl := a.maybeWrapCompound(fmt.Sprintf("%s ? %s", targetStr, pathStr), true)
		a.emit("PERF045", app.Span,
			"`hasAttrByPath` with a static literal path evaluates recursive pure Nix instead of native `?` operator.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace static `hasAttrByPath` with native `?` operator",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})

	case "getAttrFromPath":
		if len(args) != 2 {
			return
		}
		segs, ok := extractStaticStringList(args[0])
		if !ok {
			return
		}
		pathStr := formatStaticAttrPath(segs)
		targetStr := formatAsSelectTarget(a.file, args[1])
		repl := fmt.Sprintf("%s.%s", targetStr, pathStr)
		// Wrap only if targetStr itself was parenthesized and we're in a list? Actually `(f x).a.b` is a single list elem in Nix,
		// so SelectExpr never needs outer parens!
		a.emit("PERF045", app.Span,
			"`getAttrFromPath` with a static literal path evaluates recursive pure Nix instead of native `.` selection.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace static `getAttrFromPath` with native `.` selection",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})

	case "setAttrByPath":
		if len(args) != 2 {
			return
		}
		segs, ok := extractStaticStringList(args[0])
		if !ok {
			return
		}
		pathStr := formatStaticAttrPath(segs)
		valStr := strings.TrimSpace(a.file.Slice(args[1].GetSpan()))
		repl := fmt.Sprintf("{ %s = %s; }", pathStr, valStr)
		a.emit("PERF045", app.Span,
			"`setAttrByPath` with a static literal path builds nested attrsets recursively in pure Nix instead of an attrset literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace static `setAttrByPath` with native nested attrset literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// checkFoldlAttrs handles PERF001-PERF004, PERF046, PERF053, PERF055 for `lib.foldlAttrs`.
func (a *analyzer) checkFoldlAttrs(app *nixparse.AppExpr, fnName string, stepFn, initExpr, setExpr nixparse.Expr) {
	accParam, keyParam, valParam, body, ok := extractThreeArgLambda(stepFn)
	if !ok {
		return
	}
	bodyUnwrapped := unwrapLetBody(nixparse.UnwrapParen(body))
	isDirectBody := bodyUnwrapped == nixparse.UnwrapParen(body)
	keyUnused := !usesIdent(body, keyParam)

	// PERF055: O(n^3) unique inside foldlAttrs accumulator
	if a.checkUniqueInFoldBody(app, fnName, accParam, "", bodyUnwrapped, initExpr, nil, false) {
		return
	}

	// PERF004: `lib.recursiveUpdate acc ...` inside foldlAttrs
	if callFn, callArgs := nixparse.FlattenApp(bodyUnwrapped); len(callArgs) == 2 {
		if cp, ok := nixparse.StaticCallPath(callFn); ok && shortFnName(cp) == "recursiveUpdate" {
			if isIdentNamed(callArgs[0], accParam) || isIdentNamed(callArgs[1], accParam) {
				if as, ok := nixparse.UnwrapParen(setExpr).(*nixparse.AttrSetExpr); ok && len(as.Bindings) <= 3 {
					return
				}
				a.emit("PERF004", app.Span,
					"Folding `recursiveUpdate` inside `foldlAttrs` clones nested attrsets quadratically.",
					"Use `lib.mkMerge`, `lib.zipAttrsWith`, or a divide-and-conquer merge.",
					nil)
				return
			}
		}
	}

	// Quadratic binary ops inside foldlAttrs: `++`, `//`, `+`
	if bin, ok := bodyUnwrapped.(*nixparse.BinaryExpr); ok {
		switch bin.Op {
		case nixparse.TokConcat:
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Use `lib.mapAttrsToList`, `builtins.concatLists`, or `builtins.map`/`builtins.concatMap` over `builtins.attrValues` instead of `++` in `foldlAttrs`."
				if isDirectBody && isIdentNamed(bin.Left, accParam) && isEmptyList(initExpr) && !usesIdent(bin.Right, accParam) {
					rhs := nixparse.UnwrapParen(bin.Right)
					var repl string
					safe := false
					if listLit, ok := rhs.(*nixparse.ListExpr); ok && len(listLit.Elems) == 1 {
						elSrc := a.file.Slice(listLit.Elems[0].GetSpan())
						if keyUnused {
							repl = fmt.Sprintf("builtins.map (%s: %s) (builtins.attrValues %s)", valParam, elSrc, formatAsArg(a.file, setExpr))
							safe = true
						} else {
							repl = fmt.Sprintf("lib.mapAttrsToList (%s: %s: %s) %s", keyParam, valParam, elSrc, formatAsArg(a.file, setExpr))
							safe = a.inScope("lib") && !a.isCallShadowed("lib.mapAttrsToList")
						}
					} else {
						rhsSrc := a.file.Slice(rhs.GetSpan())
						if keyUnused {
							repl = fmt.Sprintf("builtins.concatMap (%s: %s) (builtins.attrValues %s)", valParam, rhsSrc, formatAsArg(a.file, setExpr))
							safe = true
						} else {
							repl = fmt.Sprintf("builtins.concatLists (lib.mapAttrsToList (%s: %s: %s) %s)", keyParam, valParam, rhsSrc, formatAsArg(a.file, setExpr))
							safe = a.inScope("lib") && !a.isCallShadowed("lib.mapAttrsToList")
						}
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					if safe {
						fix = &Fix{
							Title: "Replace quadratic `++` inside `foldlAttrs` with O(n) list construction",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						}
					}
				}
				a.emit("PERF001", app.Span,
					fmt.Sprintf("Quadratic list concatenation (`++`) inside `%s` copies the accumulator on every attribute.", fnName),
					suggestion, fix)
				return
			}

		case nixparse.TokUpdate:
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Use `lib.mergeAttrsList`, `lib.concatMapAttrs`, or `builtins.listToAttrs` instead of `//` inside `foldlAttrs`."
				if isDirectBody && isIdentNamed(bin.Left, accParam) && isEmptyAttrSet(initExpr) && !usesIdent(bin.Right, accParam) && a.inScope("lib") && !a.isCallShadowed("lib.mergeAttrsList") {
					var repl string
					if keyUnused {
						if isIdentNamed(bin.Right, valParam) {
							repl = fmt.Sprintf("lib.mergeAttrsList (builtins.attrValues %s)", formatAsArg(a.file, setExpr))
						} else {
							repl = fmt.Sprintf("lib.mergeAttrsList (builtins.map (%s: %s) (builtins.attrValues %s))",
								valParam, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, setExpr))
						}
					} else {
						repl = fmt.Sprintf("lib.mergeAttrsList (lib.mapAttrsToList (%s: %s: %s) %s)",
							keyParam, valParam, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, setExpr))
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Replace quadratic `//` inside `foldlAttrs` with `lib.mergeAttrsList`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF002", app.Span,
					fmt.Sprintf("Quadratic attribute set update (`//`) inside `%s` copies growing binding arrays every iteration.", fnName),
					suggestion, fix)
				return
			}

		case nixparse.TokPlus:
			if isStringExpr(initExpr) && (isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) || leftMostPlusIs(bin, accParam)) {
				a.emit("PERF003", app.Span,
					fmt.Sprintf("Quadratic string concatenation (`+`) inside `%s` copies the accumulated string on every attribute.", fnName),
					"Use `lib.concatMapAttrsStringSep \"\"` or `builtins.concatStringsSep` instead of `+` in `foldlAttrs`.",
					nil)
				return
			}
		}
	}

	// Conditional quadratic accumulation inside `if ... then ... else ...` in foldlAttrs
	if ifExpr, ok := bodyUnwrapped.(*nixparse.IfExpr); ok {
		for _, branch := range []nixparse.Expr{ifExpr.Then, ifExpr.Else} {
			bExpr := unwrapLetBody(nixparse.UnwrapParen(branch))
			bin, ok := bExpr.(*nixparse.BinaryExpr)
			if !ok {
				continue
			}
			switch bin.Op {
			case nixparse.TokConcat:
				if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
					a.emit("PERF001", app.Span,
						fmt.Sprintf("Conditional quadratic list concatenation (`++`) inside `%s` copies the accumulator on every appended element.", fnName),
						"Use `builtins.concatLists` / `lib.mapAttrsToList` or `builtins.filter` over `builtins.attrValues`.",
						nil)
					return
				}
			case nixparse.TokUpdate:
				if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
					a.emit("PERF002", app.Span,
						fmt.Sprintf("Conditional quadratic attribute set update (`//`) inside `%s` copies growing binding arrays.", fnName),
						"Collect updates into a list and merge with `lib.mergeAttrsList` or `builtins.listToAttrs`.",
						nil)
					return
				}
			}
		}
	}

	// PERF046: `lib.foldlAttrs (acc: _: v: body) init s` ignores key -> `builtins.foldl' (acc: v: body) init (builtins.attrValues s)`
	if keyUnused {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.foldl' (%s: %s: %s) %s (builtins.attrValues %s)",
			accParam, valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, initExpr), formatAsArg(a.file, setExpr)))
		a.emit("PERF046", app.Span,
			"`foldlAttrs` ignores the attribute name, allocating `attrNames` and looking up every key in pure Nix.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace key-ignoring `foldlAttrs` with `builtins.foldl'` over `builtins.attrValues`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF047: `lib.concatMapAttrsStringSep sep (_: v: body) s` -> `builtins.concatStringsSep sep (builtins.map (v: body) (builtins.attrValues s))`
func (a *analyzer) checkConcatMapAttrsStringSepUnusedKey(app *nixparse.AppExpr, sepArg, fnArg, setArg nixparse.Expr) {
	keyParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, keyParam) {
		return
	}
	var repl string
	if isIdentNamed(body, valParam) {
		repl = fmt.Sprintf("builtins.concatStringsSep %s (builtins.attrValues %s)",
			formatAsArg(a.file, sepArg), formatAsArg(a.file, setArg))
	} else {
		repl = fmt.Sprintf("builtins.concatStringsSep %s (builtins.map (%s: %s) (builtins.attrValues %s))",
			formatAsArg(a.file, sepArg), valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, setArg))
	}
	repl = a.maybeWrapExpr(repl)
	a.emit("PERF047", app.Span,
		"`concatMapAttrsStringSep` ignores the key and allocates a throwaway intermediate attrset via `mapAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-ignoring `concatMapAttrsStringSep` with `builtins.concatStringsSep` over `builtins.attrValues`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF053: `foldl' (acc: k: removeAttrs acc [ k ]) s keys` -> `builtins.removeAttrs s keys`.
func (a *analyzer) checkFoldRemoveAttrs(app *nixparse.AppExpr, fnName, accParam, elemParam string, bodyUnwrapped, initExpr, listExpr nixparse.Expr, isDirectBody bool) bool {
	if !isDirectBody {
		return false
	}
	_, raArgs, ok := matchCall(bodyUnwrapped, "removeAttrs")
	if !ok || len(raArgs) != 2 {
		return false
	}
	if !isIdentNamed(raArgs[0], accParam) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(raArgs[1]).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) != 1 || !isIdentNamed(lst.Elems[0], elemParam) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.removeAttrs %s %s",
		formatAsArg(a.file, initExpr), formatAsArg(a.file, listExpr)))
	a.emit("PERF053", app.Span,
		fmt.Sprintf("Folding `removeAttrs` one key at a time inside `%s` copies the attrset in O(n * m).", fnName),
		fmt.Sprintf("Replace with single bulk `%s`.", repl),
		&Fix{
			Title: "Replace per-key `removeAttrs` fold with single `builtins.removeAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF056: `lib.mapAttrsToList (_: v: body) (lib.filterAttrs (_: v: pred) s)` -> `builtins.map` + `builtins.filter` over `builtins.attrValues`.
func (a *analyzer) checkMapAttrsToListOfFilterAttrs(app *nixparse.AppExpr, mapKey, mapVal string, mapBody, setArg nixparse.Expr) bool {
	_, faArgs, ok := matchCall(setArg, "filterAttrs")
	if !ok || len(faArgs) != 2 {
		return false
	}
	fKey, fVal, fBody, ok := extractTwoArgLambda(faArgs[0])
	if !ok || usesIdent(fBody, fKey) {
		return false
	}
	innerSet := faArgs[1]
	filterPart := fmt.Sprintf("builtins.filter (%s: %s) (builtins.attrValues %s)",
		fVal, a.file.Slice(fBody.GetSpan()), formatAsArg(a.file, innerSet))
	var repl string
	if isIdentNamed(mapBody, mapVal) {
		repl = a.maybeWrapExpr(filterPart)
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (%s)",
			mapVal, a.file.Slice(mapBody.GetSpan()), filterPart))
	}
	a.emit("PERF056", app.Span,
		"`mapAttrsToList` over `filterAttrs` ignores keys and allocates two throwaway intermediate attrsets.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-ignoring `mapAttrsToList (filterAttrs ...)` with `builtins.map`/`builtins.filter` over `builtins.attrValues`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF057: `builtins.listToAttrs (builtins.map (x: lib.nameValuePair k v) xs)` -> `{ name = k; value = v; }`.
func (a *analyzer) checkListToAttrsNameValuePair(app *nixparse.AppExpr, arg nixparse.Expr) {
	if _, mapArgs, ok := matchCall(arg, "map"); ok && len(mapArgs) == 2 {
		// Skip when PERF010 handles `listToAttrs (map ... (attrNames s))`.
		if _, anArgs, ok := matchCall(mapArgs[1], "attrNames"); ok && len(anArgs) == 1 {
			return
		}
		lam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
		if !ok {
			return
		}
		a.emitNameValuePairInlineFix(nixparse.UnwrapParen(lam.Body), "listToAttrs (map ...)")
		return
	}
	if _, cmArgs, ok := matchCall(arg, "concatMap"); ok && len(cmArgs) == 2 {
		lam, ok := nixparse.UnwrapParen(cmArgs[0]).(*nixparse.LambdaExpr)
		if !ok {
			return
		}
		// Check singleton list `[ (lib.nameValuePair k v) ]` or `if cond then [ (lib.nameValuePair k v) ] else []`
		nixparse.Walk(lam.Body, func(node nixparse.Expr) bool {
			if nvpApp, ok := node.(*nixparse.AppExpr); ok {
				if _, nvpArgs, ok := matchCall(nvpApp, "nameValuePair"); ok && len(nvpArgs) == 2 {
					a.emitNameValuePairInlineFix(nvpApp, "listToAttrs (concatMap ...)")
					return false
				}
			}
			return true
		})
	}
}

func (a *analyzer) emitNameValuePairInlineFix(expr nixparse.Expr, ctx string) {
	nvpApp, ok := expr.(*nixparse.AppExpr)
	if !ok {
		return
	}
	_, nvpArgs, ok := matchCall(nvpApp, "nameValuePair")
	if !ok || len(nvpArgs) != 2 {
		return
	}
	repl := fmt.Sprintf("{ name = %s; value = %s; }",
		strings.TrimSpace(a.file.Slice(nvpArgs[0].GetSpan())),
		strings.TrimSpace(a.file.Slice(nvpArgs[1].GetSpan())))
	a.emit("PERF057", nvpApp.Span,
		fmt.Sprintf("Calling curried pure-Nix `lib.nameValuePair` inside `%s` adds per-element thunk overhead.", ctx),
		fmt.Sprintf("Replace with inline attrset literal `%s`.", repl),
		&Fix{
			Title: "Replace `lib.nameValuePair` with inline `{ name = ...; value = ...; }` literal",
			Safe:  true,
			Edits: []TextEdit{{Start: nvpApp.Span.Start, End: nvpApp.Span.End, Replacement: repl}},
		})
}

// PERF058: `builtins.map (x: x.k) (builtins.filter (x: x ? k) xs)` -> `builtins.catAttrs "k" xs` (Safe: false).
func (a *analyzer) checkMapAttrOfFilterHasAttr(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	_, filterArgs, ok := a.matchCall(listArg, "filter")
	if !ok || len(filterArgs) != 2 {
		return
	}
	mLam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr)
	if !ok || mLam.HasFormals || mLam.Param == "" {
		return
	}
	sel, ok := nixparse.UnwrapParen(mLam.Body).(*nixparse.SelectExpr)
	if !ok || sel.Default != nil || len(sel.Path) != 1 || sel.Path[0].IsDynamic || sel.Path[0].Static == "" {
		return
	}
	if !isIdentNamed(sel.Target, mLam.Param) {
		return
	}
	attrName := sel.Path[0].Static

	fLam, ok := nixparse.UnwrapParen(filterArgs[0]).(*nixparse.LambdaExpr)
	if !ok || fLam.HasFormals || fLam.Param == "" {
		return
	}
	ha, ok := nixparse.UnwrapParen(fLam.Body).(*nixparse.HasAttrExpr)
	if !ok || len(ha.Path) != 1 || ha.Path[0].IsDynamic || ha.Path[0].Static != attrName {
		return
	}
	if !isIdentNamed(ha.Target, fLam.Param) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.catAttrs %s %s",
		escapeNixString(attrName), formatAsArg(a.file, filterArgs[1])))
	a.emit("PERF058", app.Span,
		fmt.Sprintf("`map (x: x.%s) (filter (x: x ? %s) xs)` runs two passes and allocates an intermediate list instead of native `builtins.catAttrs`.", attrName, attrName),
		fmt.Sprintf("When all elements are guaranteed to be attrsets, replace with `%s` (note: `catAttrs` throws on non-attrsets like `null`).", repl),
		&Fix{
			Title: "Replace `map`/`filter` attribute extraction with `builtins.catAttrs`",
			Safe:  false,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF174: `builtins.attrNames { a = ...; b = ...; }` on plain static attrset literal (<= 16 keys).
func (a *analyzer) checkStaticAttrNamesLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) > 16 {
		return
	}
	if len(as.Bindings) == 0 {
		a.emit("PERF174", app.Span,
			"`builtins.attrNames { }` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace `attrNames { }` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	keys := make([]string, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return
		}
		k := ab.Path[0].Static
		if seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lits := make([]string, len(keys))
	for i, k := range keys {
		lits[i] = escapeNixString(k)
	}
	repl := "[ " + strings.Join(lits, " ") + " ]"
	a.emit("PERF174", app.Span,
		fmt.Sprintf("`builtins.attrNames` on a plain %d-key attrset literal allocates an attrset just to extract its known keys.", len(keys)),
		fmt.Sprintf("Replace with literal `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.attrNames` on plain attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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

// PERF184: `lib.filterAttrs (k: _: pred) s == { }` / `!= { }` -> `!(builtins.any (k: pred) (builtins.attrNames s))`
// and `lib.filterAttrs (_: v: pred) s == { }` / `!= { }` -> `!(builtins.any (v: pred) (builtins.attrValues s))`.
func (a *analyzer) checkFilterAttrsEmptyCheck(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	if b.Left == nil || b.Right == nil || a.hasOverlappingFix(b.Span) {
		return false
	}
	var faExpr nixparse.Expr
	switch {
	case isEmptyAttrSet(b.Right):
		faExpr = b.Left
	case isEmptyAttrSet(b.Left):
		faExpr = b.Right
	default:
		return false
	}
	faFn, faArgs, ok := matchCall(faExpr, "filterAttrs")
	if !ok || len(faArgs) != 2 {
		return false
	}
	if faFn == "filterAttrs" && a.withDepth == 0 {
		return false
	}
	kParam, vParam, body, ok := extractTwoArgLambda(faArgs[0])
	if !ok || kParam == vParam {
		return false
	}
	if isIdentNamed(body, "true") || isIdentNamed(body, "false") {
		return false
	}
	usesK := kParam != "_" && usesIdent(body, kParam)
	usesV := vParam != "_" && usesIdent(body, vParam)
	if usesK && usesV {
		return false
	}
	bodySrc := strings.TrimSpace(a.file.Slice(body.GetSpan()))
	setArg := formatAsArg(a.file, faArgs[1])
	var anyExpr string
	if !usesV && kParam != "_" {
		anyExpr = fmt.Sprintf("builtins.any (%s: %s) (builtins.attrNames %s)", kParam, bodySrc, setArg)
	} else if !usesK && vParam != "_" {
		anyExpr = fmt.Sprintf("builtins.any (%s: %s) (builtins.attrValues %s)", vParam, bodySrc, setArg)
	} else {
		return false
	}
	var repl string
	if b.Op == nixparse.TokEq {
		repl = a.maybeWrapCompound("!("+anyExpr+")", true)
	} else {
		repl = a.maybeWrapExpr(anyExpr)
	}
	opStr := "=="
	if b.Op == nixparse.TokNeq {
		opStr = "!="
	}
	a.emit("PERF184", b.Span,
		fmt.Sprintf("`%s ... s %s { }` builds an entire filtered attrset in pure Nix just to test emptiness.", faFn, opStr),
		fmt.Sprintf("Short-circuit with `%s`.", repl),
		&Fix{
			Title: "Replace `filterAttrs ... == { }` with short-circuiting `builtins.any`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}

// PERF185: `attrByPath` / `hasAttrByPath` / `getAttrFromPath` / `setAttrByPath` with a non-empty
// literal list containing at least one dynamic segment (e.g. `[ k ]` or `[ k "sub" ]`).
func (a *analyzer) checkDynamicAttrPathHelper(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	short := isStaticAttrPathFn(fnName)
	if short == "" || a.hasOverlappingFix(app.Span) {
		return
	}
	if fnName == short && a.withDepth == 0 {
		return
	}
	var expectedArgs int
	switch short {
	case "attrByPath":
		expectedArgs = 3
	case "hasAttrByPath", "getAttrFromPath", "setAttrByPath":
		expectedArgs = 2
	default:
		return
	}
	if len(args) != expectedArgs {
		return
	}
	lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	// Must contain at least one dynamic segment (all-static lists are handled by PERF045).
	hasDynamic := false
	segs := make([]string, len(lst.Elems))
	for i, el := range lst.Elems {
		if el == nil {
			return
		}
		unwrapped := nixparse.UnwrapParen(el)
		// Avoid rewriting if a segment is a literal `null` (differs in `{ ${null} = v; }`).
		if isIdentNamed(unwrapped, "null") {
			return
		}
		if st, ok := unwrapped.(*nixparse.StringExpr); ok {
			if s, static := st.StaticString(); static && !st.Indented && !strings.ContainsRune(s, '\\') {
				segs[i] = formatStaticAttrPath([]string{s})
				continue
			}
		}
		hasDynamic = true
		segs[i] = "${" + strings.TrimSpace(a.file.Slice(unwrapped.GetSpan())) + "}"
	}
	if !hasDynamic {
		return
	}
	pathStr := strings.Join(segs, ".")
	switch short {
	case "attrByPath":
		targetStr := formatAsSelectTarget(a.file, args[2])
		defStr := formatAsOrDefault(a.file, args[1])
		repl := a.maybeWrapCompound(fmt.Sprintf("%s.%s or %s", targetStr, pathStr, defStr), true)
		a.emit("PERF185", app.Span,
			"`attrByPath` with a literal path list runs recursive pure-Nix traversal instead of native dynamic attribute selection.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace literal-list `attrByPath` with native `.` / `or` selection",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "hasAttrByPath":
		targetStr := formatAsSelectTarget(a.file, args[1])
		repl := a.maybeWrapCompound(fmt.Sprintf("%s ? %s", targetStr, pathStr), true)
		a.emit("PERF185", app.Span,
			"`hasAttrByPath` with a literal path list runs recursive pure-Nix traversal instead of native `?` operator.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace literal-list `hasAttrByPath` with native `?` operator",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "getAttrFromPath":
		targetStr := formatAsSelectTarget(a.file, args[1])
		repl := fmt.Sprintf("%s.%s", targetStr, pathStr)
		a.emit("PERF185", app.Span,
			"`getAttrFromPath` with a literal path list runs recursive pure-Nix traversal instead of native `.` selection.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace literal-list `getAttrFromPath` with native `.` selection",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "setAttrByPath":
		valStr := strings.TrimSpace(a.file.Slice(args[1].GetSpan()))
		repl := fmt.Sprintf("{ %s = %s; }", pathStr, valStr)
		a.emit("PERF185", app.Span,
			"`setAttrByPath` with a literal path list builds nested attrsets recursively in pure Nix instead of an attrset literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace literal-list `setAttrByPath` with native nested attrset literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF186: `builtins.filter (k: builtins.hasAttr k o | o ? ${k} | builtins.elem k (builtins.attrNames o)) (builtins.attrNames s)`
// -> `builtins.attrNames (builtins.intersectAttrs s o)`.
func (a *analyzer) checkFilterAttrNamesOverIntersect(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	_, sArgs, ok := matchCall(listArg, "attrNames")
	if !ok || len(sArgs) != 1 {
		return false
	}
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.Param == "" || lam.Param == "_" || lam.Formals != nil {
		return false
	}
	kParam := lam.Param
	body := nixparse.UnwrapParen(lam.Body)
	var otherExpr nixparse.Expr
	if _, haArgs, ok := matchCall(body, "hasAttr"); ok && len(haArgs) == 2 && isIdentNamed(haArgs[0], kParam) {
		otherExpr = haArgs[1]
	} else if ha, ok := body.(*nixparse.HasAttrExpr); ok && len(ha.Path) == 1 && ha.Path[0].Dynamic != nil && isIdentNamed(ha.Path[0].Dynamic, kParam) {
		otherExpr = ha.Target
	} else if _, elArgs, ok := matchCall(body, "elem"); ok && len(elArgs) == 2 && isIdentNamed(elArgs[0], kParam) {
		if _, oAnArgs, ok := matchCall(elArgs[1], "attrNames"); ok && len(oAnArgs) == 1 {
			otherExpr = oAnArgs[0]
		}
	}
	if otherExpr == nil || usesIdent(otherExpr, kParam) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.attrNames (builtins.intersectAttrs %s %s)",
		formatAsArg(a.file, sArgs[0]), formatAsArg(a.file, otherExpr)))
	a.emit("PERF186", app.Span,
		"`filter (k: ...) (attrNames s)` filtering keys against another attrset runs N Nix closures instead of native C++ `builtins.intersectAttrs`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-intersection `filter` over `attrNames` with `builtins.attrNames (builtins.intersectAttrs ...)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF195: `lib.matchAttrs { k1 = v1; ... } s` with 1..6 shallow constant non-attrset bindings
// and a pure atom/select target `s` -> `s ? k1 && s.k1 == v1 && ...`.
func (a *analyzer) checkMatchAttrsShallowLiteral(app *nixparse.AppExpr, fnName string, patArg, targetArg nixparse.Expr) {
	if fnName == "matchAttrs" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) || !isPureAtomOrSimpleSelect(targetArg) {
		return
	}
	as, ok := nixparse.UnwrapParen(patArg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || len(as.Bindings) == 0 || len(as.Bindings) > 6 {
		return
	}
	targetSel := formatAsSelectTarget(a.file, targetArg)
	clauses := make([]string, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" || ab.Value == nil {
			return
		}
		key := ab.Path[0].Static
		if seen[key] {
			return
		}
		seen[key] = true
		if !isCheapConstValue(ab.Value) {
			return
		}
		seg := formatStaticAttrPath([]string{key})
		valSrc := formatAsEqOperand(a.file, ab.Value)
		clauses = append(clauses, fmt.Sprintf("%s ? %s && %s.%s == %s", targetSel, seg, targetSel, seg, valSrc))
	}
	repl := a.maybeWrapCompound(strings.Join(clauses, " && "), true)
	a.emit("PERF195", app.Span,
		fmt.Sprintf("`%s` on a shallow literal pattern runs pure-Nix `attrNames` + `all` recursion instead of native `?` and `==` checks.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace shallow `lib.matchAttrs` literal with native `?` / `==` checks",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF207: Static `lib.showAttrPath [ "a" "b" "c" ]` -> `"a.b.c"`.
func (a *analyzer) checkStaticShowAttrPath(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) {
	if fnName == "showAttrPath" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 16 {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF207", app.Span,
			fmt.Sprintf("`%s [ ]` invokes pure-Nix path formatting for an empty attribute path.", fnName),
			`Replace with `+"`\"\"`"+`.`,
			&Fix{
				Title: "Fold empty `lib.showAttrPath [ ]` to `\"\"`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
		return
	}
	parts := make([]string, len(lst.Elems))
	for i, el := range lst.Elems {
		s, ok := staticDoubleQuotedString(el)
		if !ok {
			return
		}
		// Match `lib.strings.escapeNixIdentifier`: unquoted if valid non-keyword Nix ident, else Nix-quoted string.
		parts[i] = formatStaticAttrPath([]string{s})
	}
	repl := escapeNixString(strings.Join(parts, "."))
	a.emit("PERF207", app.Span,
		fmt.Sprintf("`%s` on a constant string list runs pure-Nix identifier escaping and joining at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.showAttrPath` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF061: `lib.mergeAttrsList [ a b ]` / `[ a b c ]` -> `a // b` / `a // b // c`.
func (a *analyzer) checkMergeAttrsListSmall(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 1 || len(lst.Elems) > 3 {
		return
	}
	var repl string
	if len(lst.Elems) == 1 {
		repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(lst.Elems[0].GetSpan())))
	} else {
		parts := make([]string, len(lst.Elems))
		for i, el := range lst.Elems {
			parts[i] = formatAsUpdateOperand(a.file, el)
		}
		repl = a.maybeWrapCompound(strings.Join(parts, " // "), true)
	}
	a.emit("PERF061", app.Span,
		fmt.Sprintf("`mergeAttrsList` on a %d-element literal list adds pure-Nix divide-and-conquer overhead over native `//`.", len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace tiny literal `mergeAttrsList` with native `//`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF063: `any (k: elem k list) (attrNames s)` -> `builtins.any (k: builtins.isString k && builtins.hasAttr k s) list`.
func (a *analyzer) checkAnyElemOverAttrNames(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	_, anArgs, ok := matchCall(listArg, "attrNames")
	if !ok || len(anArgs) != 1 {
		return
	}
	setExpr := anArgs[0]
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	_, elemArgs, ok := matchCall(lam.Body, "elem")
	if !ok || len(elemArgs) != 2 {
		return
	}
	if !isIdentNamed(elemArgs[0], lam.Param) || usesIdent(elemArgs[1], lam.Param) {
		return
	}
	targetList := elemArgs[1]
	fv := freeVars(setExpr)
	p := freshParam(lam.Param, fv)
	var body string
	if isStringLiteralList(targetList) {
		body = fmt.Sprintf("builtins.hasAttr %s %s", p, formatAsArg(a.file, setExpr))
	} else {
		body = fmt.Sprintf("builtins.isString %s && builtins.hasAttr %s %s", p, p, formatAsArg(a.file, setExpr))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s) %s", p, body, formatAsArg(a.file, targetList)))
	a.emit("PERF063", app.Span,
		"`any (k: elem k list) (attrNames s)` allocates all keys and scans linearly in O(n * m) instead of O(m log n) `hasAttr`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `any (k: elem k list) (attrNames s)` with `builtins.any` + `builtins.hasAttr`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF216: `builtins.attrValues { b = 2; a = x; }` -> `[ x 2 ]` (sorted lexicographically by key).
func (a *analyzer) checkStaticAttrValuesLiteral(app *nixparse.AppExpr, fnName string, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	as, ok := nixparse.UnwrapParen(setArg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || len(as.Bindings) > 32 {
		return
	}
	type kv struct {
		key string
		val nixparse.Expr
	}
	items := make([]kv, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" || ab.Value == nil {
			return
		}
		k := ab.Path[0].Static
		if seen[k] {
			return
		}
		seen[k] = true
		items = append(items, kv{key: k, val: ab.Value})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	var repl string
	if len(items) == 0 {
		repl = "[ ]"
	} else {
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = formatAsArg(a.file, it.val)
		}
		repl = "[ " + strings.Join(parts, " ") + " ]"
	}
	a.emit("PERF216", app.Span,
		fmt.Sprintf("`%s` on a plain static attrset literal allocates an attrset just to extract its values into a list.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.attrValues` on plain attrset literal into list literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func staticAttrSetTopKeys(e nixparse.Expr) (map[string]bool, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec {
		return nil, false
	}
	keys := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return nil, false
		}
		keys[ab.Path[0].Static] = true
	}
	return keys, true
}

// PERF217: `{ a = 1; b = x; } ? a` and `builtins.hasAttr "a" { a = 1; b = x; }` -> `true` / `false`.
func (a *analyzer) checkStaticHasAttrOpLiteral(ha *nixparse.HasAttrExpr) {
	if a.hasOverlappingFix(ha.Span) || len(ha.Path) != 1 || ha.Path[0].IsDynamic || ha.Path[0].Static == "" {
		return
	}
	keys, ok := staticAttrSetTopKeys(ha.Target)
	if !ok {
		return
	}
	repl := "false"
	if keys[ha.Path[0].Static] {
		repl = "true"
	}
	a.emit("PERF217", ha.Span,
		fmt.Sprintf("Checking `? %s` on a plain static attrset literal allocates the attrset just to return `%s`.", ha.Path[0].Static, repl),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: "Fold `?` attribute test on static attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: ha.Span.Start, End: ha.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkStaticHasAttrCallLiteral(app *nixparse.AppExpr, fnName string, keyArg, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	key, ok := staticDoubleQuotedString(keyArg)
	if !ok {
		return
	}
	keys, ok := staticAttrSetTopKeys(setArg)
	if !ok {
		return
	}
	repl := "false"
	if keys[key] {
		repl = "true"
	}
	a.emit("PERF217", app.Span,
		fmt.Sprintf("`%s %q` on a plain static attrset literal allocates the attrset just to return `%s`.", fnName, key, repl),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.hasAttr` on static attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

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
	if isValidNixIdent(keyStr) {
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

// fuseFilterAttrsPredicates combines inner predicate q (runs first) and outer predicate p (runs second)
// into a single `(k: v: ...)` lambda preserving exact short-circuit order.
func fuseFilterAttrsPredicates(f *nixparse.File, outerPred, innerPred nixparse.Expr) (string, bool) {
	ok1, ov1, obody, outerIsLam := extractTwoArgLambda(outerPred)
	ik1, iv1, ibody, innerIsLam := extractTwoArgLambda(innerPred)

	var kParam, vParam, innerCond, outerCond string
	if innerIsLam && outerIsLam {
		// Same param names (ignoring "_") -> direct reuse!
		if (ik1 == ok1 || ik1 == "_" || ok1 == "_") && (iv1 == ov1 || iv1 == "_" || ov1 == "_") {
			kParam = ik1
			if kParam == "_" && ok1 != "_" {
				kParam = ok1
			}
			vParam = iv1
			if vParam == "_" && ov1 != "_" {
				vParam = ov1
			}
			// Guard: if one side had `_` and the other used a real name that collides with freeVars of the `_` side, bail to fresh.
			if (ik1 == "_" && kParam != "_" && freeVars(ibody)[kParam]) ||
				(ok1 == "_" && kParam != "_" && freeVars(obody)[kParam]) ||
				(iv1 == "_" && vParam != "_" && freeVars(ibody)[vParam]) ||
				(ov1 == "_" && vParam != "_" && freeVars(obody)[vParam]) {
				return fuseFilterAttrsFallback(f, outerPred, innerPred)
			}
			innerCond = strings.TrimSpace(f.Slice(ibody.GetSpan()))
			outerCond = strings.TrimSpace(f.Slice(obody.GetSpan()))
			return fmt.Sprintf("(%s: %s: (%s) && (%s))", kParam, vParam, innerCond, outerCond), true
		}
	}
	return fuseFilterAttrsFallback(f, outerPred, innerPred)
}

func fuseFilterAttrsFallback(f *nixparse.File, outerPred, innerPred nixparse.Expr) (string, bool) {
	used := freeVars(outerPred)
	for k := range freeVars(innerPred) {
		used[k] = true
	}
	k := freshParam("k", used)
	used[k] = true
	v := freshParam("v", used)
	return fmt.Sprintf("(%s: %s: (%s %s %s) && (%s %s %s))",
		k, v,
		formatAsArg(f, innerPred), k, v,
		formatAsArg(f, outerPred), k, v), true
}

// PERF067: `lib.filterAttrs p (lib.filterAttrs q s)` -> single fused `lib.filterAttrs`.
func (a *analyzer) checkFilterAttrsOfFilterAttrs(app *nixparse.AppExpr, fnName string, outerPred, setArg nixparse.Expr) bool {
	_, innerArgs, ok := matchCall(setArg, "filterAttrs")
	if !ok || len(innerArgs) != 2 {
		return false
	}
	fusedPred, ok := fuseFilterAttrsPredicates(a.file, outerPred, innerArgs[0])
	if !ok {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%s %s %s", fnName, fusedPred, formatAsArg(a.file, innerArgs[1])))
	a.emit("PERF067", app.Span,
		"Nested `filterAttrs` allocates two intermediate attrsets and runs `listToAttrs` twice in pure Nix.",
		fmt.Sprintf("Fuse into a single pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested `filterAttrs` into a single `filterAttrs` pass",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF096: Chained literal attrset updates (`base // { a = 1; } // { b = 2; }` or `{ a = 1; } // { b = 2; }`)
// with provably disjoint single-segment static keys.
func (a *analyzer) checkChainedLiteralAttrsetUpdate(b *nixparse.BinaryExpr) bool {
	// Only inspect outermost `//` chain so we emit once for `base // { a = 1; } // { b = 2; } // { c = 3; }`.
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pBin.Op == nixparse.TokUpdate {
		return false
	}
	// Flatten left-associative `//` operands.
	var operands []nixparse.Expr
	var flatten func(e nixparse.Expr)
	flatten = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		u := nixparse.UnwrapParen(e)
		if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokUpdate {
			flatten(bin.Left)
			flatten(bin.Right)
			return
		}
		operands = append(operands, e)
	}
	flatten(b)
	if len(operands) < 2 {
		return false
	}

	// Find any contiguous run of >= 2 plain non-recursive attrset literals with disjoint single-segment static keys.
	// Rebuild the full chain merging every such contiguous run.
	mergedAny := false
	var outParts []string
	i := 0
	for i < len(operands) {
		if as0, ok := isPlainDisjointStaticAttrSet(operands[i]); ok {
			j := i + 1
			seenKeys := make(map[string]bool)
			var bindings []string
			for _, bd := range as0.Bindings {
				ab := bd.(*nixparse.AttrBinding)
				seenKeys[ab.Path[0].Static] = true
				bindings = append(bindings, strings.TrimSpace(a.file.Slice(ab.Span)))
			}
			for j < len(operands) {
				asNext, ok := isPlainDisjointStaticAttrSet(operands[j])
				if !ok {
					break
				}
				conflict := false
				for _, bd := range asNext.Bindings {
					ab := bd.(*nixparse.AttrBinding)
					if seenKeys[ab.Path[0].Static] {
						conflict = true
						break
					}
				}
				if conflict {
					break
				}
				for _, bd := range asNext.Bindings {
					ab := bd.(*nixparse.AttrBinding)
					seenKeys[ab.Path[0].Static] = true
					bindings = append(bindings, strings.TrimSpace(a.file.Slice(ab.Span)))
				}
				j++
			}
			if j-i >= 2 {
				mergedAny = true
				outParts = append(outParts, "{ "+strings.Join(bindings, " ")+" }")
				i = j
				continue
			}
		}
		outParts = append(outParts, strings.TrimSpace(a.file.Slice(operands[i].GetSpan())))
		i++
	}
	if !mergedAny {
		return false
	}
	repl := strings.Join(outParts, " // ")
	a.emit("PERF096", b.Span,
		"Chained `//` updates of adjacent plain attrset literals allocate unnecessary intermediate attrsets and copy bindings repeatedly.",
		fmt.Sprintf("Combine adjacent disjoint attrset literals: `%s`.", repl),
		&Fix{
			Title: "Merge adjacent disjoint attrset literals in `//` chain",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}

// PERF097: Attrset traversals ignoring the value parameter (use `builtins.attrNames` directly).
func (a *analyzer) checkMapAttrsToListUnusedValue(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	// Skip if parent is `concatLists` or `lib.flatten` (handled by fused rules below / PERF023).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, cArgs, ok := matchCall(pApp, "concatLists"); ok && len(cArgs) == 1 && nixparse.UnwrapParen(cArgs[0]) == app {
			return
		}
		if _, fArgs, ok := matchCall(pApp, "flatten"); ok && len(fArgs) == 1 && nixparse.UnwrapParen(fArgs[0]) == app {
			return
		}
	}
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return
	}
	if !usesIdent(body, kParam) || usesIdent(body, vParam) {
		return
	}
	var repl string
	if isIdentNamed(body, kParam) {
		repl = a.maybeWrapExpr("builtins.attrNames " + formatAsArg(a.file, setArg))
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.attrNames %s)",
			kParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, setArg)))
	}
	a.emit("PERF097", app.Span,
		"`lib.mapAttrsToList` ignores the attribute value and allocates a throwaway intermediate attrset.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace unused-value `mapAttrsToList` with `builtins.map` over `builtins.attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkConcatListsMapAttrsToListUnusedValue(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) bool {
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return false
	}
	if !usesIdent(body, kParam) || usesIdent(body, vParam) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatMap (%s: %s) (builtins.attrNames %s)",
		kParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, setArg)))
	a.emit("PERF097", app.Span,
		"`concatLists (mapAttrsToList (k: _: ...) s)` ignores values and allocates both a throwaway attrset and an intermediate list.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fuse unused-value `concatLists (mapAttrsToList ...)` into `builtins.concatMap` over `builtins.attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

func (a *analyzer) checkFoldlAttrsUnusedValue(app *nixparse.AppExpr, stepFn, initExpr, setArg nixparse.Expr) {
	accParam, kParam, vParam, body, ok := extractThreeArgLambda(stepFn)
	if !ok || kParam == "_" || vParam == accParam || vParam == kParam {
		return
	}
	if !usesIdent(body, kParam) || usesIdent(body, vParam) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.foldl' (%s: %s: %s) %s (builtins.attrNames %s)",
		accParam, kParam, strings.TrimSpace(a.file.Slice(body.GetSpan())),
		formatAsArg(a.file, initExpr), formatAsArg(a.file, setArg)))
	a.emit("PERF097", app.Span,
		"`lib.foldlAttrs` ignores the attribute value and performs N unnecessary `set.${name}` lookups in pure Nix.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace unused-value `lib.foldlAttrs` with `builtins.foldl'` over `builtins.attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkConcatMapAttrsStringSepUnusedValue(app *nixparse.AppExpr, sepArg, fnArg, setArg nixparse.Expr) {
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return
	}
	if !usesIdent(body, kParam) || usesIdent(body, vParam) {
		return
	}
	var listExpr string
	if isIdentNamed(body, kParam) {
		listExpr = fmt.Sprintf("(builtins.attrNames %s)", formatAsArg(a.file, setArg))
	} else {
		listExpr = fmt.Sprintf("(builtins.map (%s: %s) (builtins.attrNames %s))",
			kParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, setArg))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatStringsSep %s %s", formatAsArg(a.file, sepArg), listExpr))
	a.emit("PERF097", app.Span,
		"`lib.concatMapAttrsStringSep` ignores the attribute value and allocates a throwaway intermediate attrset.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace unused-value `concatMapAttrsStringSep` with `builtins.concatStringsSep` over `builtins.attrNames`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF113: `lib.mapAttrs' (_: v: body) (lib.filterAttrs (_: v: pred) s)`
// -> `builtins.listToAttrs (builtins.map (v: body) (builtins.filter (v: pred) (builtins.attrValues s)))`
func (a *analyzer) checkMapAttrsPrimeOfFilterAttrs(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) bool {
	_, faArgs, ok := matchCall(setArg, "filterAttrs")
	if !ok || len(faArgs) != 2 {
		return false
	}
	mk, mv, mBody, ok1 := extractTwoArgLambda(fnArg)
	fk, fv, fBody, ok2 := extractTwoArgLambda(faArgs[0])
	if !ok1 || !ok2 {
		return false
	}
	if usesIdent(mBody, mk) || usesIdent(fBody, fk) {
		return false
	}
	repl := a.maybeWrapExpr(fmt.Sprintf(
		"builtins.listToAttrs (builtins.map (%s: %s) (builtins.filter (%s: %s) (builtins.attrValues %s)))",
		mv, strings.TrimSpace(a.file.Slice(mBody.GetSpan())),
		fv, strings.TrimSpace(a.file.Slice(fBody.GetSpan())),
		formatAsArg(a.file, faArgs[1]),
	))
	a.emit("PERF113", app.Span,
		"`mapAttrs' (_: v: ...) (filterAttrs (_: v: ...) s)` allocates two throwaway intermediate attrsets even though keys are unused.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fuse `mapAttrs'` over `filterAttrs` into `listToAttrs`/`map`/`filter`/`attrValues`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF117: `lib.getAttrs [ "a" "b" ... ] s` -> `{ inherit (s) a b ...; }`.
func (a *analyzer) checkGetAttrsStaticList(app *nixparse.AppExpr, namesArg, setArg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(namesArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	seen := make(map[string]bool, len(lst.Elems))
	attrs := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		st, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok {
			return
		}
		val, ok := st.StaticString()
		if !ok || seen[val] {
			return
		}
		seen[val] = true
		attrs = append(attrs, formatNixAttrSegment(val))
	}
	setText := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(setArg).GetSpan()))
	repl := fmt.Sprintf("{ inherit (%s) %s; }", setText, strings.Join(attrs, " "))
	a.emit("PERF117", app.Span,
		"`lib.getAttrs` with a static literal list runs pure-Nix `genAttrs`/`listToAttrs` + dynamic lookups instead of native `inherit`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace static `lib.getAttrs` with `{ inherit (s) ...; }`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF118: `lib.foldAttrs` uses lazy pure-Nix `foldr` per key instead of `builtins.zipAttrsWith`.
func (a *analyzer) checkLibFoldAttrs(app *nixparse.AppExpr, opArg, nulArg, setsArg nixparse.Expr) {
	var fix *Fix
	sugg := "For strict reductions, replace with `builtins.zipAttrsWith (_: builtins.foldl' op nul) sets` (or `builtins.zipAttrsWith (_: builtins.concatLists) sets` for `++`)."
	if xParam, accParam, body, ok := extractTwoArgLambda(opArg); ok && xParam != accParam && xParam != "_" && accParam != "_" {
		if bn, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr); ok {
			if bn.Op == nixparse.TokConcat && isEmptyList(nulArg) &&
				isIdentNamed(bn.Left, xParam) && isIdentNamed(bn.Right, accParam) {
				repl := a.maybeWrapExpr("builtins.zipAttrsWith (_: builtins.concatLists) " + formatAsArg(a.file, setsArg))
				sugg = fmt.Sprintf("Replace with `%s`.", repl)
				fix = &Fix{
					Title: "Replace `lib.foldAttrs (x: acc: x ++ acc) []` with `builtins.zipAttrsWith (_: builtins.concatLists)`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			} else if (bn.Op == nixparse.TokPlus || bn.Op == nixparse.TokStar) &&
				((isIdentNamed(bn.Left, xParam) && isIdentNamed(bn.Right, accParam)) ||
					(isIdentNamed(bn.Left, accParam) && isIdentNamed(bn.Right, xParam))) {
				_, isInt := nixparse.UnwrapParen(nulArg).(*nixparse.IntLit)
				_, isFloat := nixparse.UnwrapParen(nulArg).(*nixparse.FloatLit)
				if bn.Op == nixparse.TokStar || isInt || isFloat {
					bop := "builtins.mul"
					if bn.Op == nixparse.TokPlus {
						bop = "builtins.add"
					}
					repl := a.maybeWrapExpr(fmt.Sprintf("builtins.zipAttrsWith (_: builtins.foldl' %s %s) %s",
						bop, formatAsArg(a.file, nulArg), formatAsArg(a.file, setsArg)))
					sugg = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: fmt.Sprintf("Replace `lib.foldAttrs` with `builtins.zipAttrsWith (_: builtins.foldl' %s ...)`", bop),
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
			}
		}
	}
	a.emit("PERF118", app.Span,
		"`lib.foldAttrs` folds each attribute's value list with lazy pure-Nix `lib.foldr`, allocating an O(k) thunk chain per key.",
		sugg,
		fix)
}

// isSingleDynKeyAttrset checks if e is `{ ${kName} = val; }` (non-rec, single binding).
func isSingleDynKeyAttrset(e nixparse.Expr, kName string) (nixparse.Expr, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) != 1 {
		return nil, false
	}
	ab, ok := as.Bindings[0].(*nixparse.AttrBinding)
	if !ok || len(ab.Path) != 1 || !ab.Path[0].IsDynamic || ab.Path[0].Dynamic == nil {
		return nil, false
	}
	if isIdentNamed(ab.Path[0].Dynamic, kName) {
		return ab.Value, true
	}
	return nil, false
}

// PERF125: `lib.concatMapAttrs` returning single `{ ${k} = expr; }` or
// `optionalAttrs`/`if cond then { ${k} = ...; } else {}` -> `builtins.mapAttrs` / `lib.filterAttrs`.
func (a *analyzer) checkConcatMapAttrsSingleKey(app *nixparse.AppExpr, fnName string, fnArg, setArg nixparse.Expr) {
	kParam, vParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || kParam == "_" || kParam == vParam {
		return
	}
	uBody := nixparse.UnwrapParen(body)

	// Case A: `concatMapAttrs (k: v: { ${k} = expr; }) s` -> `builtins.mapAttrs (k: v: expr) s`
	if valExpr, ok := isSingleDynKeyAttrset(uBody, kParam); ok {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
			kParam, vParam, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())), formatAsArg(a.file, setArg)))
		a.emit("PERF125", app.Span,
			"`lib.concatMapAttrs (k: v: { ${k} = ...; }) s` allocates a singleton attrset per key and merges them via `zipAttrsWith` instead of native `builtins.mapAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace single-key `concatMapAttrs` with `builtins.mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case B/C: `optionalAttrs cond { ${k} = val; }` or `if cond then { ${k} = val; } else { }`
	var condExpr, valExpr nixparse.Expr
	if _, oaArgs, ok := matchCall(uBody, "optionalAttrs"); ok && len(oaArgs) == 2 {
		if v, ok := isSingleDynKeyAttrset(oaArgs[1], kParam); ok {
			condExpr, valExpr = oaArgs[0], v
		}
	} else if ie, ok := uBody.(*nixparse.IfExpr); ok {
		if isEmptyAttrSet(ie.Else) {
			if v, ok := isSingleDynKeyAttrset(ie.Then, kParam); ok {
				condExpr, valExpr = ie.Cond, v
			}
		}
	}
	if condExpr == nil || valExpr == nil {
		return
	}

	libPfx, hasLib := a.libPrefixFor(fnName, "attrsets")
	filterFn := "lib.filterAttrs"
	if hasLib {
		filterFn = libPfx + "filterAttrs"
	}
	condSrc := strings.TrimSpace(a.file.Slice(condExpr.GetSpan()))
	setArgSrc := formatAsArg(a.file, setArg)

	if isIdentNamed(valExpr, vParam) {
		repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s: %s: %s) %s", filterFn, kParam, vParam, condSrc, setArgSrc))
		var fix *Fix
		if hasLib {
			fix = &Fix{
				Title: "Replace filtering `concatMapAttrs` with `lib.filterAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF125", app.Span,
			"`lib.concatMapAttrs` filtering via singleton `{ ${k} = v; }` allocates per-key attrsets and merges via `zipAttrsWith`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return
	}

	// Filter + map: `builtins.mapAttrs (k: v: valExpr) (lib.filterAttrs (k: v: cond) s)`
	valSrc := strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) (%s (%s: %s: %s) %s)",
		kParam, vParam, valSrc, filterFn, kParam, vParam, condSrc, setArgSrc))
	var fix *Fix
	if hasLib {
		fix = &Fix{
			Title: "Replace filter+map `concatMapAttrs` with `builtins.mapAttrs` over `lib.filterAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF125", app.Span,
		"`lib.concatMapAttrs` with conditional `{ ${k} = expr; }` allocates singleton attrsets and merges via `zipAttrsWith`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
}

// extractNameValueFromMapAttrsToList checks if fnArg is `k: v: { name = ...; value = ...; }` or `k: v: nameValuePair ... ...`.
func extractNameValueFromMapAttrsToList(fnArg nixparse.Expr) (kParam, vParam string, nameExpr, valExpr nixparse.Expr, isNVP bool, ok bool) {
	kParam, vParam, body, ok2 := extractTwoArgLambda(fnArg)
	if !ok2 || kParam == vParam {
		return "", "", nil, nil, false, false
	}
	uBody := nixparse.UnwrapParen(body)
	if _, nvpArgs, ok3 := matchCall(uBody, "nameValuePair"); ok3 && len(nvpArgs) == 2 {
		return kParam, vParam, nvpArgs[0], nvpArgs[1], true, true
	}
	if as, ok3 := uBody.(*nixparse.AttrSetExpr); ok3 && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
		var nExpr, vExpr nixparse.Expr
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
					if nb.Path[0].Static == "name" {
						nExpr = nb.Value
					} else if nb.Path[0].Static == "value" {
						vExpr = nb.Value
					}
				}
			case *nixparse.InheritBinding:
				if nb.From == nil {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic && seg.Static == "name" && kParam == "name" {
							nExpr = &nixparse.Ident{Span: seg.Span, Name: "name"}
						}
						if !seg.IsDynamic && seg.Static == "value" && vParam == "value" {
							vExpr = &nixparse.Ident{Span: seg.Span, Name: "value"}
						}
					}
				}
			}
		}
		if nExpr != nil && vExpr != nil {
			return kParam, vParam, nExpr, vExpr, false, true
		}
	}
	return "", "", nil, nil, false, false
}

// PERF129: `builtins.listToAttrs (lib.mapAttrsToList (k: v: ...) s)`.
//   - Same key (`name = k`): -> `builtins.mapAttrs (k: v: valExpr) s`
//   - Renamed key with `nameValuePair`: -> `builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (k: v: { name = nameExpr; value = valExpr; }) s))`
func (a *analyzer) checkListToAttrsOfMapAttrsToList(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, mArgs, ok := matchCall(arg, "mapAttrsToList")
	if !ok || len(mArgs) != 2 {
		return
	}
	kParam, vParam, nameExpr, valExpr, isNVP, ok := extractNameValueFromMapAttrsToList(mArgs[0])
	if !ok {
		return
	}
	setArg := mArgs[1]
	valSrc := strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))

	if kParam != "_" && isIdentNamed(nameExpr, kParam) {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s",
			kParam, vParam, valSrc, formatAsArg(a.file, setArg)))
		a.emit("PERF129", app.Span,
			"`listToAttrs (mapAttrsToList (k: v: { name = k; value = ...; }) s)` allocates an intermediate attrset, value list, and re-sorts keys via `listToAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace key-preserving `listToAttrs (mapAttrsToList ...)` with `builtins.mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	if isNVP {
		nameSrc := strings.TrimSpace(a.file.Slice(nameExpr.GetSpan()))
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.attrValues (builtins.mapAttrs (%s: %s: { name = %s; value = %s; }) %s))",
			kParam, vParam, nameSrc, valSrc, formatAsArg(a.file, setArg)))
		a.emit("PERF129", app.Span,
			"`listToAttrs (mapAttrsToList (k: v: lib.nameValuePair ...) s)` pays pure-Nix `mapAttrsToList` and curried `nameValuePair` closure overhead per key.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Inline `mapAttrsToList` and `nameValuePair` into `builtins.listToAttrs`/`attrValues`/`mapAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// isInjectiveKeyExpr returns true if `e` is an interpolated string with static prefix/suffix
// around `kParam` (e.g. `"nixos-${n}"` or `"${n}-dev"`), guaranteeing 1-to-1 key renaming.
func isInjectiveKeyExpr(e nixparse.Expr, kParam string) bool {
	se, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return false
	}
	sawParam := false
	for _, p := range se.Parts {
		if p.IsExpr {
			if isIdentNamed(p.Expr, kParam) && !sawParam {
				sawParam = true
			} else {
				return false
			}
		}
	}
	return sawParam
}

// PERF133: `lib.mapAttrs` / `lib.mapAttrs'` over `lib.genAttrs xs f` allocates two attrsets via `listToAttrs`.
func (a *analyzer) checkMapAttrsOfGenAttrs(app *nixparse.AppExpr, isPrime bool, outerFn, setArg nixparse.Expr) bool {
	_, gaArgs, ok := matchCall(setArg, "genAttrs")
	if !ok || len(gaArgs) != 2 {
		return false
	}
	xsArg, innerFn := gaArgs[0], gaArgs[1]
	xsArgSrc := formatAsArg(a.file, xsArg)

	if !isPrime {
		// `mapAttrs (k: v: gBody) (genAttrs xs innerFn)`
		kParam, vParam, gBody, ok := extractTwoArgLambda(outerFn)
		if !ok || kParam == vParam {
			a.emit("PERF133", app.Span,
				"`mapAttrs` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` and immediately copies it.",
				"Compute the final value in a single `builtins.listToAttrs (builtins.map (k: { name = k; value = ...; }) xs)` pass.",
				nil)
			return true
		}
		used := freeVars(gBody)
		for k := range freeVars(innerFn) {
			used[k] = true
		}
		kVar := kParam
		if kVar == "_" {
			kVar = freshParam("k", used)
		}
		valCompute := fmt.Sprintf("%s %s", formatAsArg(a.file, innerFn), kVar)
		if lam, ok := nixparse.UnwrapParen(innerFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
			if lam.Param == kVar {
				valCompute = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
			} else if !usesIdent(lam.Body, kVar) {
				valCompute = fmt.Sprintf("let %s = %s; in %s", lam.Param, kVar, strings.TrimSpace(a.file.Slice(lam.Body.GetSpan())))
			}
		}
		gBodySrc := strings.TrimSpace(a.file.Slice(gBody.GetSpan()))
		var valRHS string
		if !usesIdent(gBody, vParam) || vParam == "_" {
			valRHS = gBodySrc
		} else {
			valRHS = fmt.Sprintf("let %s = %s; in %s", vParam, valCompute, gBodySrc)
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.map (%s: { name = %s; value = %s; }) %s)",
			kVar, kVar, valRHS, xsArgSrc))
		a.emit("PERF133", app.Span,
			"`mapAttrs` over `lib.genAttrs` constructs an intermediate attrset via `listToAttrs` and immediately copies it.",
			fmt.Sprintf("Fuse into one pass: `%s`.", repl),
			&Fix{
				Title: "Fuse `mapAttrs` over `lib.genAttrs` into a single `listToAttrs`/`map` pass",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	// `mapAttrs' outerFn (genAttrs xs innerFn)`
	var kVar string
	var nameExpr, valExpr nixparse.Expr
	var vParam string
	// Form 1: curried 1-arg lambda `n: lib.nameValuePair "prefix-${n}"` (like Mic92_dotfiles!)
	if lam1, ok := nixparse.UnwrapParen(outerFn).(*nixparse.LambdaExpr); ok && !lam1.HasFormals && lam1.Param != "" {
		if _, nvpArgs, ok2 := matchCall(lam1.Body, "nameValuePair"); ok2 && len(nvpArgs) == 1 {
			kVar = lam1.Param
			nameExpr = nvpArgs[0]
		}
	}
	// Form 2: 2-arg lambda `k: v: nameValuePair kExpr vExpr` or `{ name = kExpr; value = vExpr; }`
	if nameExpr == nil {
		kp, vp, ne, ve, _, ok2 := extractNameValueFromMapAttrsToList(outerFn)
		if ok2 {
			kVar, vParam, nameExpr, valExpr = kp, vp, ne, ve
		}
	}

	if nameExpr != nil && kVar != "_" && isInjectiveKeyExpr(nameExpr, kVar) {
		valCompute := fmt.Sprintf("%s %s", formatAsArg(a.file, innerFn), kVar)
		if lam, ok := nixparse.UnwrapParen(innerFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
			if lam.Param == kVar {
				valCompute = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
			} else if !usesIdent(lam.Body, kVar) {
				valCompute = fmt.Sprintf("let %s = %s; in %s", lam.Param, kVar, strings.TrimSpace(a.file.Slice(lam.Body.GetSpan())))
			}
		}
		var valRHS string
		if valExpr == nil || (vParam != "" && isIdentNamed(valExpr, vParam)) {
			valRHS = valCompute
		} else if vParam == "_" || !usesIdent(valExpr, vParam) {
			valRHS = strings.TrimSpace(a.file.Slice(valExpr.GetSpan()))
		} else {
			valRHS = fmt.Sprintf("let %s = %s; in %s", vParam, valCompute, strings.TrimSpace(a.file.Slice(valExpr.GetSpan())))
		}
		nameSrc := strings.TrimSpace(a.file.Slice(nameExpr.GetSpan()))
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.listToAttrs (builtins.map (%s: { name = %s; value = %s; }) %s)",
			kVar, nameSrc, valRHS, xsArgSrc))
		a.emit("PERF133", app.Span,
			"`lib.mapAttrs'` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` only to extract keys and call `listToAttrs` a second time.",
			fmt.Sprintf("Fuse into one pass: `%s`.", repl),
			&Fix{
				Title: "Fuse `mapAttrs'` over `lib.genAttrs` into a single `listToAttrs`/`map` pass",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	a.emit("PERF133", app.Span,
		"`lib.mapAttrs'` over `lib.genAttrs` builds an intermediate attrset via `listToAttrs` only to extract keys and rebuild it a second time.",
		"Fuse into a single `builtins.listToAttrs (builtins.map ... xs)` pass.",
		nil)
	return true
}
