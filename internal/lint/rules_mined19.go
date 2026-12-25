package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// findSingleSafeIdentUse locates the unique non-shadowed Ident occurrence of `name` in `root`,
// verifying it is not inside an `inherit` binding, `with` body, or shadowed by any binding that
// would capture any variable in `captureCheck`.
// Returns (occ, count, safe). count == 0 && safe means `name` is unused; count == 1 && safe means
// replacing `occ.Span` with `expr` is capture-free and evaluates at most once.
func findSingleSafeIdentUse(root nixparse.Expr, name string, captureCheck map[string]bool) (*nixparse.Ident, int, bool) {
	if name == "" || name == "_" {
		return nil, 0, true
	}
	var found *nixparse.Ident
	count := 0
	safe := true

	var walk func(e nixparse.Expr, shadowed map[string]bool, inWith bool)
	walk = func(e nixparse.Expr, shadowed map[string]bool, inWith bool) {
		if e == nil || !safe {
			return
		}
		switch n := e.(type) {
		case *nixparse.Ident:
			if n.Name == name && !shadowed[name] {
				if inWith {
					safe = false
					return
				}
				for fv := range captureCheck {
					if shadowed[fv] {
						safe = false
						return
					}
				}
				count++
				if count > 1 {
					safe = false
					return
				}
				found = n
			}
		case *nixparse.ParenExpr:
			walk(n.Expr, shadowed, inWith)
		case *nixparse.UnaryExpr:
			walk(n.Expr, shadowed, inWith)
		case *nixparse.BinaryExpr:
			walk(n.Left, shadowed, inWith)
			walk(n.Right, shadowed, inWith)
		case *nixparse.AppExpr:
			walk(n.Fn, shadowed, inWith)
			walk(n.Arg, shadowed, inWith)
		case *nixparse.IfExpr:
			walk(n.Cond, shadowed, inWith)
			walk(n.Then, shadowed, inWith)
			walk(n.Else, shadowed, inWith)
		case *nixparse.AssertExpr:
			walk(n.Cond, shadowed, inWith)
			walk(n.Body, shadowed, inWith)
		case *nixparse.SelectExpr:
			walk(n.Target, shadowed, inWith)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, inWith)
				}
			}
			walk(n.Default, shadowed, inWith)
		case *nixparse.HasAttrExpr:
			walk(n.Target, shadowed, inWith)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, shadowed, inWith)
				}
			}
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, shadowed, inWith)
			}
		case *nixparse.StringExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, inWith)
				}
			}
		case *nixparse.PathExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					walk(part.Expr, shadowed, inWith)
				}
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, shadowed, inWith)
			walk(n.Body, shadowed, true)
		case *nixparse.LambdaExpr:
			next := copyShadowMap(shadowed)
			if n.Param != "" {
				next[n.Param] = true
			}
			for _, fm := range n.Formals {
				next[fm.Name] = true
			}
			for _, fm := range n.Formals {
				if fm.Default != nil {
					walk(fm.Default, next, inWith)
				}
			}
			walk(n.Body, next, inWith)
		case *nixparse.LetExpr:
			next := copyShadowMap(shadowed)
			addBindingNames(n.Bindings, next)
			walkBindings(n.Bindings, next, inWith, walk, &safe, name, shadowed)
			walk(n.Body, next, inWith)
		case *nixparse.AttrSetExpr:
			next := shadowed
			if n.Rec || n.Legacy {
				next = copyShadowMap(shadowed)
				addBindingNames(n.Bindings, next)
			}
			walkBindings(n.Bindings, next, inWith, walk, &safe, name, shadowed)
		}
	}
	walk(root, map[string]bool{}, false)
	return found, count, safe
}

func copyShadowMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+4)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func walkBindings(bindings []nixparse.Binding, valShadow map[string]bool, inWith bool, walk func(nixparse.Expr, map[string]bool, bool), safe *bool, target string, outerShadow map[string]bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, valShadow, inWith)
				}
			}
			walk(nb.Value, valShadow, inWith)
		case *nixparse.InheritBinding:
			if nb.From != nil {
				walk(nb.From, valShadow, inWith)
				for _, seg := range nb.Attrs {
					if seg.IsDynamic {
						walk(seg.Dynamic, valShadow, inWith)
					}
				}
			} else {
				// Bare `inherit y;` references `y` in outer scope — cannot be text-substituted cleanly.
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && seg.Static == target && !outerShadow[target] {
						*safe = false
						return
					}
					if seg.IsDynamic {
						walk(seg.Dynamic, valShadow, inWith)
					}
				}
			}
		}
	}
}

