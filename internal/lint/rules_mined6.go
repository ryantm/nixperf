package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Pure total builtins/lib functions safe for eta-reduction `(x: f args... x) -> (f args...)`
// inside map/filter/any/all/concatMap (never throw before receiving the element `x`).
var etaSafeFunctions = map[string]int{
	// 1-arg functions (min 0 pre-applied args)
	"toString":            1,
	"builtins.toString":   1,
	"isString":            1,
	"builtins.isString":   1,
	"isAttrs":             1,
	"builtins.isAttrs":    1,
	"isList":              1,
	"builtins.isList":     1,
	"isInt":               1,
	"builtins.isInt":      1,
	"isBool":              1,
	"builtins.isBool":     1,
	"isFunction":          1,
	"builtins.isFunction": 1,
	"isNull":              1,
	"builtins.isNull":     1,
	"isPath":              1,
	"builtins.isPath":     1,
	"isFloat":             1,
	"builtins.isFloat":    1,
	"attrNames":           1,
	"builtins.attrNames":  1,
	"attrValues":          1,
	"builtins.attrValues": 1,
	"baseNameOf":          1,
	"builtins.baseNameOf": 1,
	"dirOf":               1,
	"builtins.dirOf":      1,
	"length":              1,
	"builtins.length":     1,
	"head":                1,
	"builtins.head":       1,
	"tail":                1,
	"builtins.tail":       1,
	"toJSON":              1,
	"builtins.toJSON":     1,
	"fromJSON":            1,
	"builtins.fromJSON":   1,
	"lib.isDerivation":    1,
	"isDerivation":        1,
	"lib.toLower":         1,
	"lib.strings.toLower": 1,
	"lib.toUpper":         1,
	"lib.strings.toUpper": 1,
	// 2-arg functions (1 pre-applied invariant arg)
	"lib.hasPrefix":            2,
	"lib.strings.hasPrefix":    2,
	"hasPrefix":                2,
	"lib.hasSuffix":            2,
	"lib.strings.hasSuffix":    2,
	"hasSuffix":                2,
	"lib.removePrefix":         2,
	"lib.strings.removePrefix": 2,
	"removePrefix":             2,
	"lib.removeSuffix":         2,
	"lib.strings.removeSuffix": 2,
	"removeSuffix":             2,
	"lib.hasInfix":             2,
	"lib.strings.hasInfix":     2,
	"hasInfix":                 2,
	"lib.splitString":          2,
	"lib.strings.splitString":  2,
	"splitString":              2,
	"builtins.match":           2,
	"builtins.split":           2,
	// 3-arg functions (2 pre-applied invariant args)
	"builtins.replaceStrings": 3,
	"replaceStrings":          3,
}

func isStaticSafePreArg(e nixparse.Expr) bool {
	switch u := nixparse.UnwrapParen(e).(type) {
	case *nixparse.StringExpr:
		_, ok := u.StaticString()
		return ok
	case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.PathExpr:
		return true
	case *nixparse.ListExpr:
		for _, el := range u.Elems {
			if !isStaticSafePreArg(el) {
				return false
			}
		}
		return true
	case *nixparse.Ident:
		return u.Name == "true" || u.Name == "false" || u.Name == "null"
	}
	return false
}

