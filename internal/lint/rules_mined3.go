package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// formatAsUpdateOperand formats an expression safely as an operand of `//`.
// In Nix, `//` binds looser than AppExpr/SelectExpr/UnaryExpr and tighter than `==`/`&&`/`||`/`if`/`let`/`with`/lambda.
func formatAsUpdateOperand(f *nixparse.File, e nixparse.Expr) string {
	raw := strings.TrimSpace(f.Slice(e.GetSpan()))
	switch x := e.(type) {
	case *nixparse.Ident, *nixparse.AttrSetExpr, *nixparse.ParenExpr, *nixparse.AppExpr:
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

func isNonNegIntLit(e nixparse.Expr) (int, bool) {
	il, ok := nixparse.UnwrapParen(e).(*nixparse.IntLit)
	if !ok {
		return 0, false
	}
	v, err := strconv.Atoi(il.Raw)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// PERF059: `head (tail xs)` -> `builtins.elemAt xs 1`, `head (drop n xs)` -> `builtins.elemAt xs n`,
// `elemAt (drop n xs) m` -> `builtins.elemAt xs (n + m)`, `last (reverseList xs)` -> `builtins.head xs`.
func (a *analyzer) checkHeadOfTailOrDrop(app *nixparse.AppExpr, arg nixparse.Expr) {
	// Case 1: `head (tail xs)` -> `builtins.elemAt xs 1`
	if _, tArgs, ok := matchCall(arg, "tail"); ok && len(tArgs) == 1 {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s 1", formatAsArg(a.file, tArgs[0])))
		a.emit("PERF059", app.Span,
			"`head (tail xs)` copies the entire N-1 element list via `tail` just to read index 1.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			&Fix{
				Title: "Replace `head (tail xs)` with `builtins.elemAt xs 1`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	// Case 2: `head (lib.drop n xs)` -> `builtins.elemAt xs n`
	if _, dArgs, ok := matchCall(arg, "drop"); ok && len(dArgs) == 2 {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s %s",
			formatAsArg(a.file, dArgs[1]), formatAsArg(a.file, dArgs[0])))
		var fix *Fix
		// Safe only when n is a non-negative int literal (`drop (-1) xs` returns `xs` whereas `elemAt xs (-1)` throws).
		if _, ok := isNonNegIntLit(dArgs[0]); ok {
			fix = &Fix{
				Title: "Replace `head (drop n xs)` with `builtins.elemAt xs n`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF059", app.Span,
			"`head (drop n xs)` slices and copies the remaining list in pure Nix just to read element `n`.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			fix)
		return
	}
	// Case 3: `head (lib.take n xs)` with static n >= 1 -> `builtins.head xs`
	if _, tkArgs, ok := matchCall(arg, "take"); ok && len(tkArgs) == 2 {
		if n, ok := isNonNegIntLit(tkArgs[0]); ok && n >= 1 {
			repl := a.maybeWrapExpr("builtins.head " + formatAsArg(a.file, tkArgs[1]))
			a.emit("PERF059", app.Span,
				"`head (lib.take n xs)` allocates a sliced prefix list in pure Nix just to read the first element.",
				fmt.Sprintf("Replace with O(1) `%s`.", repl),
				&Fix{
					Title: "Replace `head (take n xs)` with `builtins.head xs`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

func (a *analyzer) checkLastOfReverseList(app *nixparse.AppExpr, arg nixparse.Expr) {
	if _, rArgs, ok := matchCall(arg, "reverseList"); ok && len(rArgs) == 1 {
		repl := a.maybeWrapExpr("builtins.head " + formatAsArg(a.file, rArgs[0]))
		a.emit("PERF059", app.Span,
			"`last (reverseList xs)` allocates a full reversed copy just to read the first element.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			&Fix{
				Title: "Replace `last (reverseList xs)` with `builtins.head xs`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

func (a *analyzer) checkElemAtOfDrop(app *nixparse.AppExpr, listArg, idxArg nixparse.Expr) {
	if _, dArgs, ok := matchCall(listArg, "drop"); ok && len(dArgs) == 2 {
		n, okN := isNonNegIntLit(dArgs[0])
		m, okM := isNonNegIntLit(idxArg)
		var repl string
		var fix *Fix
		if okN && okM {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s %d", formatAsArg(a.file, dArgs[1]), n+m))
			fix = &Fix{
				Title: "Replace `elemAt (drop n xs) m` with `builtins.elemAt xs (n + m)`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		} else {
			repl = a.maybeWrapExpr(fmt.Sprintf("builtins.elemAt %s (%s + %s)",
				formatAsArg(a.file, dArgs[1]), formatAsArg(a.file, dArgs[0]), formatAsArg(a.file, idxArg)))
		}
		a.emit("PERF059", app.Span,
			"`elemAt (drop n xs) m` allocates a sliced copy in pure Nix just to read a single element.",
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			fix)
	}
}

// PERF060: `filter pred (lib.unique xs)` -> `lib.unique (builtins.filter pred xs)`.
func (a *analyzer) checkFilterOfUnique(app *nixparse.AppExpr, predArg, listArg nixparse.Expr) {
	uniqFn, uArgs, ok := matchCall(listArg, "unique")
	if !ok || len(uArgs) != 1 {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%s (builtins.filter %s %s)",
		uniqFn, formatAsArg(a.file, predArg), formatAsArg(a.file, uArgs[0])))
	a.emit("PERF060", app.Span,
		"`filter pred (unique xs)` runs O(n^2) `unique` before shrinking the list with O(n) `filter`.",
		fmt.Sprintf("Filter first before deduplicating: `%s`.", repl),
		&Fix{
			Title: "Move `builtins.filter` inside `unique` to shrink input before O(n^2) deduplication",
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

// PERF062: `lib.imap0 (_: v: body) xs` / `lib.imap1 (_: v: body) xs` -> `builtins.map (v: body) xs`.
func (a *analyzer) checkImapUnusedIndex(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, idxParam) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s",
		valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, listArg)))
	a.emit("PERF062", app.Span,
		"`imap0`/`imap1` ignores the index parameter, incurring pure-Nix `genList` + `elemAt` overhead instead of `builtins.map`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace index-ignoring `imap0`/`imap1` with `builtins.map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkIfilterUnusedIndex(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, idxParam) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s) %s",
		valParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, listArg)))
	a.emit("PERF062", app.Span,
		"`lib.ifilter0` ignores the index parameter, allocating 3 intermediate lists instead of C++ `builtins.filter`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace index-ignoring `lib.ifilter0` with `builtins.filter`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkConcatImapStringsUnusedIndex(app *nixparse.AppExpr, sepArg, fnArg, listArg nixparse.Expr) {
	idxParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok || usesIdent(body, idxParam) {
		return
	}
	sepText := `""`
	if sepArg != nil {
		sepText = formatAsArg(a.file, sepArg)
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatStringsSep %s (builtins.map (%s: %s) %s)",
		sepText, valParam, strings.TrimSpace(a.file.Slice(body.GetSpan())), formatAsArg(a.file, listArg)))
	a.emit("PERF062", app.Span,
		"`concatImapStrings`/`concatImapStringsSep` ignores the index parameter, incurring pure-Nix `imap1` overhead.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace index-ignoring `concatImapStrings*` with `builtins.concatStringsSep` + `builtins.map`",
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

// PERF064: `lib.remove val xs` -> `builtins.filter (x: x != val) xs`.
func (a *analyzer) checkLibRemove(app *nixparse.AppExpr, valArg, listArg nixparse.Expr) {
	fv := freeVars(valArg)
	p := freshParam("x", fv)
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.filter (%s: %s != %s) %s",
		p, p, formatAsEqOperand(a.file, valArg), formatAsArg(a.file, listArg)))
	a.emit("PERF064", app.Span,
		"`lib.remove` wraps `builtins.filter` in a curried pure-Nix function, adding thunk overhead.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.remove` with direct `builtins.filter`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF065: repeated `builtins.readFile` / `builtins.readDir` / `lib.importJSON` / `lib.importTOML`
// on the exact same static path in one file.
func (a *analyzer) checkRepeatedReadFile(app *nixparse.AppExpr, fnName string, pathArg nixparse.Expr) {
	p, ok := nixparse.UnwrapParen(pathArg).(*nixparse.PathExpr)
	if !ok {
		return
	}
	lit, static := p.StaticPath()
	if !static {
		return
	}
	if a.staticReadFiles == nil {
		a.staticReadFiles = make(map[string]int)
	}
	key := shortFnName(fnName) + ":" + lit
	a.staticReadFiles[key]++
	if a.staticReadFiles[key] >= 2 {
		a.emit("PERF065", app.Span,
			fmt.Sprintf("`%s %s` is called multiple times on the same static path in this file.", fnName, lit),
			fmt.Sprintf("Hoist `%s %s` into a shared `let` binding.", fnName, lit),
			nil)
	}
}

// PERF066: `lib.overrideExisting a b` -> `a // builtins.intersectAttrs a b`.
func (a *analyzer) checkOverrideExisting(app *nixparse.AppExpr, baseArg, overArg nixparse.Expr) {
	_, isSimpleBase := nixparse.StaticCallPath(baseArg)
	var repl string
	var fix *Fix
	if isSimpleBase {
		baseStr := formatAsArg(a.file, baseArg)
		repl = a.maybeWrapCompound(fmt.Sprintf("%s // builtins.intersectAttrs %s %s",
			baseStr, baseStr, formatAsArg(a.file, overArg)), true)
		fix = &Fix{
			Title: "Replace `lib.overrideExisting` with `a // builtins.intersectAttrs a b`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	} else {
		repl = fmt.Sprintf("let base = %s; in base // builtins.intersectAttrs base %s",
			strings.TrimSpace(a.file.Slice(baseArg.GetSpan())), formatAsArg(a.file, overArg))
	}
	a.emit("PERF066", app.Span,
		"`lib.overrideExisting` runs pure-Nix `mapAttrs` lookup per key instead of native `builtins.intersectAttrs` + `//`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		fix)
}

// PERF016 enhancement: `builtins.path { path = ./.; ... }` without a `filter` binding.
func (a *analyzer) checkBuiltinsPathUnfilteredRoot(app *nixparse.AppExpr, arg nixparse.Expr) {
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok {
		return
	}
	hasRoot, hasFilter := false, false
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				if nb.Path[0].Static == "path" {
					if pe, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
						if lit, static := pe.StaticPath(); static && isRootOrParentPath(lit) {
							hasRoot = true
						}
					}
				} else if nb.Path[0].Static == "filter" {
					hasFilter = true
				}
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == "filter" {
					hasFilter = true
				}
			}
		}
	}
	if hasRoot && !hasFilter {
		a.emit("PERF016", app.Span,
			"`builtins.path { path = ./. }` without a `filter` copies the entire working tree into the Nix store.",
			"Add a `filter = ...;` predicate or use `lib.fileset.toSource` / `lib.cleanSource ./.`.",
			nil)
	}
}
