package lint

// String, regex, version, escaping, and path-string lint rules.

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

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

// PERF138: `lib.concatLines (map (x: "...") xs)` -> `builtins.concatStringsSep "" (builtins.map (x: "...\n") xs)`.
func (a *analyzer) checkConcatLinesOfMapString(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, mapArgs, ok := matchCall(arg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	lam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	se, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.StringExpr)
	if !ok || se.Indented {
		return
	}
	rawStr := a.file.Slice(se.Span)
	if len(rawStr) < 2 || rawStr[0] != '"' || rawStr[len(rawStr)-1] != '"' {
		return
	}
	withNL := rawStr[:len(rawStr)-1] + `\n"`
	repl := a.maybeWrapExpr(fmt.Sprintf(`builtins.concatStringsSep "" (builtins.map (%s: %s) %s)`,
		lam.Param, withNL, formatAsArg(a.file, mapArgs[1])))
	a.emit("PERF138", app.Span,
		"`lib.concatLines (map (x: \"...\") xs)` runs two `map` passes (mapping strings, then appending `\"\\n\"` to each) instead of a single `builtins.map`.",
		fmt.Sprintf("Fuse into one pass: `%s`.", repl),
		&Fix{
			Title: "Fuse `lib.concatLines (map ...)` into single-pass `builtins.concatStringsSep \"\"`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func formatSplitStringResult(sep, s string) string {
	parts := strings.Split(s, sep)
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = escapeNixString(p)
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
	sep, ok1 := nixparse.StaticString(sepArg)
	str, ok2 := nixparse.StaticString(strArg)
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
	sep, ok := nixparse.StaticString(spArgs[0])
	if !ok || sep == "" {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	sublists := make([]string, 0, len(lst.Elems))
	for _, el := range lst.Elems {
		s, ok := nixparse.StaticString(el)
		if !ok {
			return
		}
		sublists = append(sublists, formatSplitStringResult(sep, s))
	}
	repl := "[ " + strings.Join(sublists, " ") + " ]"
	a.emit("PERF143", app.Span,
		fmt.Sprintf("`map (lib.splitString %s)` on %d static string literals runs double-pass C++ regex splitting on every evaluation.", escapeNixString(sep), len(lst.Elems)),
		"Replace with literal nested string lists.",
		&Fix{
			Title: "Fold `map (lib.splitString ...)` over static strings into literal lists",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// asciiFoldCase mirrors Nixpkgs' `lib.toLower`/`lib.toUpper` which only transform ASCII A-Z / a-z.
func asciiToLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func asciiToUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}

// PERF146: `lib.stringToCharacters "ascii"` -> `[ "a" "s" "c" "i" "i" ]`.
func (a *analyzer) checkStaticStringToCharacters(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "stringToCharacters" && a.withDepth == 0 {
		return
	}
	// Skip `length (stringToCharacters s)` which PERF076 already simplifies to `builtins.stringLength s`.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, lArgs, ok := matchCall(pApp, "length"); ok && len(lArgs) == 1 && nixparse.UnwrapParen(lArgs[0]) == app {
			return
		}
	}
	s, ok := evalStaticString(arg)
	if !ok || !isASCII(s) || len(s) > 128 {
		return
	}
	var repl string
	if len(s) == 0 {
		repl = "[ ]"
	} else {
		chars := make([]string, len(s))
		for i := 0; i < len(s); i++ {
			chars[i] = escapeNixString(s[i : i+1])
		}
		repl = "[ " + strings.Join(chars, " ") + " ]"
	}
	a.emit("PERF146", app.Span,
		"`lib.stringToCharacters` on a static string literal allocates `genList` + N `substring` thunks on every evaluation.",
		fmt.Sprintf("Replace with literal character list `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.stringToCharacters` into a literal list",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF148: `lib.toLower "STATIC"` / `lib.toUpper "STATIC"` -> folded string literal.
func (a *analyzer) checkStaticToLowerUpper(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	// Skip when parent is the same `toLower`/`toUpper` call so PERF150 unwraps outer first without overlapping edits.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, short); ok && len(pArgs) == 1 &&
			nixparse.UnwrapParen(pArgs[0]) == app && isIdempotentLibCall(pFn, short, a.withDepth) {
			return
		}
	}
	s, ok := evalStaticString(arg)
	if !ok {
		return
	}
	var folded string
	if short == "toLower" {
		folded = asciiToLower(s)
	} else {
		folded = asciiToUpper(s)
	}
	repl := escapeNixString(folded)
	a.emit("PERF148", app.Span,
		fmt.Sprintf("`%s` on a static string literal runs 26-entry `builtins.replaceStrings` on every evaluation.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF160: `lib.concatLines [ ... ]` on empty or small static-string list literals.
func (a *analyzer) checkLibConcatLinesSmallLiteral(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "concatLines" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 8 {
		return
	}
	if len(lst.Elems) == 0 {
		a.emit("PERF160", app.Span,
			"`lib.concatLines [ ]` always evaluates to `\"\"`.",
			`Replace with "".`,
			&Fix{
				Title: `Replace empty lib.concatLines [ ] with ""`,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
		return
	}
	var sb strings.Builder
	for _, el := range lst.Elems {
		s, ok := nixparse.StaticString(el)
		if !ok {
			return
		}
		sb.WriteString(s)
		sb.WriteByte('\n')
	}
	repl := escapeNixString(sb.String())
	a.emit("PERF160", app.Span,
		fmt.Sprintf("`%s` on a static %d-element string list allocates a list and runs `concatStringsSep` at eval time.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with constant string literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.concatLines` list into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// escapeNixRegex matches nixpkgs `lib.strings.escapeRegex` exactly:
// escapes \ [ { ( ) ^ $ ? * + | .
func escapeNixRegex(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\', '[', '{', '(', ')', '^', '$', '?', '*', '+', '|', '.':
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// PERF049: `concatMapStringsSep sep (x: x) xs` / `concatMapStrings (x: x) xs` -> `builtins.concatStringsSep`
func (a *analyzer) checkIdentityConcatMapStrings(app *nixparse.AppExpr, fnShort string, args []nixparse.Expr) {
	if fnShort == "concatMapStringsSep" && len(args) == 3 && isIdentityFn(args[1], true) {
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
	if fnShort == "concatMapStrings" && len(args) == 2 && isIdentityFn(args[0], true) {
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

// nixReplaceStrings replicates C++ Nix `prim_replaceStrings` for non-empty `from` patterns.
func nixReplaceStrings(from, to []string, s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		matched := false
		for j, pat := range from {
			if strings.HasPrefix(s[i:], pat) {
				b.WriteString(to[j])
				i += len(pat)
				matched = true
				break
			}
		}
		if !matched {
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// PERF173: Static `builtins.substring`, `builtins.replaceStrings`, and `lib.fixedWidthString`.
func (a *analyzer) checkStaticSubstringFold(app *nixparse.AppExpr, startArg, lenArg, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	start, ok1 := nixparse.StaticInt(startArg)
	length, ok2 := nixparse.StaticInt(lenArg)
	s, ok3 := evalStaticString(strArg)
	if !ok1 || !ok2 || !ok3 || start < 0 {
		return
	}
	var out string
	if int(start) >= len(s) {
		out = ""
	} else if length < 0 || int(start)+int(length) > len(s) {
		out = s[start:]
	} else {
		out = s[start : start+length]
	}
	repl := escapeNixString(out)
	a.emit("PERF173", app.Span,
		"`builtins.substring` on constant arguments allocates a sliced string at evaluation time.",
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `builtins.substring` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkStaticReplaceStringsFold(app *nixparse.AppExpr, fromArg, toArg, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	l1, ok1 := nixparse.UnwrapParen(fromArg).(*nixparse.ListExpr)
	l2, ok2 := nixparse.UnwrapParen(toArg).(*nixparse.ListExpr)
	s, ok3 := evalStaticString(strArg)
	if !ok1 || !ok2 || !ok3 || len(l1.Elems) == 0 || len(l1.Elems) != len(l2.Elems) || len(l1.Elems) > 8 {
		return
	}
	from := make([]string, len(l1.Elems))
	to := make([]string, len(l2.Elems))
	for i := range l1.Elems {
		f, okF := evalStaticString(l1.Elems[i])
		t, okT := evalStaticString(l2.Elems[i])
		if !okF || !okT || f == "" {
			return
		}
		from[i] = f
		to[i] = t
	}
	out := nixReplaceStrings(from, to, s)
	repl := escapeNixString(out)
	a.emit("PERF173", app.Span,
		"`builtins.replaceStrings` on constant string literals allocates intermediate buffers at evaluation time.",
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `builtins.replaceStrings` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkStaticFixedWidthStringFold(app *nixparse.AppExpr, fnName string, widthArg, fillerArg, strArg nixparse.Expr) {
	if fnName == "fixedWidthString" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	width, ok1 := nixparse.StaticInt(widthArg)
	filler, ok2 := evalStaticString(fillerArg)
	s, ok3 := evalStaticString(strArg)
	if !ok1 || !ok2 || !ok3 || width < 0 || width > 64 || len(filler) != 1 || !(filler != "" && isPlainASCII(filler)) || len(s) > int(width) {
		return
	}
	if s != "" && !(s != "" && isPlainASCII(s)) {
		return
	}
	out := strings.Repeat(filler, int(width)-len(s)) + s
	repl := escapeNixString(out)
	a.emit("PERF173", app.Span,
		fmt.Sprintf("`%s` on constant arguments runs pure-Nix string padding at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.fixedWidthString` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF177: `builtins.concatStringsSep sep (lib.optional c s)` -> `if c then s else ""`.
func (a *analyzer) checkConcatStringsSepOfOptional(app *nixparse.AppExpr, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	optFn, optArgs, ok := matchCall(listArg, "optional")
	if !ok || len(optArgs) != 2 {
		return
	}
	if optFn != "optional" && optFn != "lib.optional" && optFn != "lib.lists.optional" && optFn != "lists.optional" {
		return
	}
	if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
		return
	}
	repl := a.maybeWrapLetOrIf(fmt.Sprintf(`if %s then %s else ""`,
		strings.TrimSpace(a.file.Slice(optArgs[0].GetSpan())),
		strings.TrimSpace(a.file.Slice(optArgs[1].GetSpan()))))
	a.emit("PERF177", app.Span,
		"`concatStringsSep sep (lib.optional cond s)` allocates a singleton list and runs `concatStringsSep` for at most one string.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `concatStringsSep` over `lib.optional` with `if ... then ... else \"\"`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func isSimpleDotNumericVersion(s string) bool {
	if s == "" || s[0] == '.' || s[len(s)-1] == '.' {
		return false
	}
	prevDot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if prevDot {
				return false
			}
			prevDot = true
		} else if c >= '0' && c <= '9' {
			prevDot = false
		} else {
			return false
		}
	}
	return true
}

// PERF179: Static `lib.versions.major`/`minor`/`patch`/`majorMinor` on constant dotted-numeric version strings.
func (a *analyzer) checkStaticLibVersions(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	v, ok := nixparse.StaticString(arg)
	if !ok || !isSimpleDotNumericVersion(v) {
		return
	}
	parts := strings.Split(v, ".")
	var out string
	switch short {
	case "major":
		if len(parts) < 1 {
			return
		}
		out = parts[0]
	case "minor":
		if len(parts) < 2 {
			return
		}
		out = parts[1]
	case "patch":
		if len(parts) < 3 {
			return
		}
		out = parts[2]
	case "majorMinor":
		if len(parts) < 2 {
			return
		}
		out = parts[0] + "." + parts[1]
	default:
		return
	}
	repl := escapeNixString(out)
	a.emit("PERF179", app.Span,
		fmt.Sprintf("`%s %q` runs `splitVersion` and pure-Nix list slicing at evaluation time for a constant version string.", fnName, v),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `lib.versions.%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF182: Static `lib.trim "  s  "` and empty `lib.makeBinPath [ ]` / `makeLibraryPath [ ]` /
// `makeSearchPath _ [ ]` / `escapeShellArgs [ ]`.
func (a *analyzer) checkStaticLibTrim(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "trim" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	// Skip when parent is also `trim` (PERF150 unwraps outer without overlap).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if pFn, pArgs, ok := matchCall(pApp, "trim"); ok && len(pArgs) == 1 &&
			nixparse.UnwrapParen(pArgs[0]) == app && isIdempotentLibCall(pFn, "trim", a.withDepth) {
			return
		}
	}
	st, ok := nixparse.UnwrapParen(arg).(*nixparse.StringExpr)
	if !ok || st.Indented {
		return
	}
	raw, ok := st.StaticString()
	if !ok {
		return
	}
	s := unescapeNixDoubleQuoted(raw)
	trimmed := strings.Trim(s, " \t\n\r")
	repl := escapeNixString(trimmed)
	a.emit("PERF182", app.Span,
		fmt.Sprintf("`%s` on a static string literal runs regex trimming at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.trim` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF189: Static `lib.removePrefix` / `lib.removeSuffix` / `lib.hasPrefix` / `lib.hasSuffix` / `lib.hasInfix`
// on constant double-quoted strings, plus empty-prefix/suffix `removePrefix "" s` / `removeSuffix "" s` -> `s`.
func (a *analyzer) checkStaticRemoveOrHasStringOp(app *nixparse.AppExpr, fnName, short string, firstArg, secondArg nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	st1, ok := nixparse.UnwrapParen(firstArg).(*nixparse.StringExpr)
	if !ok || st1.Indented {
		return false
	}
	raw1, ok := st1.StaticString()
	if !ok {
		return false
	}
	pat := unescapeNixDoubleQuoted(raw1)

	// No-op empty prefix/suffix removal for any target expression `s`:
	if (short == "removePrefix" || short == "removeSuffix") && pat == "" {
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(secondArg.GetSpan())))
		a.emit("PERF189", app.Span,
			fmt.Sprintf("`%s \"\" s` runs pure-Nix string slicing for an empty affix (always a no-op).", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Remove no-op `%s \"\"`", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}

	// Both arguments static double-quoted strings: fold at lint time.
	st2, ok := nixparse.UnwrapParen(secondArg).(*nixparse.StringExpr)
	if !ok || st2.Indented {
		return false
	}
	raw2, ok := st2.StaticString()
	if !ok {
		return false
	}
	s := unescapeNixDoubleQuoted(raw2)

	var repl string
	switch short {
	case "removePrefix":
		repl = escapeNixString(strings.TrimPrefix(s, pat))
	case "removeSuffix":
		repl = escapeNixString(strings.TrimSuffix(s, pat))
	case "hasPrefix":
		if strings.HasPrefix(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	case "hasSuffix":
		if strings.HasSuffix(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	case "hasInfix":
		if strings.Contains(s, pat) {
			repl = "true"
		} else {
			repl = "false"
		}
	default:
		return false
	}
	a.emit("PERF189", app.Span,
		fmt.Sprintf("`%s` on constant string literals runs pure-Nix string inspection at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into constant literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

// PERF193: Static `lib.versions.pad n "ver"` and `lib.fixedWidthNumber width n`.
func (a *analyzer) checkStaticVersionsPad(app *nixparse.AppExpr, fnName string, nArg, verArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	n, ok := isNonNegIntLit(nArg)
	if !ok || n < 1 || n > 16 {
		return
	}
	ver, ok := staticDoubleQuotedString(verArg)
	if !ok || ver == "" {
		return
	}
	parts := strings.Split(ver, ".")
	for _, p := range parts {
		if p == "" {
			return
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return
			}
		}
	}
	outParts := make([]string, n)
	for i := 0; i < n; i++ {
		if i < len(parts) {
			outParts[i] = parts[i]
		} else {
			outParts[i] = "0"
		}
	}
	repl := escapeNixString(strings.Join(outParts, "."))
	a.emit("PERF193", app.Span,
		fmt.Sprintf("`%s %d %q` splits, pads, and rejoins a constant version string in pure Nix on every evaluation.", fnName, n, ver),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.versions.pad` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkStaticFixedWidthNumber(app *nixparse.AppExpr, fnName string, widthArg, numArg nixparse.Expr) {
	if fnName == "fixedWidthNumber" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	w, ok1 := isNonNegIntLit(widthArg)
	num, ok2 := isNonNegIntLit(numArg)
	if !ok1 || !ok2 || w > 64 {
		return
	}
	s := strconv.Itoa(num)
	if len(s) > w {
		return
	}
	padded := strings.Repeat("0", w-len(s)) + s
	repl := escapeNixString(padded)
	a.emit("PERF193", app.Span,
		fmt.Sprintf("`%s %d %d` runs pure-Nix string padding on constant integer literals.", fnName, w, num),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.fixedWidthNumber` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF197: Static `lib.toHexString N`, `lib.fromHexString "hex"`, `lib.takeEnd 0 xs`, `lib.dropEnd 0 xs`.
func (a *analyzer) checkStaticHexOrEndSlice(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "toHexString":
		if len(args) != 1 {
			return
		}
		n, ok := nixparse.StaticInt(args[0])
		if !ok || n < 0 {
			return
		}
		repl := escapeNixString(strings.ToUpper(strconv.FormatInt(n, 16)))
		a.emit("PERF197", app.Span,
			fmt.Sprintf("`%s %d` runs pure-Nix base-16 digit conversion on a constant integer.", fnName, n),
			fmt.Sprintf("Replace with constant literal `%s`.", repl),
			&Fix{
				Title: "Fold static `lib.toHexString` into string literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "fromHexString":
		if len(args) != 1 {
			return
		}
		s, ok := staticDoubleQuotedString(args[0])
		if !ok || s == "" {
			return
		}
		hex := s
		if strings.HasPrefix(hex, "0x") || strings.HasPrefix(hex, "0X") {
			hex = hex[2:]
		}
		if hex == "" || len(hex) > 15 {
			return
		}
		val, err := strconv.ParseInt(hex, 16, 64)
		if err != nil || val < 0 {
			return
		}
		repl := strconv.FormatInt(val, 10)
		a.emit("PERF197", app.Span,
			fmt.Sprintf("`%s %q` parses a constant hexadecimal literal in pure Nix at evaluation time.", fnName, s),
			fmt.Sprintf("Replace with integer literal `%s`.", repl),
			&Fix{
				Title: "Fold static `lib.fromHexString` into integer literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "takeEnd":
		if len(args) != 2 || !isIntLitValue(args[0], "0") {
			return
		}
		a.emit("PERF197", app.Span,
			fmt.Sprintf("`%s 0 xs` runs pure-Nix list slicing only to always return `[ ]`.", fnName),
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace `lib.takeEnd 0 xs` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
	case "dropEnd":
		if len(args) != 2 || !isIntLitValue(args[0], "0") {
			return
		}
		repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(args[1].GetSpan())))
		a.emit("PERF197", app.Span,
			fmt.Sprintf("`%s 0 xs` runs pure-Nix list slicing for a guaranteed no-op.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove no-op `lib.dropEnd 0`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF198: Trivial `lib.unique [ ]` / `[ x ]` and redundant `lib.uniqueStrings` on `[ ]`, `[ x ]`, `attrNames s`, or `uniqueStrings`.
func (a *analyzer) checkTrivialUniqueOrUniqueStrings(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	unwrapped := nixparse.UnwrapParen(arg)
	if lst, ok := unwrapped.(*nixparse.ListExpr); ok && len(lst.Elems) <= 1 {
		repl := strings.TrimSpace(a.file.Slice(unwrapped.GetSpan()))
		a.emit("PERF198", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list cannot contain duplicates.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Remove redundant `%s` on trivial literal list", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if short == "uniqueStrings" {
		if _, anArgs, ok := matchCall(unwrapped, "attrNames"); ok && len(anArgs) == 1 {
			repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(unwrapped.GetSpan())))
			a.emit("PERF198", app.Span,
				"`lib.uniqueStrings (builtins.attrNames s)` deduplicates a key list that `builtins.attrNames` already guarantees unique and sorted.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Remove redundant `lib.uniqueStrings` around `builtins.attrNames`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		if _, uArgs, ok := matchCall(unwrapped, "uniqueStrings"); ok && len(uArgs) == 1 {
			repl := a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(unwrapped.GetSpan())))
			a.emit("PERF198", app.Span,
				"Nested `lib.uniqueStrings (lib.uniqueStrings xs)` deduplicates an already-unique list.",
				fmt.Sprintf("Replace with `%s`.", repl),
				&Fix{
					Title: "Unwrap redundant nested `lib.uniqueStrings`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		}
	}
}

// PERF201: `builtins.concatStringsSep sep [ "str" ]` / `lib.concatStrings [ "str" ]`
// when the single element is a Nix string expression (static or interpolated) -> `"str"`.
func (a *analyzer) checkSingletonStringConcatStringsSep(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) != 1 || lst.Elems[0] == nil {
		return false
	}
	el := nixparse.UnwrapParen(lst.Elems[0])
	if _, ok := el.(*nixparse.StringExpr); !ok {
		return false
	}
	repl := strings.TrimSpace(a.file.Slice(el.GetSpan()))
	a.emit("PERF201", app.Span,
		fmt.Sprintf("`%s` on a single-element string list allocates a temporary list and invokes a primop without inserting any separator.", fnName),
		fmt.Sprintf("Replace with `%s` directly.", repl),
		&Fix{
			Title: "Unwrap singleton string list in `concatStringsSep`/`concatStrings`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
	return true
}

var nixXMLEscaper = strings.NewReplacer(
	`"`, "&quot;",
	`'`, "&apos;",
	`<`, "&lt;",
	`>`, "&gt;",
	`&`, "&amp;",
)

// PERF204: Static `lib.escapeRegex "lit"` and `lib.escapeXML "lit"`.
func (a *analyzer) checkStaticEscapeRegexOrXML(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok || len(s) > 256 {
		return
	}
	var out string
	switch short {
	case "escapeRegex":
		out = escapeNixRegex(s)
	case "escapeXML":
		out = nixXMLEscaper.Replace(s)
	default:
		return
	}
	repl := escapeNixString(out)
	a.emit("PERF204", app.Span,
		fmt.Sprintf("`%s` on a static string literal runs pure-Nix character escaping at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func parsePureNumericVersion(s string) ([]int64, bool) {
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	out := make([]int64, len(parts))
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return nil, false
		}
		for j := 0; j < len(p); j++ {
			if p[j] < '0' || p[j] > '9' {
				return nil, false
			}
		}
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

func comparePureNumericVersions(a, b []int64) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// PERF205: Static `lib.versionOlder "a" "b"` and `lib.versionAtLeast "a" "b"` on pure-numeric version literals.
func (a *analyzer) checkStaticVersionCompare(app *nixparse.AppExpr, fnName, short string, lhsArg, rhsArg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s1, ok1 := staticDoubleQuotedString(lhsArg)
	s2, ok2 := staticDoubleQuotedString(rhsArg)
	if !ok1 || !ok2 {
		return
	}
	v1, ok1 := parsePureNumericVersion(s1)
	v2, ok2 := parsePureNumericVersion(s2)
	if !ok1 || !ok2 {
		return
	}
	cmp := comparePureNumericVersions(v1, v2)
	var res bool
	switch short {
	case "versionOlder":
		res = cmp < 0
	case "versionAtLeast":
		res = cmp >= 0
	default:
		return
	}
	repl := "false"
	if res {
		repl = "true"
	}
	a.emit("PERF205", app.Span,
		fmt.Sprintf("`%s %q %q` runs pure-Nix version comparison on constant literals at evaluation time.", fnName, s1, s2),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into boolean literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF208: Static `builtins.baseNameOf "/a/b/c.nix"` and `builtins.dirOf "/a/b/c.nix"`.
func (a *analyzer) checkStaticBaseNameOrDirOf(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok || s == "" || !strings.ContainsRune(s, '/') || strings.HasSuffix(s, "/") || strings.Contains(s, "//") {
		return
	}
	var out string
	switch short {
	case "baseNameOf":
		idx := strings.LastIndexByte(s, '/')
		out = s[idx+1:]
	case "dirOf":
		idx := strings.LastIndexByte(s, '/')
		if idx == 0 {
			out = "/"
		} else {
			out = s[:idx]
		}
	default:
		return
	}
	_ = path.Base
	repl := escapeNixString(out)
	a.emit("PERF208", app.Span,
		fmt.Sprintf("`%s %q` invokes a string-slicing primop on a constant path string at evaluation time.", fnName, s),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into string literal", short),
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

// PERF214: Static `lib.strings.charToInt "A"` -> `65`.
func (a *analyzer) checkStaticCharToInt(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "charToInt" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok || len(s) != 1 {
		return
	}
	b := s[0]
	if b < 0x01 || b > 0x7f {
		return
	}
	repl := strconv.Itoa(int(b))
	a.emit("PERF214", app.Span,
		fmt.Sprintf("`%s %q` looks up a constant single ASCII character in `asciiTable` at evaluation time.", fnName, s),
		fmt.Sprintf("Replace with integer literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.strings.charToInt` into integer literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func nixEscapeNixStringValue(s string) string {
	// Matches `lib.strings.escapeNixString`: `escape ["$"] (builtins.toJSON s)` for printable ASCII.
	var b strings.Builder
	b.Grow(len(s) + 4)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`\$`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isShellAlreadyEscaped(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == ',' || c == '.' || c == '_' || c == '+' || c == ':' || c == '@' || c == '%' || c == '/' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// PERF220: Static `lib.escapeShellArg` (when quoting is required across all nixpkgs versions),
// `lib.strings.escapeNixIdentifier`, and `lib.strings.escapeNixString` on constant ASCII strings.
func (a *analyzer) checkStaticEscapeHelpers(app *nixparse.AppExpr, fnName, short string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := evalStaticString(strArg)
	if !ok || !isPlainASCII(s) || len(s) > 128 {
		return
	}
	var out string
	switch short {
	case "escapeShellArg":
		// Skip already-escaped simple tokens because older nixpkgs wrapped them in single quotes
		// while newer nixpkgs leaves them unquoted; strings requiring quotes are 100% identical across all versions.
		if isShellAlreadyEscaped(s) {
			return
		}
		out = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	case "escapeNixString":
		out = nixEscapeNixStringValue(s)
	case "escapeNixIdentifier":
		if isValidNixIdent(s) {
			out = s
		} else {
			out = nixEscapeNixStringValue(s)
		}
	default:
		return
	}
	repl := escapeNixString(out)
	a.emit("PERF220", app.Span,
		fmt.Sprintf("`%s` on a constant string literal runs regex/string escaping at evaluation time.", fnName),
		fmt.Sprintf("Replace with the precomputed string literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s`", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF224: `lib.strings.normalizePath "const"` -> collapse consecutive slashes,
// and pure-Nix `lib.foldr`/`lib.foldl`/`lib.fold` on empty list `[ ]` -> `init`.
func (a *analyzer) checkStaticNormalizePath(app *nixparse.AppExpr, fnName string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(strArg)
	if !ok || !isPlainASCII(s) || len(s) > 256 {
		return
	}
	// Exact mirror of `nixpkgs/lib/strings.nix:normalizePath`: collapse runs of '/'.
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			if !prevSlash {
				b.WriteByte('/')
				prevSlash = true
			}
		} else {
			b.WriteByte(s[i])
			prevSlash = false
		}
	}
	repl := escapeNixString(b.String())
	a.emit("PERF224", app.Span,
		fmt.Sprintf("`%s` on a constant string literal splits the string into characters and folds in pure Nix at eval time.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fold constant `normalizePath`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF227: `builtins.splitVersion "1.2.3"` on a constant `[0-9A-Za-z.-]*` string literal.
func (a *analyzer) checkStaticSplitVersion(app *nixparse.AppExpr, fnName string, strArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(strArg)
	if !ok || len(s) > 128 {
		return
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if !isDigit && !isAlpha && c != '.' && c != '-' {
			return
		}
	}
	var parts []string
	for i := 0; i < len(s); {
		c := s[i]
		if c == '.' || c == '-' {
			i++
			continue
		}
		if c >= '0' && c <= '9' {
			j := i
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			parts = append(parts, escapeNixString(s[i:j]))
			i = j
			continue
		}
		j := i
		for j < len(s) && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z')) {
			j++
		}
		parts = append(parts, escapeNixString(s[i:j]))
		i = j
	}
	var repl string
	if len(parts) == 0 {
		repl = "[ ]"
	} else {
		repl = "[ " + strings.Join(parts, " ") + " ]"
	}
	a.emit("PERF227", app.Span,
		fmt.Sprintf("`%s` on a constant version string tokenizes and allocates the component list at evaluation time.", fnName),
		fmt.Sprintf("Replace with the precomputed list literal `%s`.", repl),
		&Fix{
			Title: "Fold constant `builtins.splitVersion`",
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
			b.WriteString(escapeNixStringContent(sep))
		}
		u := nixparse.UnwrapParen(el)
		if se, ok := u.(*nixparse.StringExpr); ok && !se.Indented {
			if lit, static := se.StaticString(); static {
				if strings.ContainsAny(lit, "\n\r") {
					return
				}
				b.WriteString(escapeNixStringContent(lit))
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

func countPlusChainDetails(e nixparse.Expr) (ops int, hasString bool, hasPath bool) {
	u := nixparse.UnwrapParen(e)
	if b, ok := u.(*nixparse.BinaryExpr); ok && b.Op == nixparse.TokPlus {
		lo, ls, lp := countPlusChainDetails(b.Left)
		ro, rs, rp := countPlusChainDetails(b.Right)
		return lo + ro + 1, ls || rs, lp || rp
	}
	switch u.(type) {
	case *nixparse.StringExpr:
		return 0, true, false
	case *nixparse.PathExpr:
		return 0, false, true
	}
	return 0, false, false
}

// PERF105: Chained binary string `+` (`a + b + c + d`) is not flattened by C++ Nix's parser.
func (a *analyzer) checkChainedStringPlus(b *nixparse.BinaryExpr) {
	if b.Op != nixparse.TokPlus {
		return
	}
	// Only inspect the outermost `+` of a chain.
	if pb, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok && pb.Op == nixparse.TokPlus {
		return
	}
	ops, hasString, hasPath := countPlusChainDetails(b)
	if ops < 3 || !hasString || hasPath {
		return
	}
	a.emit("PERF105", b.Span,
		fmt.Sprintf("Chained binary string `+` (%d operators) is not flattened by Nix's parser, allocating %d intermediate copies and re-parsing string context at each step.", ops, ops),
		"Combine into a single interpolated string `\"${a}${b}${c}...\"` (which flattens into one `ExprConcatStrings` allocation and one context merge).",
		nil)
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
		f1s, ok1 := nixparse.StaticString(iArgs[0])
		t1s, ok2 := nixparse.StaticString(iArgs[1])
		f2s, ok3 := nixparse.StaticString(fromArg)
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

// PERF128: `builtins.length (lib.splitString sep s) > 1` (or `!= 1`, `>= 2`, `== 1`, `<= 1`, `< 2`)
// with a static non-empty `sep` -> `lib.hasInfix sep s` / `!(lib.hasInfix sep s)`.
func (a *analyzer) checkLengthSplitStringInfix(b *nixparse.BinaryExpr) bool {
	checkSide := func(lenSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		_, lenArgs, ok := matchCall(lenSide, "length")
		if !ok || len(lenArgs) != 1 {
			return false
		}
		spFnName, spArgs, ok := matchCall(lenArgs[0], "splitString")
		if !ok || len(spArgs) != 2 {
			return false
		}
		// Require a static non-empty separator: `splitString "" ""` has length 1 whereas `hasInfix "" ""` is true.
		sepVal, ok := nixparse.StaticString(spArgs[0])
		if !ok || sepVal == "" {
			return false
		}
		var negate bool
		switch {
		case (op == nixparse.TokGt || op == nixparse.TokNeq) && isIntLitValue(numSide, "1"):
			negate = false
		case op == nixparse.TokGeq && isIntLitValue(numSide, "2"):
			negate = false
		case (op == nixparse.TokEq || op == nixparse.TokLeq) && isIntLitValue(numSide, "1"):
			negate = true
		case op == nixparse.TokLt && isIntLitValue(numSide, "2"):
			negate = true
		default:
			return false
		}
		libPfx, hasLib := a.libPrefixFor(spFnName, "strings")
		infixFn := "lib.hasInfix"
		if hasLib {
			infixFn = libPfx + "hasInfix"
		}
		callExpr := fmt.Sprintf("%s %s %s", infixFn, formatAsArg(a.file, spArgs[0]), formatAsArg(a.file, spArgs[1]))
		repl := a.maybeWrapExpr(callExpr)
		if negate {
			repl = "!(" + callExpr + ")"
		}
		var fix *Fix
		if hasLib {
			fix = &Fix{
				Title: "Replace `length (splitString sep s)` infix check with `lib.hasInfix`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF128", b.Span,
			"`length (lib.splitString sep s)` runs double-pass C++ regex splitting and allocates every substring just to test whether `sep` occurs in `s`.",
			fmt.Sprintf("Replace with `%s`.", repl),
			fix)
		return true
	}
	if checkSide(b.Left, b.Right, b.Op) {
		return true
	}
	return checkSide(b.Right, b.Left, flipComparison(b.Op))
}
