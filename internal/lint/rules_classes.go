package lint

import (
	"fmt"
	"path"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF080: `"${./.}/foo/bar"` or `"${./subdir}/file"` copies the entire parent directory into /nix/store.
// Returns true if PERF080 handled this StringExpr so PERF016 does not double-emit.
func (a *analyzer) checkParentDirPathInterpolation(s *nixparse.StringExpr) bool {
	if s.Indented || len(s.Parts) != 2 {
		return false
	}
	if !s.Parts[0].IsExpr || s.Parts[1].IsExpr {
		return false
	}
	pe, ok := nixparse.UnwrapParen(s.Parts[0].Expr).(*nixparse.PathExpr)
	if !ok {
		return false
	}
	baseLit, static := pe.StaticPath()
	if !static {
		return false
	}
	if !strings.HasPrefix(baseLit, "./") && !strings.HasPrefix(baseLit, "../") {
		return false
	}
	suffix := s.Parts[1].Text
	if !strings.HasPrefix(suffix, "/") || len(suffix) < 2 {
		return false
	}
	// Reject suffixes with whitespace, special characters, quotes, or `..` traversal.
	for _, r := range suffix {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '"' || r == '\'' || r == '$' || r == '\\' || r == ';' || r == ')' || r == ']' || r == '}' {
			return false
		}
	}
	if strings.Contains(suffix, "..") {
		return false
	}

	joined := joinNixRelPath(baseLit, suffix)
	if joined == "" {
		return false
	}

	// If this string is the direct argument to readFile/readDir/pathExists/import,
	// replacing `"${./.}/foo"` with `./foo` is 100% semantically identical AND avoids copying to /nix/store!
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(pApp)
		if fnName, ok := nixparse.StaticCallPath(fn); ok && len(args) >= 1 && nixparse.UnwrapParen(args[0]) == s {
			switch shortFnName(fnName) {
			case "readFile", "readDir", "pathExists", "import":
				if fnName == shortFnName(fnName) || strings.HasPrefix(fnName, "builtins.") {
					a.emit("PERF080", s.Span,
						fmt.Sprintf("`%s \"${%s}%s\"` copies the entire `%s` directory tree into `/nix/store` just to access `%s`.", fnName, baseLit, suffix, baseLit, joined),
						fmt.Sprintf("Pass the direct path `%s` instead (reads directly without copying `%s` to the store).", joined, baseLit),
						&Fix{
							Title: fmt.Sprintf("Replace `\"${%s}%s\"` with direct path `%s`", baseLit, suffix, joined),
							Safe:  true,
							Edits: []TextEdit{{Start: s.Span.Start, End: s.Span.End, Replacement: joined}},
						})
					return true
				}
			}
		}
	}

	// Standalone string: warn (not marked Safe because `"${./foo}"` has a store hash prefix in basename).
	a.emit("PERF080", s.Span,
		fmt.Sprintf("`\"${%s}%s\"` copies the entire `%s` directory into `/nix/store` just to reference a single subpath.", baseLit, suffix, baseLit),
		fmt.Sprintf("Use `\"${%s}\"` (or `lib.fileset.toSource`) so only the needed file is hashed and copied into the store (verify if anything depends on `basename`).", joined),
		&Fix{
			Title: fmt.Sprintf("Narrow path interpolation to `\"${%s}\"`", joined),
			Safe:  false,
			Edits: []TextEdit{{Start: s.Span.Start, End: s.Span.End, Replacement: fmt.Sprintf(`"${%s}"`, joined)}},
		})
	return true
}

func joinNixRelPath(base, suffix string) string {
	cleanBase := strings.TrimSuffix(base, "/")
	if cleanBase == "./." || cleanBase == "." {
		return "." + path.Clean(suffix)
	}
	if cleanBase == "../." {
		return ".." + path.Clean(suffix)
	}
	joined := path.Clean(cleanBase + suffix)
	if !strings.HasPrefix(joined, "./") && !strings.HasPrefix(joined, "../") {
		joined = "./" + joined
	}
	return joined
}