func spliceExprText(file *nixparse.File, root nixparse.Expr, occ *nixparse.Ident, repl string) string {
	sp := root.GetSpan()
	if occ == nil {
		return strings.TrimSpace(file.Slice(sp))
	}
	before := string(file.Src[sp.Start:occ.Span.Start])
	after := string(file.Src[occ.Span.End:sp.End])
	return strings.TrimSpace(before + repl + after)
}

// PERF169: Chained `(pkg.overrideAttrs ...).overrideAttrs ...` or `(pkg.override ...).override ...`.
func (a *analyzer) checkChainedPackageOverride(app *nixparse.AppExpr, sel *nixparse.SelectExpr, method string) {
	// Only report on the outermost call in a chain.
	if pSel, ok := a.enclosingNonParenParent().(*nixparse.SelectExpr); ok && len(pSel.Path) == 1 && !pSel.Path[0].IsDynamic {
		if pSel.Path[0].Static == method && nixparse.UnwrapParen(pSel.Target) == app {
			return
		}
	}
	innerApp, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.AppExpr)
	if !ok {
		return
	}
	innerFn, innerArgs := nixparse.FlattenApp(innerApp)
	if len(innerArgs) < 1 {
		return
	}
	innerSel, ok := nixparse.UnwrapParen(innerFn).(*nixparse.SelectExpr)
	if !ok || len(innerSel.Path) == 0 {
		return
	}
	lastSeg := innerSel.Path[len(innerSel.Path)-1]
	if lastSeg.IsDynamic || lastSeg.Static != method {
		return
	}
	a.emit("PERF169", app.Span,
		fmt.Sprintf("Chained `.%s` calls evaluate the derivation and its hooks multiple times, allocating redundant intermediate derivations.", method),
		fmt.Sprintf("Combine the chained `.%s` calls into a single `.%s` call.", method, method),
		nil)
}

// PERF170: Nested inline-lambda `builtins.map (y: body1) (builtins.map (x: body2) xs)` -> single `builtins.map`.
func (a *analyzer) checkNestedInlineMap(app *nixparse.AppExpr, outerFn, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	// Skip inner map when parent is an outer map.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, pArgs, ok := matchCall(pApp, "map"); ok && len(pArgs) == 2 && nixparse.UnwrapParen(pArgs[1]) == app {
			return
		}
	}
	if isIdentityFnExpr(outerFn) {
		return
	}
	outerLam, ok := nixparse.UnwrapParen(outerFn).(*nixparse.LambdaExpr)
	if !ok || outerLam.HasFormals || outerLam.Param == "" {
		return
	}
	_, innerArgs, ok := matchCall(listArg, "map")
	if !ok || len(innerArgs) != 2 || isIdentityFnExpr(innerArgs[0]) {
		return
	}
	innerLam, ok := nixparse.UnwrapParen(innerArgs[0]).(*nixparse.LambdaExpr)
	if !ok || innerLam.HasFormals || innerLam.Param == "" {
		return
	}
	fv2 := freeVars(innerLam.Body)
	occ, cnt, safe := findSingleSafeIdentUse(outerLam.Body, outerLam.Param, fv2)
	if !safe || cnt > 1 {
		return
	}
	// If innerLam.Param appears free in outerLam.Body (other than being equal to outerLam.Param), avoid capture!
	if innerLam.Param != outerLam.Param && innerLam.Param != "_" && usesIdent(outerLam.Body, innerLam.Param) {
		return
	}
	var fusedBody string
	if cnt == 0 {
		fusedBody = strings.TrimSpace(a.file.Slice(outerLam.Body.GetSpan()))
	} else {
		fusedBody = spliceExprText(a.file, outerLam.Body, occ, formatAsArg(a.file, innerLam.Body))
	}
	param := innerLam.Param
	if cnt == 0 {
		param = "_"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
		param, fusedBody, formatAsArg(a.file, innerArgs[1])))
	a.emit("PERF170", app.Span,
		"Nested inline-lambda `map` calls allocate an intermediate list and dispatch separate closures per element.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse nested inline-lambda `map` into a single `builtins.map`",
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
