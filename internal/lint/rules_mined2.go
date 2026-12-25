package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

var nixKeywords = map[string]bool{
	"assert":  true,
	"else":    true,
	"if":      true,
	"in":      true,
	"inherit": true,
	"let":     true,
	"or":      true,
	"rec":     true,
	"then":    true,
	"with":    true,
}

func isValidNixIdent(s string) bool {
	if len(s) == 0 || nixKeywords[s] {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z') || c0 == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '\'' || c == '-') {
			return false
		}
	}
	return true
}

func escapeNixString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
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
				b.WriteString(`\$`)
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

func formatNixAttrSegment(seg string) string {
	if isValidNixIdent(seg) {
		return seg
	}
	return escapeNixString(seg)
}

func formatStaticAttrPath(segs []string) string {
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = formatNixAttrSegment(s)
	}
	return strings.Join(out, ".")
}

func extractStaticStringList(e nixparse.Expr) ([]string, bool) {
	lst, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		se, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok {
			return nil, false
		}
		s, static := se.StaticString()
		if !static {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// formatAsSelectTarget formats an expression safely as the left-hand side of `.a.b` or `? a.b`.
func formatAsSelectTarget(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.ParenExpr, *nixparse.AttrSetExpr, *nixparse.ListExpr,
		*nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr, *nixparse.PathExpr:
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

// formatAsOrDefault formats an expression safely as the fallback operand after `or`.
func formatAsOrDefault(f *nixparse.File, e nixparse.Expr) string {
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

// maybeWrapCompound wraps expressions with `or`, `?`, or spaces when their parent could bind tighter.
func (a *analyzer) maybeWrapCompound(replacement string, isHasAttrOrOr bool) string {
	p := a.parent()
	switch p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr, *nixparse.ListExpr, *nixparse.HasAttrExpr:
		if isHasAttrOrOr || strings.Contains(replacement, " ") {
			return "(" + replacement + ")"
		}
	case *nixparse.BinaryExpr:
		if isHasAttrOrOr {
			return "(" + replacement + ")"
		}
	}
	return replacement
}

func extractThreeArgLambda(e nixparse.Expr) (p1, p2, p3 string, body nixparse.Expr, ok bool) {
	l1, ok1 := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	if !ok1 || l1.HasFormals || l1.Param == "" {
		return "", "", "", nil, false
	}
	l2, ok2 := nixparse.UnwrapParen(l1.Body).(*nixparse.LambdaExpr)
	if !ok2 || l2.HasFormals || l2.Param == "" {
		return "", "", "", nil, false
	}
	l3, ok3 := nixparse.UnwrapParen(l2.Body).(*nixparse.LambdaExpr)
	if !ok3 || l3.HasFormals || l3.Param == "" {
		return "", "", "", nil, false
	}
	return l1.Param, l2.Param, l3.Param, l3.Body, true
}

func isStaticAttrPathFn(fnName string) string {
	short := shortFnName(fnName)
	switch short {
	case "attrByPath", "hasAttrByPath", "getAttrFromPath", "setAttrByPath":
		if fnName == short || strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "attrsets.") {
			return short
		}
	}
	return ""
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
							safe = a.inScope("lib")
						}
					} else {
						rhsSrc := a.file.Slice(rhs.GetSpan())
						if keyUnused {
							repl = fmt.Sprintf("builtins.concatMap (%s: %s) (builtins.attrValues %s)", valParam, rhsSrc, formatAsArg(a.file, setExpr))
							safe = true
						} else {
							repl = fmt.Sprintf("builtins.concatLists (lib.mapAttrsToList (%s: %s: %s) %s)", keyParam, valParam, rhsSrc, formatAsArg(a.file, setExpr))
							safe = a.inScope("lib")
						}
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Replace quadratic `++` inside `foldlAttrs` with O(n) list construction",
						Safe:  safe,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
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
				if isDirectBody && isIdentNamed(bin.Left, accParam) && isEmptyAttrSet(initExpr) && !usesIdent(bin.Right, accParam) && a.inScope("lib") {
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

// PERF048: `concatMap` with singleton list `[ expr ]`, `if cond then [ x ] else []`, or `lib.optional cond ...`.
func (a *analyzer) checkConcatMapSingletonOrFilter(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	param := lam.Param
	body := nixparse.UnwrapParen(lam.Body)

	// Case 1: `concatMap (x: [ expr ]) xs` -> `builtins.map (x: expr) xs`
	if lst, ok := body.(*nixparse.ListExpr); ok && len(lst.Elems) == 1 {
		el := lst.Elems[0]
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
			param, a.file.Slice(el.GetSpan()), formatAsArg(a.file, listArg)))
		a.emit("PERF048", app.Span,
			"`concatMap (x: [ expr ])` allocates a singleton list for every element before flattening.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace singleton-list `concatMap` with `builtins.map`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case 2: `concatMap (x: if cond then [ x ] else []) xs` or flipped -> `builtins.filter`
	if ie, ok := body.(*nixparse.IfExpr); ok {
		thenL, tok := nixparse.UnwrapParen(ie.Then).(*nixparse.ListExpr)
		elseL, eok := nixparse.UnwrapParen(ie.Else).(*nixparse.ListExpr)
		if tok && eok {
			if len(thenL.Elems) == 1 && len(elseL.Elems) == 0 && isIdentNamed(thenL.Elems[0], param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
					param, a.file.Slice(ie.Cond.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: if cond then [ x ] else [ ])` allocates temporary lists instead of using `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace conditional-singleton `concatMap` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
			if len(thenL.Elems) == 0 && len(elseL.Elems) == 1 && isIdentNamed(elseL.Elems[0], param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: !(%s)) %s",
					param, a.file.Slice(ie.Cond.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: if cond then [ ] else [ x ])` allocates temporary lists instead of using `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace conditional-singleton `concatMap` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}

	// Case 3 & 4: `concatMap (x: lib.optional cond val) xs`
	if _, optArgs, ok := matchCall(body, "optional"); ok && len(optArgs) == 2 {
		condExpr, valExpr := optArgs[0], optArgs[1]
		if isIdentNamed(condExpr, "true") || isIdentNamed(condExpr, "false") {
			return
		}
		if isIdentNamed(valExpr, param) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
				param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
			a.emit("PERF048", app.Span,
				"`concatMap (x: lib.optional cond x)` invokes pure-Nix `optional` and allocates singleton lists instead of `builtins.filter`.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `concatMap` + `optional` with `builtins.filter`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
			param, a.file.Slice(valExpr.GetSpan()), param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
		a.emit("PERF048", app.Span,
			"`concatMap (x: lib.optional cond expr)` invokes pure-Nix `optional` and allocates per-element lists on every item.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `concatMap` + `optional` with `builtins.map` over `builtins.filter`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Case 5: `concatMap (x: lib.optionals cond [ expr ]) xs`
	if _, optArgs, ok := matchCall(body, "optionals"); ok && len(optArgs) == 2 {
		condExpr := optArgs[0]
		if isIdentNamed(condExpr, "true") || isIdentNamed(condExpr, "false") {
			return
		}
		if lst, ok := nixparse.UnwrapParen(optArgs[1]).(*nixparse.ListExpr); ok && len(lst.Elems) == 1 {
			valExpr := lst.Elems[0]
			if isIdentNamed(valExpr, param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
					param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
				a.emit("PERF048", app.Span,
					"`concatMap (x: lib.optionals cond [ x ])` invokes pure-Nix `optionals` and allocates singleton lists instead of `builtins.filter`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace `concatMap` + singleton `optionals` with `builtins.filter`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.filter (%s: %s) %s)",
				param, a.file.Slice(valExpr.GetSpan()), param, a.file.Slice(condExpr.GetSpan()), formatAsArg(a.file, listArg)))
			a.emit("PERF048", app.Span,
				"`concatMap (x: lib.optionals cond [ expr ])` invokes pure-Nix `optionals` and allocates singleton lists on every item.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Replace `concatMap` + singleton `optionals` with `builtins.map` over `builtins.filter`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

func isIdentityFnExpr(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if lam, ok := u.(*nixparse.LambdaExpr); ok && !lam.HasFormals && lam.Param != "" && lam.Param != "_" {
		return isIdentNamed(lam.Body, lam.Param)
	}
	if p, ok := nixparse.StaticCallPath(u); ok && (p == "id" || p == "lib.id" || p == "lib.trivial.id") {
		return true
	}
	return false
}

// PERF049: `concatMapStringsSep sep (x: x) xs` / `concatMapStrings (x: x) xs` -> `builtins.concatStringsSep`
func (a *analyzer) checkIdentityConcatMapStrings(app *nixparse.AppExpr, fnShort string, args []nixparse.Expr) {
	if fnShort == "concatMapStringsSep" && len(args) == 3 && isIdentityFnExpr(args[1]) {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatStringsSep %s %s",
			formatAsArg(a.file, args[0]), formatAsArg(a.file, args[2])))
		a.emit("PERF049", app.Span,
			"`concatMapStringsSep` with an identity function allocates a redundant `map` list instead of calling `builtins.concatStringsSep` directly.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace identity `concatMapStringsSep` with `builtins.concatStringsSep`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if fnShort == "concatMapStrings" && len(args) == 2 && isIdentityFnExpr(args[0]) {
		repl := a.maybeWrapExpr(fmt.Sprintf(`builtins.concatStringsSep "" %s`, formatAsArg(a.file, args[1])))
		a.emit("PERF049", app.Span,
			"`concatMapStrings` with an identity function allocates a redundant `map` list instead of calling `builtins.concatStringsSep \"\"`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace identity `concatMapStrings` with `builtins.concatStringsSep \"\"`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF050: `intersectLists a b == []` / `!= []` and `subtractLists a b == []` / `!= []`.
func (a *analyzer) checkListSetOpEmptiness(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	var opKind string
	var opArgs []nixparse.Expr
	check := func(callSide, emptySide nixparse.Expr) bool {
		if !isEmptyList(emptySide) {
			return false
		}
		if _, args, ok := matchCall(callSide, "intersectLists"); ok && len(args) == 2 {
			opKind, opArgs = "intersectLists", args
			return true
		}
		if _, args, ok := matchCall(callSide, "subtractLists"); ok && len(args) == 2 {
			opKind, opArgs = "subtractLists", args
			return true
		}
		return false
	}
	if !check(b.Left, b.Right) && !check(b.Right, b.Left) {
		return false
	}
	argA, argB := opArgs[0], opArgs[1]
	fv := freeVars(argA)
	v := freshParam("x", fv)
	if opKind == "intersectLists" {
		core := fmt.Sprintf("builtins.any (%s: builtins.elem %s %s) %s", v, v, formatAsArg(a.file, argA), formatAsArg(a.file, argB))
		repl := core
		if b.Op == nixparse.TokEq {
			repl = "!(" + core + ")"
		} else {
			repl = a.maybeWrapExpr(core)
		}
		a.emit("PERF050", b.Span,
			"`intersectLists a b == []` / `!= []` computes the full O(n * m) intersection list without short-circuiting.",
			fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
			&Fix{
				Title: "Replace `intersectLists` emptiness check with short-circuiting `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true
	}
	// subtractLists a b removes elements of `a` from `b`; empty iff all elements of `b` are in `a`.
	core := fmt.Sprintf("builtins.all (%s: builtins.elem %s %s) %s", v, v, formatAsArg(a.file, argA), formatAsArg(a.file, argB))
	repl := core
	if b.Op == nixparse.TokNeq {
		repl = "!(" + core + ")"
	} else {
		repl = a.maybeWrapExpr(core)
	}
	a.emit("PERF050", b.Span,
		"`subtractLists a b == []` / `!= []` computes the full O(n * m) difference list without short-circuiting.",
		fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
		&Fix{
			Title: "Replace `subtractLists` emptiness check with short-circuiting `builtins.all`",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}

// PERF051: `lib.count pred xs == 0` / `> 0` / `!= 0` / `>= 1` / `< 1`.
func (a *analyzer) checkCountZeroCheck(b *nixparse.BinaryExpr) bool {
	checkSide := func(countSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		fnName, cArgs, ok := matchCall(countSide, "count")
		if !ok || len(cArgs) != 2 {
			return false
		}
		// Guard against local helper functions named `count` taking a non-predicate first arg (e.g. string literal).
		qualified := strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "lists.")
		if !qualified {
			switch nixparse.UnwrapParen(cArgs[0]).(type) {
			case *nixparse.LambdaExpr, *nixparse.Ident, *nixparse.SelectExpr:
				// Check it's not literal null/true/false
				if isNonStringLiteral(cArgs[0]) {
					return false
				}
			default:
				return false
			}
		}
		var isEmptyCheck bool
		switch {
		case op == nixparse.TokEq && isIntLitValue(numSide, "0"):
			isEmptyCheck = true
		case op == nixparse.TokLt && isIntLitValue(numSide, "1"):
			isEmptyCheck = true
		case (op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0"):
			isEmptyCheck = false
		case op == nixparse.TokGeq && isIntLitValue(numSide, "1"):
			isEmptyCheck = false
		default:
			return false
		}
		anyExpr := fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, cArgs[0]), formatAsArg(a.file, cArgs[1]))
		repl := anyExpr
		if isEmptyCheck {
			repl = "!(" + anyExpr + ")"
		} else {
			repl = a.maybeWrapExpr(anyExpr)
		}
		a.emit("PERF051", b.Span,
			"`lib.count pred xs` traverses the entire list via `foldl'` just to test whether any element matches.",
			fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
			&Fix{
				Title: "Replace `lib.count` zero check with short-circuiting `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true
	}
	if checkSide(b.Left, b.Right, b.Op) {
		return true
	}
	return checkSide(b.Right, b.Left, flipComparison(b.Op))
}

// PERF052: `lib.reverseList (builtins.sort cmp xs)` -> invert comparator directly.
func (a *analyzer) checkReverseListOfSort(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, sortArgs, ok := matchCall(arg, "sort")
	if !ok || len(sortArgs) != 2 {
		return
	}
	cmpArg, listArg := sortArgs[0], sortArgs[1]
	var fix *Fix
	suggestion := "Invert the `builtins.sort` comparator directly instead of allocating a reversed copy with `lib.reverseList`."

	// Safe auto-fix only for direct primitive comparators (`builtins.lessThan`, `a: b: a < b`, `a: b: a > b`)
	// where equal keys are indistinguishable (so tie-breaking order cannot differ).
	if cp, ok := nixparse.StaticCallPath(cmpArg); ok && (cp == "builtins.lessThan" || cp == "lessThan") {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.sort (a: b: a > b) %s", formatAsArg(a.file, listArg)))
		suggestion = fmt.Sprintf("Replace with `%s`.", repl)
		fix = &Fix{
			Title: "Replace `reverseList (sort builtins.lessThan ...)` with descending `builtins.sort`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	} else if p1, p2, body, ok := extractTwoArgLambda(cmpArg); ok {
		if bin, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr); ok && (bin.Op == nixparse.TokLt || bin.Op == nixparse.TokGt) {
			if (isIdentNamed(bin.Left, p1) && isIdentNamed(bin.Right, p2)) || (isIdentNamed(bin.Left, p2) && isIdentNamed(bin.Right, p1)) {
				flipped := ">"
				if bin.Op == nixparse.TokGt {
					flipped = "<"
				}
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.sort (%s: %s: %s %s %s) %s",
					p1, p2, a.file.Slice(bin.Left.GetSpan()), flipped, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, listArg)))
				suggestion = fmt.Sprintf("Replace with `%s`.", repl)
				fix = &Fix{
					Title: "Invert `builtins.sort` comparator instead of wrapping in `reverseList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
		}
	}
	a.emit("PERF052", app.Span,
		"`reverseList (sort ...)` allocates a full second list in pure Nix instead of sorting directly in reverse order.",
		suggestion, fix)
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

// PERF054: `lib.unique (builtins.attrNames s)` or `lib.unique (lib.unique xs)`.
func (a *analyzer) checkRedundantUnique(app *nixparse.AppExpr, arg nixparse.Expr) {
	if _, anArgs, ok := matchCall(arg, "attrNames"); ok && len(anArgs) == 1 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(arg).GetSpan())))
		a.emit("PERF054", app.Span,
			"`lib.unique (attrNames s)` runs an O(n^2) deduplication pass on `attrNames`, which is already guaranteed unique.",
			fmt.Sprintf("Remove the redundant `unique` call: `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.unique` around `attrNames`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if _, uArgs, ok := matchCall(arg, "unique"); ok && len(uArgs) == 1 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(arg).GetSpan())))
		a.emit("PERF054", app.Span,
			"Nested `lib.unique (lib.unique ...)` runs a redundant O(n^2) deduplication pass.",
			fmt.Sprintf("Remove the outer `unique` call: `%s`.", repl),
			&Fix{
				Title: "Remove redundant nested `lib.unique`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF055: O(n^2) `lib.unique` called inside a fold accumulator -> O(n^3).
func (a *analyzer) checkUniqueInFoldBody(app *nixparse.AppExpr, fnName, accParam, elemParam string, bodyUnwrapped, initExpr, listExpr nixparse.Expr, allowAutoFix bool) bool {
	// Direct case: `foldl' (acc: x: lib.unique (acc ++ rhs)) [] xs`
	if uniqFn, uArgs, ok := matchCall(bodyUnwrapped, "unique"); ok && len(uArgs) == 1 {
		if bin, ok := nixparse.UnwrapParen(uArgs[0]).(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokConcat {
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Collect elements with `builtins.concatLists`/`builtins.concatMap` and call `lib.unique` once outside the fold."
				if allowAutoFix && listExpr != nil && isEmptyList(initExpr) && isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
					rhs := nixparse.UnwrapParen(bin.Right)
					var inner string
					if isIdentNamed(rhs, elemParam) {
						inner = fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, listExpr))
					} else if listLit, ok := rhs.(*nixparse.ListExpr); ok && len(listLit.Elems) == 1 {
						inner = fmt.Sprintf("builtins.map (%s: %s) %s", elemParam, a.file.Slice(listLit.Elems[0].GetSpan()), formatAsArg(a.file, listExpr))
					} else {
						inner = fmt.Sprintf("builtins.concatMap (%s: %s) %s", elemParam, a.file.Slice(rhs.GetSpan()), formatAsArg(a.file, listExpr))
					}
					repl := a.maybeWrapExpr(fmt.Sprintf("%s (%s)", uniqFn, inner))
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Hoist `unique` outside fold to eliminate O(n^3) blowup",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF055", app.Span,
					fmt.Sprintf("Calling O(n^2) `unique` on the growing accumulator inside `%s` causes O(n^3) evaluation blowup.", fnName),
					suggestion, fix)
				return true
			}
		}
	}

	// General case: `unique` applied to an expression referencing `accParam` anywhere inside the fold body.
	found := false
	nixparse.Walk(bodyUnwrapped, func(n nixparse.Expr) bool {
		if found {
			return false
		}
		if a2, ok := n.(*nixparse.AppExpr); ok {
			if _, uArgs, ok := matchCall(a2, "unique"); ok && len(uArgs) == 1 && usesIdent(uArgs[0], accParam) {
				found = true
				return false
			}
		}
		return true
	})
	if found {
		a.emit("PERF055", app.Span,
			fmt.Sprintf("Calling O(n^2) `unique` on the accumulator inside `%s` causes O(n^3) evaluation blowup.", fnName),
			"Accumulate without deduplicating inside the fold and apply `lib.unique` once after collecting all elements.",
			nil)
		return true
	}
	return false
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
	_, filterArgs, ok := matchCall(listArg, "filter")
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
