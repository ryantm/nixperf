package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func formatNixStringLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\${`)
				i++
			} else {
				b.WriteByte('$')
			}
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// PERF141: `if lib.hasPrefix p s then lib.removePrefix p s else s` -> `lib.removePrefix p s`
// (and `hasSuffix`/`removeSuffix`).
func (a *analyzer) checkIfHasPrefixSuffixRemove(ie *nixparse.IfExpr) {
	cApp, ok := nixparse.UnwrapParen(ie.Cond).(*nixparse.AppExpr)
	if !ok {
		return
	}
	cfn, cargs := nixparse.FlattenApp(cApp)
	cname, ok := nixparse.StaticCallPath(cfn)
	if !ok || len(cargs) != 2 {
		return
	}
	csh := shortFnName(cname)
	var wantRem string
	switch csh {
	case "hasPrefix":
		wantRem = "removePrefix"
	case "hasSuffix":
		wantRem = "removeSuffix"
	default:
		return
	}
	tApp, ok := nixparse.UnwrapParen(ie.Then).(*nixparse.AppExpr)
	if !ok {
		return
	}
	tfn, targs := nixparse.FlattenApp(tApp)
	tname, ok := nixparse.StaticCallPath(tfn)
	if !ok || shortFnName(tname) != wantRem || len(targs) != 2 {
		return
	}
	// Require identical prefix/suffix arg and target string arg across condition, then, and else.
	p1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(cargs[0]).GetSpan()))
	p2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(targs[0]).GetSpan()))
	s1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(cargs[1]).GetSpan()))
	s2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(targs[1]).GetSpan()))
	eSrc := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(ie.Else).GetSpan()))
	if p1 == "" || p1 != p2 || s1 == "" || s1 != s2 || s1 != eSrc {
		return
	}
	if !isPureAtomOrSimpleSelect(cargs[1]) {
		return
	}
	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(tApp.Span)))
	a.emit("PERF141", ie.Span,
		fmt.Sprintf("`if %s p s then %s p s else s` checks the prefix/suffix twice because `%s` already returns `s` unchanged on mismatch.", cname, tname, tname),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` guard before `%s`", csh, wantRem),
			Safe:  true,
			Edits: []TextEdit{{Start: ie.Span.Start, End: ie.Span.End, Replacement: repl}},
		})
}

// PERF142: `if builtins.hasAttr k s then builtins.getAttr k s else default` -> `s.${k} or default`.
func (a *analyzer) checkIfHasAttrGetAttrElse(ie *nixparse.IfExpr) {
	_, haArgs, ok := matchCall(ie.Cond, "hasAttr")
	if !ok || len(haArgs) != 2 {
		return
	}
	_, gaArgs, ok := matchCall(ie.Then, "getAttr")
	if !ok || len(gaArgs) != 2 {
		return
	}
	k1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(haArgs[0]).GetSpan()))
	k2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(gaArgs[0]).GetSpan()))
	s1 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(haArgs[1]).GetSpan()))
	s2 := strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(gaArgs[1]).GetSpan()))
	if k1 == "" || k1 != k2 || s1 == "" || s1 != s2 {
		return
	}
	if !isPureAtomOrSimpleSelect(haArgs[1]) {
		return
	}
	target := formatAsSelectTarget(a.file, haArgs[1])
	var attrSeg string
	if staticKey, ok := staticStringOf(haArgs[0]); ok {
		attrSeg = formatAttrBindingKey(staticKey)
	} else {
		attrSeg = fmt.Sprintf("${%s}", k1)
	}
	// In Nix grammar `s.k or default`, the RHS of `or` has `expr_select` precedence, so wrap non-atomic defaults!
	defSrc := formatAsArg(a.file, ie.Else)
	repl := a.maybeWrapExpr(fmt.Sprintf("%s.%s or %s", target, attrSeg, defSrc))
	a.emit("PERF142", ie.Span,
		"`if builtins.hasAttr k s then builtins.getAttr k s else default` performs two attribute lookups instead of one native `or` selection.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `if hasAttr ... then getAttr ... else ...` with `s.${k} or default`",
			Safe:  true,
			Edits: []TextEdit{{Start: ie.Span.Start, End: ie.Span.End, Replacement: repl}},
		})
}

