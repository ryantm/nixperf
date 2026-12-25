package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

