package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isStringLiteralList(e nixparse.Expr) bool {
	lst, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	if !ok {
		return false
	}
	for _, el := range lst.Elems {
		se, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok {
			return false
		}
		if _, static := se.StaticString(); !static {
			return false
		}
	}
	return true
}

func isStaticStringExpr(e nixparse.Expr) bool {
	se, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return false
	}
	_, static := se.StaticString()
	return static
}

func isNonStringLiteral(e nixparse.Expr) bool {
	switch x := nixparse.UnwrapParen(e).(type) {
	case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.PathExpr:
		return true
	case *nixparse.Ident:
		return x.Name == "null" || x.Name == "true" || x.Name == "false"
	}
	return false
}

// formatAsListElem formats expr safely as a single element inside `[ ... ]`.
// In Nix lists, whitespace separates elements, so applications and binary expressions must be parenthesized.
func formatAsListElem(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
		*nixparse.PathExpr, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.ParenExpr:
		return raw
	case *nixparse.SelectExpr:
		if x.Default == nil {
			return raw
		}
		return "(" + raw + ")"
	default:
		return "(" + raw + ")"
	}
}

func freshParam(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s%d", base, i)
		if !used[cand] {
			return cand
		}
	}
}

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
				formatAsArg(a.file, setArg), formatAsListElem(a.file, keyExpr)))
			var fix *Fix
			// Auto-fix is provably safe when keyExpr is a static string literal (never null/non-string).
			if isStaticStringExpr(keyExpr) {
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
				if !isStaticStringExpr(ke) {
					allStatic = false
				}
				elems[i] = formatAsListElem(a.file, ke)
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
			a.emit("PERF031", app.Span,
				"`filterAttrs` excluding keys from another attrset rebuilds in pure Nix instead of native `builtins.removeAttrs`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `filterAttrs` set-difference with `builtins.removeAttrs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
	}

	// PERF032 Case 1: `other ? ${k}` or `hasAttr k other` -> `builtins.intersectAttrs other s`
	if other, ok := matchHasAttrKey(body, keyParam); ok {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.intersectAttrs %s %s",
			formatAsArg(a.file, other), formatAsArg(a.file, setArg)))
		a.emit("PERF032", app.Span,
			"`filterAttrs` selecting keys present in another attrset runs in pure Nix instead of native `builtins.intersectAttrs`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `filterAttrs` key intersection with `builtins.intersectAttrs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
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
			s, ok := staticStringOf(ke)
			if !ok {
				allStaticUnique = false
				break
			}
			if !seen[s] {
				seen[s] = true
				bindings = append(bindings, fmt.Sprintf("%s = null;", formatAttrBindingKey(s)))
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

func applyRelativeEdits(src string, edits []TextEdit) string {
	// Edits are disjoint and in AST order; sort descending by Start to splice safely.
	for i := 0; i < len(edits); i++ {
		for j := i + 1; j < len(edits); j++ {
			if edits[j].Start > edits[i].Start {
				edits[i], edits[j] = edits[j], edits[i]
			}
		}
	}
	out := src
	for _, ed := range edits {
		if ed.Start >= 0 && ed.End <= len(out) && ed.Start <= ed.End {
			out = out[:ed.Start] + ed.Replacement + out[ed.End:]
		}
	}
	return out
}

// PERF036 & PERF037: `any`/`all` patterns.
func (a *analyzer) checkAnyAllPatterns(app *nixparse.AppExpr, fnShort string, predArg, listArg nixparse.Expr) {
	// PERF036: `any (x: x == target) xs` -> `builtins.elem target xs`, `all (x: x != target) xs` -> `!(builtins.elem target xs)`
	if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
		if b, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.BinaryExpr); ok {
			var target nixparse.Expr
			if isIdentNamed(b.Left, lam.Param) && !usesIdent(b.Right, lam.Param) {
				target = b.Right
			} else if isIdentNamed(b.Right, lam.Param) && !usesIdent(b.Left, lam.Param) {
				target = b.Left
			}
			if target != nil {
				if fnShort == "any" && b.Op == nixparse.TokEq {
					// Fuse directly to `builtins.hasAttr target s` when listArg is `attrNames s`!
					if _, anArgs, ok := matchCall(listArg, "attrNames"); ok && len(anArgs) == 1 {
						repl := a.maybeWrapExpr(fmt.Sprintf("builtins.hasAttr %s %s",
							formatAsArg(a.file, target), formatAsArg(a.file, anArgs[0])))
						a.emit("PERF036", app.Span,
							"`any (k: k == target) (attrNames s)` allocates all keys and scans linearly instead of O(log n) `builtins.hasAttr`.",
							fmt.Sprintf("Replace with `%s`.", repl),
							&Fix{
								Title: "Replace `any (k: k == target) (attrNames s)` with `builtins.hasAttr`",
								Safe:  true,
								Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
							})
						return
					}
					repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elem %s %s",
						formatAsArg(a.file, target), formatAsArg(a.file, listArg)))
					a.emit("PERF036", app.Span,
						"`any (x: x == target)` invokes a Nix lambda on every element instead of native C++ `builtins.elem`.",
						fmt.Sprintf("Replace with `%s`.", repl),
						&Fix{
							Title: "Replace `any (x: x == target)` with `builtins.elem`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						})
					return
				}
				if fnShort == "all" && b.Op == nixparse.TokNeq {
					if _, anArgs, ok := matchCall(listArg, "attrNames"); ok && len(anArgs) == 1 {
						repl := fmt.Sprintf("!(builtins.hasAttr %s %s)",
							formatAsArg(a.file, target), formatAsArg(a.file, anArgs[0]))
						a.emit("PERF036", app.Span,
							"`all (k: k != target) (attrNames s)` allocates all keys and scans linearly instead of O(log n) `builtins.hasAttr`.",
							fmt.Sprintf("Replace with `%s`.", repl),
							&Fix{
								Title: "Replace `all (k: k != target) (attrNames s)` with `!(builtins.hasAttr ...)`",
								Safe:  true,
								Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
							})
						return
					}
					repl := fmt.Sprintf("!(builtins.elem %s %s)",
						formatAsArg(a.file, target), formatAsArg(a.file, listArg))
					a.emit("PERF036", app.Span,
						"`all (x: x != target)` invokes a Nix lambda on every element instead of negated C++ `builtins.elem`.",
						fmt.Sprintf("Replace with `%s`.", repl),
						&Fix{
							Title: "Replace `all (x: x != target)` with `!(builtins.elem ...)`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						})
					return
				}
			}
		}
	}

	// PERF037: `any pred (map f xs)` / `all pred (map f xs)`
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mapFn, innerList := mapArgs[0], mapArgs[1]
	// Case A: `any (x: x) (map f xs)` or `any id (map f xs)` -> `builtins.any f xs`
	isIdentity := false
	if lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		if isIdentNamed(lam.Body, lam.Param) {
			isIdentity = true
		}
	} else if p, ok := nixparse.StaticCallPath(predArg); ok && (p == "id" || p == "lib.id") {
		isIdentity = true
	}
	if isIdentity {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s %s %s",
			fnShort, formatAsArg(a.file, mapFn), formatAsArg(a.file, innerList)))
		a.emit("PERF037", app.Span,
			fmt.Sprintf("`%s (x: x) (map f xs)` allocates an intermediate boolean list before scanning.", fnShort),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Fuse `%s (x: x) (map ...)` into `builtins.%s`", fnShort, fnShort),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	// Case B: `any pred (map (x: body) xs)` where pred is a static callable path
	if _, ok := nixparse.StaticCallPath(predArg); ok {
		if lam, ok := nixparse.UnwrapParen(mapFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && !usesIdent(predArg, lam.Param) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s (%s: %s %s) %s",
				fnShort, lam.Param, formatAsArg(a.file, predArg), formatAsArg(a.file, lam.Body), formatAsArg(a.file, innerList)))
			a.emit("PERF037", app.Span,
				fmt.Sprintf("`%s pred (map ...)` allocates an entire mapped list instead of fusing into short-circuiting `builtins.%s`.", fnShort, fnShort),
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Fuse `%s` over `map`", fnShort),
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

// PERF037: `elem target (map f xs)` -> `builtins.any (x: f x == target) xs`
func (a *analyzer) checkElemOfMap(app *nixparse.AppExpr, targetArg, listArg nixparse.Expr) {
	_, mapArgs, ok := matchCall(listArg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	mapFn, innerList := mapArgs[0], mapArgs[1]
	// Avoid overlapping with PERF029 (`map (k: s.${k}) (attrNames s)`)
	if _, anArgs, ok := matchCall(innerList, "attrNames"); ok && len(anArgs) == 1 {
		return
	}
	var repl string
	var fix *Fix
	if lam, ok := nixparse.UnwrapParen(mapFn).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" {
		if !usesIdent(targetArg, lam.Param) {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s == %s) %s",
				lam.Param, formatAsEqOperand(a.file, lam.Body), formatAsEqOperand(a.file, targetArg), formatAsArg(a.file, innerList)))
			fix = &Fix{
				Title: "Fuse `elem target (map ...)` into `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	} else if _, ok := nixparse.StaticCallPath(mapFn); ok {
		fv := freeVars(targetArg)
		for k := range freeVars(mapFn) {
			fv[k] = true
		}
		p := freshParam("x", fv)
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s %s == %s) %s",
			p, formatAsArg(a.file, mapFn), p, formatAsEqOperand(a.file, targetArg), formatAsArg(a.file, innerList)))
		fix = &Fix{
			Title: "Fuse `elem target (map ...)` into `builtins.any`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	}
	if repl == "" {
		return
	}
	a.emit("PERF037", app.Span,
		"`elem target (map f xs)` allocates an entire mapped list before scanning.",
		fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
		fix)
}

// PERF038: long chained list concat `a ++ b ++ c ++ d ++ e ++ f ++ g` (6+ `++` ops).
func (a *analyzer) checkChainedListConcat(b *nixparse.BinaryExpr) bool {
	// Only inspect outermost `++` node of a chain.
	if p, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && p.Op == nixparse.TokConcat {
		return false
	}
	var parts []nixparse.Expr
	var collect func(e nixparse.Expr)
	collect = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		if bb, ok := nixparse.UnwrapParen(e).(*nixparse.BinaryExpr); ok && bb.Op == nixparse.TokConcat {
			collect(bb.Left)
			collect(bb.Right)
			return
		}
		parts = append(parts, e)
	}
	collect(b)
	// 6+ `++` operators means >= 7 operands.
	if len(parts) < 7 {
		return false
	}
	elems := make([]string, len(parts))
	for i, p := range parts {
		elems[i] = formatAsListElem(a.file, p)
	}
	repl := a.maybeWrapExpr("builtins.concatLists [ " + strings.Join(elems, " ") + " ]")
	a.emit("PERF038", b.Span,
		fmt.Sprintf("Chained list concatenation (%d `++` ops) allocates and copies intermediate arrays repeatedly.", len(parts)-1),
		"Replace with `builtins.concatLists [ ... ]` to allocate the combined list once.",
		&Fix{
			Title: "Replace long `++` chain with `builtins.concatLists`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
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

// PERF040: `map f (range a b)` -> `builtins.genList`
func (a *analyzer) checkMapOfRange(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	_, rArgs, ok := matchCall(listArg, "range")
	if !ok || len(rArgs) != 2 {
		return
	}
	startExpr, endExpr := rArgs[0], rArgs[1]
	// Safe auto-fix for `map f (range 0 (n - 1))` where n is provably >= 0 (positive int lit or `length ...`)
	if isIntLitValue(startExpr, "0") {
		if sub, ok := nixparse.UnwrapParen(endExpr).(*nixparse.BinaryExpr); ok && sub.Op == nixparse.TokMinus && isIntLitValue(sub.Right, "1") {
			nExpr := sub.Left
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList %s %s",
				formatAsArg(a.file, fnArg), formatAsArg(a.file, nExpr)))
			var fix *Fix
			if _, isInt := nixparse.UnwrapParen(nExpr).(*nixparse.IntLit); isInt {
				fix = &Fix{
					Title: "Replace `map f (range 0 (n - 1))` with `builtins.genList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			} else if _, lArgs, ok := matchCall(nExpr, "length"); ok && len(lArgs) == 1 {
				fix = &Fix{
					Title: "Replace `map f (range 0 (length xs - 1))` with `builtins.genList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF040", app.Span,
				"`map f (range 0 (n - 1))` allocates an intermediate integer list before mapping.",
				fmt.Sprintf("Replace with `%s`.", repl),
				fix)
			return
		}
		// Also safe for `map f (range 0 K)` where K is a non-negative integer literal -> `builtins.genList f (K + 1)`
		if lit, ok := nixparse.UnwrapParen(endExpr).(*nixparse.IntLit); ok {
			var v int
			if _, err := fmt.Sscanf(lit.Raw, "%d", &v); err == nil && v >= 0 {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList %s %d", formatAsArg(a.file, fnArg), v+1))
				a.emit("PERF040", app.Span,
					"`map f (range 0 k)` allocates an intermediate integer list before mapping.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace `map f (range 0 k)` with `builtins.genList`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}
	a.emit("PERF040", app.Span,
		"`map f (range a b)` allocates an intermediate integer list via `genList` before mapping.",
		"Use `builtins.genList (i: f (a + i)) (b - a + 1)` (when `b >= a`) to allocate a single list.",
		nil)
}

// PERF041: `head (reverseList xs)` / `elemAt (reverseList xs) 0` -> `builtins.elemAt xs (builtins.length xs - 1)` or `lib.last xs`
func (a *analyzer) checkHeadOfReverseList(app *nixparse.AppExpr, arg nixparse.Expr, isElemAt bool) {
	_, revArgs, ok := matchCall(arg, "reverseList")
	if !ok || len(revArgs) != 1 {
		return
	}
	xsExpr := revArgs[0]
	var repl string
	if _, isSimple := nixparse.StaticCallPath(xsExpr); isSimple {
		repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s (builtins.length %s - 1)",
			formatAsArg(a.file, xsExpr), formatAsArg(a.file, xsExpr)))
	} else if a.inScope("lib") {
		repl = a.maybeWrapExpr("lib.last " + formatAsArg(a.file, xsExpr))
	} else {
		repl = a.maybeWrapExpr(fmt.Sprintf("let __xs = %s; in builtins.elemAt __xs (builtins.length __xs - 1)",
			a.file.Slice(xsExpr.GetSpan())))
	}
	form := "head (reverseList xs)"
	if isElemAt {
		form = "elemAt (reverseList xs) 0"
	}
	a.emit("PERF041", app.Span,
		fmt.Sprintf("`%s` allocates a full O(n) reversed list just to read the last element.", form),
		fmt.Sprintf("Replace with O(1) `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace `%s` with O(1) last-element lookup", form),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF042: `concatStrings (intersperse sep xs)` -> `builtins.concatStringsSep sep xs`
func (a *analyzer) checkConcatStringsIntersperse(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, iArgs, ok := matchCall(arg, "intersperse")
	if !ok || len(iArgs) != 2 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatStringsSep %s %s",
		formatAsArg(a.file, iArgs[0]), formatAsArg(a.file, iArgs[1])))
	a.emit("PERF042", app.Span,
		"`concatStrings (intersperse sep xs)` allocates a 2N-1 interleaved list in pure Nix.",
		fmt.Sprintf("Replace with native `%s`.", repl),
		&Fix{
			Title: "Replace `concatStrings (intersperse ...)` with `builtins.concatStringsSep`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF043: `filter p (filter q xs)` -> fused `builtins.filter (x: q x && p x) xs`
func (a *analyzer) checkFilterOfFilter(app *nixparse.AppExpr, outerPred, listArg nixparse.Expr) {
	// Skip inner `filter` when parent is an outer `filter` (outermost fuses the chain).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "filter"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	// Skip when directly compared to [] (handled by PERF006).
	if pBin, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		if (pBin.Op == nixparse.TokEq || pBin.Op == nixparse.TokNeq) &&
			(isEmptyList(pBin.Left) || isEmptyList(pBin.Right)) {
			return
		}
	}
	_, innerArgs, ok := matchCall(listArg, "filter")
	if !ok || len(innerArgs) != 2 {
		return
	}
	innerPred, xsExpr := innerArgs[0], innerArgs[1]
	fv := freeVars(outerPred)
	for k := range freeVars(innerPred) {
		fv[k] = true
	}
	p := freshParam("x", fv)

	applyPred := func(pred nixparse.Expr) string {
		if lam, ok := nixparse.UnwrapParen(pred).(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param == p {
			return "(" + a.file.Slice(lam.Body.GetSpan()) + ")"
		}
		return fmt.Sprintf("(%s %s)", formatAsArg(a.file, pred), p)
	}

	// If both are lambdas sharing the exact same parameter name, reuse it for cleaner output.
	l1, ok1 := nixparse.UnwrapParen(innerPred).(*nixparse.LambdaExpr)
	l2, ok2 := nixparse.UnwrapParen(outerPred).(*nixparse.LambdaExpr)
	var condStr string
	if ok1 && ok2 && !l1.HasFormals && !l2.HasFormals && l1.Param != "" && l1.Param == l2.Param {
		p = l1.Param
		condStr = fmt.Sprintf("(%s) && (%s)", a.file.Slice(l1.Body.GetSpan()), a.file.Slice(l2.Body.GetSpan()))
	} else {
		condStr = fmt.Sprintf("%s && %s", applyPred(innerPred), applyPred(outerPred))
	}

	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s", p, condStr, formatAsArg(a.file, xsExpr)))
	a.emit("PERF043", app.Span,
		"Nested `filter p (filter q xs)` allocates an intermediate filtered list.",
		fmt.Sprintf("Fuse into single-pass `%s`.", repl),
		&Fix{
			Title: "Fuse nested `filter` calls into a single `builtins.filter`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF044: `lib.filesystem.listFilesRecursive ./.`
func (a *analyzer) checkRootListFilesRecursive(app *nixparse.AppExpr, arg nixparse.Expr) {
	if p, ok := nixparse.UnwrapParen(arg).(*nixparse.PathExpr); ok {
		if lit, static := p.StaticPath(); static && isRootOrParentPath(lit) {
			a.emit("PERF044", app.Span,
				fmt.Sprintf("`listFilesRecursive %s` recursively walks the entire root/parent directory tree during evaluation.", lit),
				"Scope `listFilesRecursive` to a specific subdirectory (e.g. `./modules`) or use `lib.fileset`.",
				nil)
		}
	}
}