// PERF081: Impure eval-cache busting builtins (`builtins.currentTime`, `builtins.currentSystem`, `builtins.getEnv`).
func (a *analyzer) checkImpureEvalCacheBusterSelect(sel *nixparse.SelectExpr) {
	p, ok := nixparse.StaticCallPath(sel)
	if !ok {
		return
	}
	switch p {
	case "builtins.currentTime", "builtins.currentSystem", "builtins.getEnv":
		a.emit("PERF081", sel.Span,
			fmt.Sprintf("`%s` is impure: it defeats Nix evaluation caching, forces re-evaluation, and fails in pure flake mode.", p),
			"Pass explicit parameters (e.g. `system`, flake inputs, or build-time env vars) instead of impure evaluation builtins.",
			nil)
	}
}

// PERF082: `lib.types.either <complex> <scalar>` ordering & `lib.types.oneOf` with expensive branches.
func isCheapDisjointScalarType(e nixparse.Expr) bool {
	p, ok := nixparse.StaticCallPath(e)
	if !ok {
		return false
	}
	switch shortFnName(p) {
	case "str", "nonEmptyStr", "singleLineStr", "int", "port", "bool", "float", "path", "package", "number":
		return strings.Contains(p, "types.") || p == shortFnName(p)
	}
	return false
}

func isComplexCompositeType(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if p, ok := nixparse.StaticCallPath(u); ok {
		return shortFnName(p) == "attrs" && strings.Contains(p, "types.")
	}
	fn, args := nixparse.FlattenApp(u)
	if len(args) == 0 {
		return false
	}
	p, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return false
	}
	switch shortFnName(p) {
	case "submodule", "submoduleWith", "attrsOf", "lazyAttrsOf", "listOf", "nonEmptyListOf":
		return strings.Contains(p, "types.") || strings.HasPrefix(p, "lib.")
	}
	return false
}