// PERF094: Eta-reducible loop callbacks:
//   - `map/filter/any/all/concatMap (x: lib.hasPrefix "foo" x) xs` -> `builtins.filter (lib.hasPrefix "foo") xs`
//   - `map (x: builtins.toString x) xs` -> `builtins.map builtins.toString xs`
//   - `map (x: builtins.elemAt x 0) xs` -> `builtins.map builtins.head xs`
func (a *analyzer) checkEtaReducibleLoopCallback(app *nixparse.AppExpr, fnName string, cbArg, listArg nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(cbArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return
	}
	body := nixparse.UnwrapParen(lam.Body)
	bodyApp, ok := body.(*nixparse.AppExpr)
	if !ok {
		return
	}
	innerFn, innerArgs := nixparse.FlattenApp(bodyApp)
	innerName, ok := nixparse.StaticCallPath(innerFn)
	if !ok || len(innerArgs) == 0 {
		return
	}

	// Special case: `map (x: builtins.elemAt x 0) xs` -> `builtins.map builtins.head xs`
	if shortFnName(fnName) == "map" && isBuiltinOrLib(innerName, "elemAt") && len(innerArgs) == 2 &&
		isIdentNamed(innerArgs[0], lam.Param) && isIntLitZero(innerArgs[1]) {
		repl := a.maybeWrapExpr("builtins.map builtins.head " + formatAsArg(a.file, listArg))
		a.emit("PERF094", app.Span,
			"`map (x: elemAt x 0) xs` allocates a wrapper closure per element instead of passing `builtins.head` directly.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace `map (x: elemAt x 0)` with `builtins.map builtins.head`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	arity, known := etaSafeFunctions[innerName]
	if !known || len(innerArgs) != arity {
		return
	}
	// Last argument must be the lambda parameter `x`, and `x` must not appear in any preceding argument.
	if !isIdentNamed(innerArgs[len(innerArgs)-1], lam.Param) {
		return
	}
	for _, pre := range innerArgs[:len(innerArgs)-1] {
		if usesIdent(pre, lam.Param) || !isStaticSafePreArg(pre) {
			return
		}
	}

	// Build eta-reduced callback expression.
	var reducedCb string
	if len(innerArgs) == 1 {
		reducedCb = innerName
	} else {
		var parts []string
		parts = append(parts, innerName)
		for _, pre := range innerArgs[:len(innerArgs)-1] {
			parts = append(parts, formatAsArg(a.file, pre))
		}
		reducedCb = "(" + strings.Join(parts, " ") + ")"
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.%s %s %s", shortFnName(fnName), reducedCb, formatAsArg(a.file, listArg)))
	a.emit("PERF094", app.Span,
		fmt.Sprintf("Lambda `(%s: %s ... %s)` inside `%s` re-applies invariant arguments and allocates a closure per element.", lam.Param, innerName, lam.Param, shortFnName(fnName)),
		fmt.Sprintf("Eta-reduce / partially apply once: `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Eta-reduce `(%s: %s ... %s)` to `%s`", lam.Param, innerName, lam.Param, reducedCb),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func isIntLitZero(e nixparse.Expr) bool {
	il, ok := nixparse.UnwrapParen(e).(*nixparse.IntLit)
	return ok && il.Raw == "0"
}

// PERF095: Single-attribute `inherit (expr) a;` inside a traversal loop allocates an extra Env + thunk.
func (a *analyzer) checkSingleAttrInheritFromInLoop(ib *nixparse.InheritBinding) {
	if a.loopDepth == 0 || ib.From == nil || len(ib.Attrs) != 1 || ib.Attrs[0].IsDynamic {
		return
	}
	attrName := ib.Attrs[0].Static
	if attrName == "" {
		return
	}
	fromSrc := formatSelectTarget(a.file, ib.From)
	keySrc := formatNixAttrSeg(attrName)
	repl := fmt.Sprintf("%s = %s.%s;", keySrc, fromSrc, keySrc)
	a.emit("PERF095", ib.Span,
		fmt.Sprintf("Single-attribute `inherit (...) %s;` inside a loop allocates an extra `Env` frame and thunk per iteration.", attrName),
		fmt.Sprintf("Replace with direct selection `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace single `inherit (...) %s;` with `%s = ...`", attrName, attrName),
			Safe:  true,
			Edits: []TextEdit{{Start: ib.Span.Start, End: ib.Span.End, Replacement: repl}},
		})
}

func formatSelectTarget(f *nixparse.File, e nixparse.Expr) string {
	src := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch nixparse.UnwrapParen(e).(type) {
	case *nixparse.Ident, *nixparse.SelectExpr, *nixparse.AttrSetExpr:
		return src
	}
	if strings.HasPrefix(src, "(") && strings.HasSuffix(src, ")") {
		return src
	}
	return "(" + src + ")"
}

func formatNixAttrSeg(name string) string {
	if isSimpleNixIdent(name) {
		return name
	}
	return formatNixAttrKey(name)
}

func isSimpleNixIdent(s string) bool {
	if len(s) == 0 {
		return false
	}
	switch s {
	case "if", "then", "else", "assert", "with", "let", "in", "rec", "inherit", "or":
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
		} else if !isLetter && !isDigit && c != '-' && c != '\'' {
			return false
		}
	}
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

func isPlainDisjointStaticAttrSet(e nixparse.Expr) (*nixparse.AttrSetExpr, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) == 0 {
		return nil, false
	}
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return nil, false
		}
		if seen[ab.Path[0].Static] {
			return nil, false
		}
		seen[ab.Path[0].Static] = true
	}
	return as, true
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

// PERF098: `lib.forEach xs f` is a pure-Nix curried arg-flipping wrapper around `builtins.map f xs`.
func (a *analyzer) checkLibForEach(app *nixparse.AppExpr, listArg, fnArg nixparse.Expr) {
	// Skip if parent is `lib.flatten` so PERF023 fuses `lib.flatten (lib.forEach ...)` in one shot.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, fArgs, ok := matchCall(pApp, "flatten"); ok && len(fArgs) == 1 && nixparse.UnwrapParen(fArgs[0]) == app {
			return
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map %s %s", formatAsArg(a.file, fnArg), formatAsArg(a.file, listArg)))
	a.emit("PERF098", app.Span,
		"`lib.forEach xs f` wraps `builtins.map` in a pure-Nix argument-flipping closure.",
		fmt.Sprintf("Replace with native `%s`.", repl),
		&Fix{
			Title: "Replace `lib.forEach xs f` with `builtins.map f xs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF099: `builtins.concatStringsSep "" [ e1 e2 ... ]` (or `lib.concatStrings [ e1 e2 ... ]`) on small literal list -> `"${e1}${e2}..."`.
func (a *analyzer) checkConcatStringsLiteralList(app *nixparse.AppExpr, sepExpr nixparse.Expr, listArg nixparse.Expr) {
	sep := ""
	if sepExpr != nil {
		se, ok := nixparse.UnwrapParen(sepExpr).(*nixparse.StringExpr)
		if !ok || se.Indented {
			return
		}
		s, static := se.StaticString()
		if !static || strings.ContainsAny(s, "\n\r") {
			return
		}
		sep = s
	}
	// Only flag non-empty separators inside loops (for readability); empty sep `""` is always cleaner as interpolation.
	if sep != "" && a.loopDepth == 0 {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < 2 || len(lst.Elems) > 8 {
		return
	}
	var b strings.Builder
	b.WriteByte('"')
	for idx, el := range lst.Elems {
		if idx > 0 && sep != "" {
			b.WriteString(escapeNixDoubleStringContent(sep))
		}
		u := nixparse.UnwrapParen(el)
		if se, ok := u.(*nixparse.StringExpr); ok && !se.Indented {
			if lit, static := se.StaticString(); static {
				if strings.ContainsAny(lit, "\n\r") {
					return
				}
				b.WriteString(escapeNixDoubleStringContent(lit))
				continue
			}
		}
		raw := strings.TrimSpace(a.file.Slice(el.GetSpan()))
		if strings.ContainsAny(raw, "\n\r") {
			return
		}
		b.WriteString("${")
		b.WriteString(raw)
		b.WriteByte('}')
	}
	b.WriteByte('"')
	repl := b.String()
	a.emit("PERF099", app.Span,
		"`concatStringsSep`/`concatStrings` on a small literal list allocates a list and invokes a primop instead of direct string interpolation.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace small literal `concatStringsSep` with string interpolation",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func escapeNixDoubleStringContent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte('$')
			}
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// PERF100: `builtins.fetchGit { url = "https://..."; ... }` without `shallow = true;` clones full Git history during eval.
func (a *analyzer) checkNonShallowFetchGit(app *nixparse.AppExpr, arg nixparse.Expr) {
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok || len(as.Bindings) == 0 {
		return
	}
	hasRemoteURL := false
	hasShallow := false
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) != 1 || nb.Path[0].IsDynamic {
				continue
			}
			switch nb.Path[0].Static {
			case "url":
				if se, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.StringExpr); ok {
					if lit, static := se.StaticString(); static {
						if strings.HasPrefix(lit, "http://") || strings.HasPrefix(lit, "https://") ||
							strings.HasPrefix(lit, "ssh://") || strings.HasPrefix(lit, "git://") ||
							strings.HasPrefix(lit, "git@") {
							hasRemoteURL = true
						}
					}
				}
			case "shallow":
				hasShallow = true
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == "shallow" {
					hasShallow = true
				}
			}
		}
	}
	if hasRemoteURL && !hasShallow {
		a.emit("PERF100", app.Span,
			"`builtins.fetchGit` with a remote URL and no `shallow = true;` clones the full Git commit history during evaluation.",
			"Add `shallow = true;` (when git history is not needed) or move the dependency to a flake input.",
			nil)
	}
}
