package lint

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func isNixIdentBare(s string) bool {
	if s == "" {
		return false
	}
	switch s {
	case "assert", "else", "if", "in", "inherit", "let", "or", "rec", "then", "with":
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isNum := c >= '0' && c <= '9'
		if i == 0 {
			if !isAlpha {
				return false
			}
		} else {
			if !isAlpha && !isNum && c != '\'' && c != '-' {
				return false
			}
		}
	}
	return true
}

func formatInheritAttr(name string) string {
	if isNixIdentBare(name) {
		return name
	}
	escaped := strings.ReplaceAll(name, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `${`, `\${`)
	return `"` + escaped + `"`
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

// PERF114: Redundant non-empty guard in `lib.optionals`/`optionalString`/`optionalAttrs`:
//   - `optionals (xs != []) xs` -> `xs`
//   - `optionals (xs != []) (map/filter/concatMap f xs)` -> `map/filter/concatMap f xs`
//   - `optionalString (s != "") s` -> `s`
//   - `optionalString (xs != []) (concatStringsSep sep xs)` -> `concatStringsSep sep xs`
//   - `optionalAttrs (s != {}) s` -> `s`
func (a *analyzer) checkRedundantNonEmptyOptional(app *nixparse.AppExpr, short string, condArg, bodyArg nixparse.Expr) bool {
	b, ok := nixparse.UnwrapParen(condArg).(*nixparse.BinaryExpr)
	if !ok || b.Op != nixparse.TokNeq {
		return false
	}
	var checkedExpr nixparse.Expr
	var emptyKind string
	checkEmpty := func(e nixparse.Expr) string {
		u := nixparse.UnwrapParen(e)
		switch n := u.(type) {
		case *nixparse.ListExpr:
			if len(n.Elems) == 0 {
				return "list"
			}
		case *nixparse.StringExpr:
			if v, ok := n.StaticString(); ok && v == "" {
				return "string"
			}
		case *nixparse.AttrSetExpr:
			if !n.Rec && !n.Legacy && len(n.Bindings) == 0 {
				return "attrs"
			}
		}
		return ""
	}
	if k := checkEmpty(b.Right); k != "" {
		checkedExpr, emptyKind = b.Left, k
	} else if k := checkEmpty(b.Left); k != "" {
		checkedExpr, emptyKind = b.Right, k
	} else {
		return false
	}
	checkedPath, ok := nixparse.StaticCallPath(checkedExpr)
	if !ok {
		return false
	}

	body := nixparse.UnwrapParen(bodyArg)
	matched := false
	switch short {
	case "optionals":
		if emptyKind != "list" {
			return false
		}
		if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
			matched = true
		} else if bApp, ok := body.(*nixparse.AppExpr); ok {
			bfn, bArgs := nixparse.FlattenApp(bApp)
			if bfnName, ok := nixparse.StaticCallPath(bfn); ok && len(bArgs) == 2 {
				bs := shortFnName(bfnName)
				if bs == "map" || bs == "filter" || bs == "concatMap" {
					if lp, ok := nixparse.StaticCallPath(bArgs[1]); ok && lp == checkedPath {
						matched = true
					}
				}
			}
		}
	case "optionalString":
		if emptyKind == "string" {
			if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
				matched = true
			}
		} else if emptyKind == "list" {
			if bApp, ok := body.(*nixparse.AppExpr); ok {
				bfn, bArgs := nixparse.FlattenApp(bApp)
				if bfnName, ok := nixparse.StaticCallPath(bfn); ok {
					bs := shortFnName(bfnName)
					if bs == "concatStringsSep" && len(bArgs) == 2 {
						if lp, ok := nixparse.StaticCallPath(bArgs[1]); ok && lp == checkedPath {
							matched = true
						}
					} else if bs == "concatStrings" && len(bArgs) == 1 {
						if lp, ok := nixparse.StaticCallPath(bArgs[0]); ok && lp == checkedPath {
							matched = true
						}
					}
				}
			}
		}
	case "optionalAttrs":
		if emptyKind == "attrs" {
			if bp, ok := nixparse.StaticCallPath(body); ok && bp == checkedPath {
				matched = true
			}
		}
	}
	if !matched {
		return false
	}

	repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(body.GetSpan())))
	a.emit("PERF114", app.Span,
		fmt.Sprintf("Redundant non-empty guard in `%s`: the body already evaluates to the empty value when `%s` is empty.", short, checkedPath),
		fmt.Sprintf("Remove the redundant `%s` wrapper: `%s`.", short, repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` non-empty guard", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF115: `builtins.foldl' (a: b: a + b) 0 xs` -> `builtins.foldl' builtins.add 0 xs` (and `*` -> `builtins.mul`).
func (a *analyzer) checkFoldlLambdaArith(app *nixparse.AppExpr, fnName string, opArg, initArg nixparse.Expr) {
	short := shortFnName(fnName)
	if short != "foldl'" {
		return
	}
	aParam, bParam, body, ok := extractTwoArgLambda(opArg)
	if !ok || aParam == bParam || aParam == "_" || bParam == "_" {
		return
	}
	bn, ok := nixparse.UnwrapParen(body).(*nixparse.BinaryExpr)
	if !ok || (bn.Op != nixparse.TokPlus && bn.Op != nixparse.TokStar) {
		return
	}
	sameOrder := isIdentNamed(bn.Left, aParam) && isIdentNamed(bn.Right, bParam)
	swapOrder := isIdentNamed(bn.Left, bParam) && isIdentNamed(bn.Right, aParam)
	if !sameOrder && !swapOrder {
		return
	}
	builtinOp := "builtins.mul"
	if bn.Op == nixparse.TokPlus {
		// `+` is overloaded for strings and paths, so require an integer or float initial accumulator.
		switch nixparse.UnwrapParen(initArg).(type) {
		case *nixparse.IntLit, *nixparse.FloatLit:
		default:
			return
		}
		builtinOp = "builtins.add"
	}
	a.emit("PERF115", opArg.GetSpan(),
		fmt.Sprintf("`foldl'` with arithmetic lambda allocates two closure `Env` frames per element instead of using C++ `%s` directly.", builtinOp),
		fmt.Sprintf("Pass `%s` directly to `builtins.foldl'`.", builtinOp),
		&Fix{
			Title: fmt.Sprintf("Replace arithmetic fold lambda with `%s`", builtinOp),
			Safe:  true,
			Edits: []TextEdit{{Start: opArg.GetSpan().Start, End: opArg.GetSpan().End, Replacement: builtinOp}},
		})
}