func formatSplitStringResult(sep, s string) string {
	parts := strings.Split(s, sep)
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = formatNixStringLit(p)
	}
	return "[ " + strings.Join(out, " ") + " ]"
}

// PERF143: `lib.splitString "sep" "static"` or `map (lib.splitString "sep") [ "a.b" ... ]`
// evaluates double-pass C++ regex splitting at runtime on constant strings.
func (a *analyzer) checkStaticSplitString(app *nixparse.AppExpr, sepArg, strArg nixparse.Expr) {
	// Skip when inside `lib.length (lib.splitString ...)` (PERF128) or `head`/`elemAt`/`last` (PERF121).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		pfn, _ := nixparse.FlattenApp(pApp)
		if pname, ok := nixparse.StaticCallPath(pfn); ok {
			psh := shortFnName(pname)
			if psh == "length" || psh == "head" || psh == "last" || psh == "elemAt" {
				return
			}
		}
	}
	sep, ok1 := staticStringOf(sepArg)
	str, ok2 := staticStringOf(strArg)
	if !ok1 || !ok2 || sep == "" {
		return
	}
	repl := formatSplitStringResult(sep, str)
	a.emit("PERF143", app.Span,
		"`lib.splitString` on static string literals executes double-pass C++ regex splitting at evaluation time for a constant list.",
		fmt.Sprintf("Replace with literal list `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.splitString` into a literal list",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkMapStaticSplitString(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	_, spArgs, ok := matchCall(fnArg, "splitString")
	if !ok || len(spArgs) != 1 {
		return
	}
	sep, ok := staticStringOf(spArgs[0])
	if !ok || sep == "" {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	sublists := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		s, ok := staticStringOf(el)
		if !ok {
			return
		}
		sublists = append(sublists, formatSplitStringResult(sep, s))
	}
	repl := "[ " + strings.Join(sublists, " ") + " ]"
	a.emit("PERF143", app.Span,
		fmt.Sprintf("`map (lib.splitString %s)` on %d static string literals runs double-pass C++ regex splitting on every evaluation.", formatNixStringLit(sep), len(lst.Elems)),
		"Replace with literal nested string lists.",
		&Fix{
			Title: "Fold `map (lib.splitString ...)` over static strings into literal lists",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF144: `lib.toList` applied to a literal list `[ ... ]` or provably non-list literal.
func (a *analyzer) checkLibToListKnownType(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "toList" && a.withDepth == 0 {
		return
	}
	u := nixparse.UnwrapParen(arg)
	switch u.(type) {
	case *nixparse.ListExpr:
		repl := strings.TrimSpace(a.file.Slice(u.GetSpan()))
		a.emit("PERF144", app.Span,
			"`lib.toList [ ... ]` calls pure-Nix `isList` on a value that is already a list literal.",
			fmt.Sprintf("Remove the redundant `lib.toList`: `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.toList` on list literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case *nixparse.AttrSetExpr, *nixparse.StringExpr, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.PathExpr:
		repl := "[ " + formatAsListElem(a.file, u) + " ]"
		a.emit("PERF144", app.Span,
			"`lib.toList` on a provably non-list literal invokes pure-Nix `isList` branching instead of a singleton list literal.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `lib.toList` on non-list literal with `[ ... ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF145: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` with constant `true`/`false`.
func (a *analyzer) checkOptionalConstBool(app *nixparse.AppExpr, fnName, short string, condArg, bodyArg nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	var isTrue bool
	if isIdentNamed(condArg, "true") {
		isTrue = true
	} else if isIdentNamed(condArg, "false") {
		isTrue = false
	} else {
		return false
	}
	var repl string
	if !isTrue {
		switch short {
		case "optional", "optionals":
			repl = "[ ]"
		case "optionalAttrs":
			repl = "{ }"
		case "optionalString":
			repl = `""`
		}
	} else {
		switch short {
		case "optional":
			repl = "[ " + formatAsListElem(a.file, bodyArg) + " ]"
		case "optionals", "optionalAttrs", "optionalString":
			repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(bodyArg).GetSpan())))
		}
	}
	a.emit("PERF145", app.Span,
		fmt.Sprintf("`%s %v ...` invokes a curried pure-Nix conditional wrapper on a constant boolean.", fnName, isTrue),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s %v`", short, isTrue),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}