func (a *analyzer) checkModuleTypesEitherOrOneOf(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	short := shortFnName(fnName)
	if short == "either" && len(args) == 2 && (strings.Contains(fnName, "types.") || fnName == "either") {
		if isComplexCompositeType(args[0]) && isCheapDisjointScalarType(args[1]) {
			repl := a.maybeWrapExpr(fmt.Sprintf("%s %s %s", fnName, formatAsArg(a.file, args[1]), formatAsArg(a.file, args[0])))
			a.emit("PERF082", app.Span,
				"`types.either` puts a complex composite type (`submodule`/`attrsOf`/`listOf`) before a cheap disjoint scalar type, forcing expensive checks first.",
				fmt.Sprintf("Put the cheap scalar type first: `%s`.", repl),
				&Fix{
					Title: "Put cheap scalar type first in `types.either`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
		return
	}
	if short == "oneOf" && len(args) == 1 && (strings.Contains(fnName, "types.") || fnName == "oneOf") {
		lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) < 2 {
			return
		}
		seenComplex := false
		scalarAfterComplex := false
		for _, el := range lst.Elems {
			if isComplexCompositeType(el) {
				seenComplex = true
			} else if seenComplex && isCheapDisjointScalarType(el) {
				scalarAfterComplex = true
				break
			}
		}
		if scalarAfterComplex {
			a.emit("PERF082", app.Span,
				"`types.oneOf` evaluates checks in list order with a complex composite type before a cheap scalar type.",
				"Order cheap scalar types before `submodule`/`attrsOf`/`listOf` in `types.oneOf` (or use `types.either` for 2 types).",
				nil)
		}
	}
}

// PERF083: Dynamic `imports = ...` using `readDir` / `listFilesRecursive` / `packagesFromDirectoryRecursive`.
func (a *analyzer) checkModuleDynamicImports(b *nixparse.AttrBinding) {
	if len(b.Path) != 1 || b.Path[0].IsDynamic || b.Path[0].Static != "imports" {
		return
	}
	foundFn := ""
	nixparse.Walk(b.Value, func(node nixparse.Expr) bool {
		if foundFn != "" {
			return false
		}
		app, ok := node.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, _ := nixparse.FlattenApp(app)
		p, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return true
		}
		switch shortFnName(p) {
		case "readDir", "listFilesRecursive", "packagesFromDirectoryRecursive":
			foundFn = p
			return false
		}
		return true
	})
	if foundFn != "" {
		a.emit("PERF083", b.Span,
			fmt.Sprintf("Dynamic `imports` using `%s` forces directory traversal and eager evaluation of every discovered module file.", foundFn),
			"Prefer explicit static `imports = [ ./mod-a.nix ./mod-b.nix ];` so Nix evaluates only needed modules and preserves eval-cache locality.",
			nil)
	}
}

// PERF084: Redundant `lib.mkMerge` (singleton `[ x ]` or provably disjoint static attrsets `[ { a = 1; } { b = 2; } ]`).
func (a *analyzer) checkRedundantMkMerge(app *nixparse.AppExpr, arg nixparse.Expr) {
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	// Pattern 1: Singleton `lib.mkMerge [ x ]` -> `x`
	if len(lst.Elems) == 1 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(lst.Elems[0].GetSpan())))
		a.emit("PERF084", app.Span,
			"`lib.mkMerge [ x ]` wraps a single definition in unnecessary module merge machinery.",
			fmt.Sprintf("Unwrap to `%s`.", repl),
			&Fix{
				Title: "Unwrap singleton `lib.mkMerge`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Pattern 1b: Flatten nested `lib.mkMerge [ ... (lib.mkMerge [ a b ]) ... ]`
	hasNestedMkMerge := false
	for _, el := range lst.Elems {
		if _, mArgs, ok := matchCall(el, "mkMerge"); ok && len(mArgs) == 1 {
			if _, ok := nixparse.UnwrapParen(mArgs[0]).(*nixparse.ListExpr); ok {
				hasNestedMkMerge = true
				break
			}
		}
	}
	if hasNestedMkMerge {
		// Skip if parent is also an outer `mkMerge` so edits don't overlap.
		if pList, ok := a.enclosingNonParenParent().(*nixparse.ListExpr); ok {
			if len(a.parents) >= 2 {
				if pApp, ok := a.parents[len(a.parents)-2].(*nixparse.AppExpr); ok {
					if _, pmArgs, ok := matchCall(pApp, "mkMerge"); ok && len(pmArgs) == 1 && nixparse.UnwrapParen(pmArgs[0]) == pList {
						return
					}
				}
			}
		}
		var flattened []string
		var collect func(elems []nixparse.Expr)
		collect = func(elems []nixparse.Expr) {
			for _, el := range elems {
				if _, mArgs, ok := matchCall(el, "mkMerge"); ok && len(mArgs) == 1 {
					if innerList, ok := nixparse.UnwrapParen(mArgs[0]).(*nixparse.ListExpr); ok {
						collect(innerList.Elems)
						continue
					}
				}
				flattened = append(flattened, strings.TrimSpace(a.file.Slice(el.GetSpan())))
			}
		}
		collect(lst.Elems)
		mkMergeHead := strings.TrimSpace(a.file.Slice(app.Fn.GetSpan()))
		repl := a.maybeWrapExpr(fmt.Sprintf("%s [ %s ]", mkMergeHead, strings.Join(flattened, " ")))
		a.emit("PERF084", app.Span,
			"Nested `lib.mkMerge` inside `lib.mkMerge [ ... ]` allocates redundant module merge wrapper layers.",
			fmt.Sprintf("Flatten into a single `%s`: `%s`.", mkMergeHead, repl),
			&Fix{
				Title: "Flatten nested `lib.mkMerge` lists",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// Pattern 2: Multiple plain non-recursive attrset literals with provably disjoint single-segment static keys.
	seenKeys := make(map[string]bool)
	var bindingTexts []string
	for _, el := range lst.Elems {
		as, ok := nixparse.UnwrapParen(el).(*nixparse.AttrSetExpr)
		if !ok || as.Rec || as.Legacy || len(as.Bindings) == 0 {
			return
		}
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				return
			}
			key := ab.Path[0].Static
			if key == "" || key == "_type" || seenKeys[key] {
				return
			}
			seenKeys[key] = true
			bindingTexts = append(bindingTexts, strings.TrimSpace(a.file.Slice(ab.Span)))
		}
	}
	repl := "{ " + strings.Join(bindingTexts, " ") + " }"
	a.emit("PERF084", app.Span,
		fmt.Sprintf("`lib.mkMerge` over %d plain attrsets with disjoint top-level keys runs unnecessary multi-layer module merging.", len(lst.Elems)),
		fmt.Sprintf("Combine into a single attrset literal: `%s`.", repl),
		&Fix{
			Title: "Merge disjoint static attrsets in `lib.mkMerge` into one attrset",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// isProvablyNonAttrSetExpr returns true when e can NEVER evaluate to an attrset.
func isProvablyNonAttrSetExpr(e nixparse.Expr) bool {
	switch u := nixparse.UnwrapParen(e).(type) {
	case *nixparse.StringExpr, *nixparse.IntLit, *nixparse.FloatLit,
		*nixparse.ListExpr, *nixparse.PathExpr, *nixparse.LambdaExpr:
		return true
	case *nixparse.Ident:
		return u.Name == "true" || u.Name == "false" || u.Name == "null"
	case *nixparse.UnaryExpr:
		return u.Op == nixparse.TokNot || u.Op == nixparse.TokMinus
	case *nixparse.BinaryExpr:
		switch u.Op {
		case nixparse.TokPlus, nixparse.TokMinus, nixparse.TokStar, nixparse.TokSlash,
			nixparse.TokConcat, nixparse.TokEq, nixparse.TokNeq,
			nixparse.TokLt, nixparse.TokLeq, nixparse.TokGt, nixparse.TokGeq,
			nixparse.TokAndAnd, nixparse.TokOrOr, nixparse.TokArrow:
			return true
		}
	case *nixparse.HasAttrExpr:
		return true
	case *nixparse.AppExpr:
		fn, _ := nixparse.FlattenApp(u)
		if p, ok := nixparse.StaticCallPath(fn); ok {
			switch shortFnName(p) {
			case "toString", "stringLength", "length", "elem", "any", "all", "hasAttr",
				"isString", "isInt", "isBool", "isList", "isAttrs", "isNull", "isFunction", "isPath",
				"concatStringsSep", "concatStrings", "concatLists", "concatMap", "map", "filter", "attrNames", "attrValues",
				"toJSON", "readFile", "pathExists", "optional", "optionals", "optionalString":
				return true
			}
		}
	}
	return false
}

// PERF085: `lib.recursiveUpdate lhs { shallow_non_attrset_rhs }` -> `lhs // { ... }` (or `lhs` when RHS is `{}`).
func (a *analyzer) checkRecursiveUpdateShallowRHS(app *nixparse.AppExpr, lhs, rhs nixparse.Expr) {
	if isEmptyAttrSet(lhs) {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(rhs.GetSpan())))
		a.emit("PERF085", app.Span,
			"`lib.recursiveUpdate { } rhs` performs a pure-Nix recursive merge with an empty left attrset.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `lib.recursiveUpdate { } ...`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	as, ok := nixparse.UnwrapParen(rhs).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy {
		return
	}
	if len(as.Bindings) == 0 {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(lhs.GetSpan())))
		a.emit("PERF085", app.Span,
			"`lib.recursiveUpdate lhs { }` performs a pure-Nix recursive merge with an empty attrset.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `lib.recursiveUpdate ... { }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			return
		}
		if !isProvablyNonAttrSetExpr(ab.Value) {
			return
		}
	}
	lhsSrc := formatAsUpdateOperand(a.file, lhs)
	rhsSrc := strings.TrimSpace(a.file.Slice(rhs.GetSpan()))
	repl := a.maybeWrapCompound(fmt.Sprintf("%s // %s", lhsSrc, rhsSrc), false)
	a.emit("PERF085", app.Span,
		"`lib.recursiveUpdate` with a shallow non-attrset RHS runs pure-Nix recursion where native C++ `//` is identical.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace shallow `lib.recursiveUpdate` with `//`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

const largeStaticElemThreshold = 12

// PERF086 (auto-fixable form): `builtins.filter/any/all (x: builtins.elem x [ >=12 static strings ]) xs`
// -> `(let __nixperfSet = { ... }; in builtins.filter (x: builtins.isString x && (__nixperfSet ? ${x})) xs)`
// Returns true if handled so inner checkElemLargeStaticListInLoop does not double-emit.
func (a *analyzer) checkLoopDirectLargeStaticElem(app *nixparse.AppExpr, fnName string, predArg, listArg nixparse.Expr) bool {
	lam, ok := nixparse.UnwrapParen(predArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return false
	}
	body := nixparse.UnwrapParen(lam.Body)
	negated := false
	if un, ok := body.(*nixparse.UnaryExpr); ok && un.Op == nixparse.TokNot {
		negated = true
		body = nixparse.UnwrapParen(un.Expr)
	}
	_, elemArgs, ok := matchCall(body, "elem")
	if !ok || len(elemArgs) != 2 {
		return false
	}
	if !isIdentNamed(elemArgs[0], lam.Param) {
		return false
	}
	strs, ok := extractLargeStaticStringList(elemArgs[1], largeStaticElemThreshold)
	if !ok {
		return false
	}

	setVar := "__nixperfSet"
	if lam.Param == setVar || usesIdent(listArg, setVar) {
		setVar = "__nixperfLookupSet"
	}
	var entries []string
	seen := make(map[string]bool, len(strs))
	for _, s := range strs {
		if seen[s] {
			continue
		}
		seen[s] = true
		entries = append(entries, fmt.Sprintf("%s = true;", formatNixAttrKey(s)))
	}
	checkExpr := fmt.Sprintf("builtins.isString %s && (%s ? ${%s})", lam.Param, setVar, lam.Param)
	if negated {
		checkExpr = fmt.Sprintf("!(%s)", checkExpr)
	}
	short := shortFnName(fnName)
	core := fmt.Sprintf("let %s = { %s }; in builtins.%s (%s: %s) %s",
		setVar, strings.Join(entries, " "), short, lam.Param, checkExpr, formatAsArg(a.file, listArg))
	repl := "(" + core + ")"
	a.emit("PERF086", app.Span,
		fmt.Sprintf("`elem %s [ ... ]` scans a %d-element static string list linearly on every iteration of `%s`.", lam.Param, len(strs), short),
		"Hoist a static attrset lookup table outside the loop for O(log m) C++ binary search (`set ? ${x}`).",
		&Fix{
			Title: fmt.Sprintf("Hoist %d-key attrset lookup table outside `%s`", len(seen), short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF086 (advisory form): `builtins.elem x [ >=12 static strings ]` buried inside a loop body.
func (a *analyzer) checkElemLargeStaticListInLoop(app *nixparse.AppExpr, haystack nixparse.Expr) {
	if a.loopDepth == 0 {
		return
	}
	strs, ok := extractLargeStaticStringList(haystack, largeStaticElemThreshold)
	if !ok {
		return
	}
	// Skip if directly handled by checkLoopDirectLargeStaticElem on the enclosing filter/any/all!
	if a.isDirectBodyOfFilterAnyAll(app) {
		return
	}
	a.emit("PERF086", app.Span,
		fmt.Sprintf("`elem` inside a loop linearly scans a %d-element static string list on every iteration.", len(strs)),
		"Hoist a static attrset `let allowed = { \"a\" = true; ... }; in` outside the loop and test `builtins.isString x && (allowed ? ${x})` (do not inline the attrset inside the lambda).",
		nil)
}

func (a *analyzer) isDirectBodyOfFilterAnyAll(elemApp *nixparse.AppExpr) bool {
	// Walk up past ParenExpr and optional UnaryExpr(!) to LambdaExpr, then check parent AppExpr.
	idx := len(a.parents) - 1
	for idx >= 0 {
		if _, isParen := a.parents[idx].(*nixparse.ParenExpr); isParen {
			idx--
			continue
		}
		if un, isUn := a.parents[idx].(*nixparse.UnaryExpr); isUn && un.Op == nixparse.TokNot {
			idx--
			continue
		}
		break
	}
	if idx < 1 {
		return false
	}
	lam, ok := a.parents[idx].(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" || lam.Param == "_" {
		return false
	}
	idx--
	for idx >= 0 {
		if _, isParen := a.parents[idx].(*nixparse.ParenExpr); isParen {
			idx--
			continue
		}
		break
	}
	// Enclosing AppExpr could be `(filter lam)` whose parent is `(filter lam) xs`.
	for idx >= 0 {
		if pApp, ok := a.parents[idx].(*nixparse.AppExpr); ok {
			fn, args := nixparse.FlattenApp(pApp)
			if fnName, ok := nixparse.StaticCallPath(fn); ok && len(args) == 2 &&
				(isBuiltinOrLib(fnName, "filter") || isBuiltinOrLib(fnName, "any") || isBuiltinOrLib(fnName, "all")) {
				if nixparse.UnwrapParen(args[0]) == lam {
					return true
				}
			}
			idx--
			continue
		}
		break
	}
	return false
}

func extractLargeStaticStringList(e nixparse.Expr, minLen int) ([]string, bool) {
	lst, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) < minLen {
		return nil, false
	}
	out := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		se, ok := nixparse.UnwrapParen(el).(*nixparse.StringExpr)
		if !ok || se.Indented {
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

func formatNixAttrKey(s string) string {
	// Quote safely as a Nix string literal attr key.
	var b strings.Builder
	b.WriteByte('"')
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
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// PERF087: Unbounded recursive attrset walk (`mapAttrsRecursive` / `filterAttrsRecursive` / `collect`) on `pkgs`/`nixpkgs`/`final`/`prev`.
func (a *analyzer) checkUnboundedRecursiveAttrsetWalk(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	short := shortFnName(fnName)
	var target nixparse.Expr
	switch short {
	case "mapAttrsRecursive", "filterAttrsRecursive", "collect":
		if len(args) != 2 {
			return
		}
		target = args[1]
	default:
		return
	}
	tp, ok := nixparse.StaticCallPath(target)
	if !ok {
		return
	}
	base := shortFnName(tp)
	if base != "pkgs" && base != "nixpkgs" && base != "final" && base != "prev" && base != "super" && base != "self" {
		return
	}
	a.emit("PERF087", app.Span,
		fmt.Sprintf("`%s` on `%s` recursively descends into every package set and derivation attribute without stopping at derivations.", fnName, tp),
		"Use `lib.mapAttrsRecursiveCond (as: !(lib.isDerivation as))` or narrow to a specific sub-attrset to avoid catastrophic recursion and OOM.",
		nil)
}

// PERF088: Expensive pure-Nix parsing/allocation inside `builtins.sort` comparator.
func (a *analyzer) checkExpensiveSortComparator(app *nixparse.AppExpr, compArg nixparse.Expr) {
	p1, p2, body, ok := extractTwoArgLambda(compArg)
	if !ok {
		return
	}
	_ = p1
	_ = p2
	expensiveFn := ""
	nixparse.Walk(body, func(node nixparse.Expr) bool {
		if expensiveFn != "" {
			return false
		}
		call, ok := node.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, _ := nixparse.FlattenApp(call)
		p, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return true
		}
		switch shortFnName(p) {
		case "splitString", "split", "match", "toLower", "toUpper", "replaceStrings", "readFile", "fromJSON", "fromTOML":
			expensiveFn = p
			return false
		}
		return true
	})
	if expensiveFn != "" {
		a.emit("PERF088", app.Span,
			fmt.Sprintf("`builtins.sort` comparator invokes `%s` on every comparison (O(n log n) repeated work).", expensiveFn),
			"Use a Schwarzian transform: precompute keys once with `builtins.map (v: { inherit v; k = ...; }) xs`, sort by `a.k < b.k`, then map `x: x.v`.",
			nil)
	}
}