func formatForBoolAnd(f *nixparse.File, e nixparse.Expr) string {
	u := nixparse.UnwrapParen(e)
	txt := strings.TrimSpace(f.Slice(u.GetSpan()))
	switch n := u.(type) {
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokOrOr || n.Op == nixparse.TokArrow {
			return "(" + txt + ")"
		}
		return txt
	case *nixparse.IfExpr, *nixparse.LetExpr, *nixparse.WithExpr, *nixparse.AssertExpr, *nixparse.LambdaExpr:
		return "(" + txt + ")"
	}
	return txt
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
		attrs = append(attrs, formatInheritAttr(val))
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

// PERF119: `lib.replaceString a b s` -> `builtins.replaceStrings [ a ] [ b ] s`
// (and fuses safe chained `lib.replaceString c d (lib.replaceString a b s)`).
func (a *analyzer) checkLibReplaceString(app *nixparse.AppExpr, fromArg, toArg, strArg nixparse.Expr) {
	// Skip inner call when parent is an outer fusable `lib.replaceString` so edits never overlap.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, "replaceString"); ok && len(pArgs) == 3 &&
			(pFn == "lib.replaceString" || pFn == "lib.strings.replaceString" || pFn == "strings.replaceString" || pFn == "replaceString") &&
			nixparse.UnwrapParen(pArgs[2]) == app {
			return
		}
	}
	// Check chained `replaceString from2 to2 (replaceString from1 to1 s)`.
	if iFn, iArgs, ok := matchCall(strArg, "replaceString"); ok && len(iArgs) == 3 &&
		(iFn == "lib.replaceString" || iFn == "lib.strings.replaceString" || iFn == "strings.replaceString" || iFn == "replaceString") {
		f1s, ok1 := staticStringOf(iArgs[0])
		t1s, ok2 := staticStringOf(iArgs[1])
		f2s, ok3 := staticStringOf(fromArg)
		if ok1 && ok2 && ok3 && f1s != "" && f2s != "" && f1s != f2s && !strings.Contains(t1s, f2s) && !strings.Contains(f2s, f1s) && !strings.Contains(f1s, f2s) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.replaceStrings [ %s %s ] [ %s %s ] %s",
				formatAsArg(a.file, iArgs[0]), formatAsArg(a.file, fromArg),
				formatAsArg(a.file, iArgs[1]), formatAsArg(a.file, toArg),
				formatAsArg(a.file, iArgs[2])))
			a.emit("PERF119", app.Span,
				"Chained `lib.replaceString` calls allocate intermediate strings and wrap `builtins.replaceStrings` in pure-Nix curried closures.",
				fmt.Sprintf("Fuse into one C++ call: `%s`.", repl),
				&Fix{
					Title: "Fuse chained `lib.replaceString` into a single `builtins.replaceStrings`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.replaceStrings [ %s ] [ %s ] %s",
		formatAsArg(a.file, fromArg), formatAsArg(a.file, toArg), formatAsArg(a.file, strArg)))
	a.emit("PERF119", app.Span,
		"`lib.replaceString` wraps `builtins.replaceStrings` in a curried pure-Nix closure allocating two singleton lists per call.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.replaceString` with `builtins.replaceStrings`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func staticStringOf(e nixparse.Expr) (string, bool) {
	st, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return "", false
	}
	return st.StaticString()
}

// PERF120: `lib.singleton x` -> `[ x ]`.
func (a *analyzer) checkLibSingleton(app *nixparse.AppExpr, fnName string, elemArg nixparse.Expr) {
	if fnName == "singleton" && a.withDepth == 0 {
		return
	}
	repl := "[ " + formatAsArg(a.file, elemArg) + " ]"
	a.emit("PERF120", app.Span,
		"`lib.singleton x` invokes a pure-Nix function call and closure `Env` instead of a native list literal.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.singleton x` with `[ x ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF121: `head (splitString sep s)` / `elemAt (splitString sep s) 0` / `last (splitString sep s)`.
func (a *analyzer) checkHeadOrLastOfSplitString(app *nixparse.AppExpr, kind string, args []nixparse.Expr) {
	var splitArg nixparse.Expr
	switch kind {
	case "head", "last":
		if len(args) != 1 {
			return
		}
		splitArg = args[0]
	case "elemAt":
		if len(args) != 2 {
			return
		}
		if _, isInt := nixparse.UnwrapParen(args[1]).(*nixparse.IntLit); !isInt {
			return
		}
		splitArg = args[0]
	default:
		return
	}
	_, spArgs, ok := matchCall(splitArg, "splitString")
	if !ok || len(spArgs) != 2 {
		return
	}
	a.emit("PERF121", app.Span,
		fmt.Sprintf("`%s (lib.splitString ...)` runs C++ `builtins.split` (two full regex passes) and allocates every split token just to extract one segment.", kind),
		"In hot code, extract the prefix/suffix with a single-pass `builtins.match` regex (82%–97% fewer GC allocations).",
		nil)
}

// PERF122: Legacy regex/glob source filters (`sourceByRegex`, `sourceByGlobs`, `sourceFilesBySuffices`, stacked `filterSource`/`cleanSourceWith`).
func (a *analyzer) checkLegacySourceFilter(app *nixparse.AppExpr, short string, args []nixparse.Expr) {
	switch short {
	case "sourceByRegex", "sourceByGlobs", "sourceFilesBySuffices":
		if len(args) < 2 {
			return
		}
		a.emit("PERF122", app.Span,
			fmt.Sprintf("`lib.%s` runs pure-Nix per-file regex/glob filtering across the entire tree (including `.git` / build dirs) during evaluation.", short),
			"Migrate to `lib.fileset.toSource` for declarative single-pass source filtering with zero per-file regex overhead.",
			nil)
	case "filterSource", "cleanSourceWith":
		if len(args) < 1 {
			return
		}
		last := args[len(args)-1]
		if _, _, ok := matchCall(last, "filterSource"); ok {
			a.emit("PERF122", app.Span,
				"Stacked `filterSource` calls walk and copy the source tree into `/nix/store` multiple times.",
				"Combine filter predicates into one pass or use `lib.fileset.toSource`.",
				nil)
		} else if _, _, ok := matchCall(last, "cleanSourceWith"); ok {
			a.emit("PERF122", app.Span,
				"Stacked `lib.cleanSourceWith` calls layer pure-Nix filter closures per file across the source tree.",
				"Combine filters into a single `lib.fileset.toSource` call.",
				nil)
		}
	}
}

var wrapPrefixRe = regexp.MustCompile(`--(?:prefix|suffix)\s+([A-Za-z_][A-Za-z0-9_]*)`)

// PERF123: `wrapProgram` / `makeWrapper` with >=4 repeated `--prefix`/`--suffix` on the same env var (NixOS/nixpkgs#225871).
func (a *analyzer) checkWrapProgramRepeatedPrefix(s *nixparse.StringExpr) {
	raw := a.file.Slice(s.Span)
	if !strings.Contains(raw, "wrapProgram") && !strings.Contains(raw, "makeWrapper") {
		return
	}
	if !strings.Contains(raw, "--prefix") && !strings.Contains(raw, "--suffix") {
		return
	}
	matches := wrapPrefixRe.FindAllStringSubmatch(raw, -1)
	if len(matches) < 4 {
		return
	}
	counts := make(map[string]int)
	maxVar := ""
	maxCnt := 0
	for _, m := range matches {
		v := m[1]
		counts[v]++
		if counts[v] > maxCnt {
			maxCnt = counts[v]
			maxVar = v
		}
	}
	if maxCnt >= 4 {
		a.emit("PERF123", s.Span,
			fmt.Sprintf("`wrapProgram`/`makeWrapper` repeats `--prefix`/`--suffix %s` %d times, generating quadratic shell-string wrapper overhead on every program launch (NixOS/nixpkgs#225871).", maxVar, maxCnt),
			fmt.Sprintf("Pre-concatenate paths once with `lib.makeBinPath` / `lib.makeSearchPath` and pass a single `--prefix %s` flag.", maxVar),
			nil)
	}
}

// PERF124: `lib.stringAsChars` allocates N 1-byte substrings and thunks instead of `builtins.replaceStrings`.
func (a *analyzer) checkLibStringAsChars(app *nixparse.AppExpr, fnName string) {
	if fnName == "stringAsChars" && a.withDepth == 0 {
		return
	}
	a.emit("PERF124", app.Span,
		"`lib.stringAsChars` splits a string into N single-character substrings and runs a Nix lambda per character.",
		"Use C++ `builtins.replaceStrings` for character/substring substitution or `builtins.split` for regex tokenization (95%–99.6% fewer GC allocations).",
		nil)
}
