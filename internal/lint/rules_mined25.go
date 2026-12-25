package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func staticDoubleQuotedString(e nixparse.Expr) (string, bool) {
	st, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok || st.Indented {
		return "", false
	}
	raw, ok := st.StaticString()
	if !ok {
		return "", false
	}
	return unescapeNixDoubleQuoted(raw), true
}

func staticBoolLit(e nixparse.Expr) (bool, bool) {
	u := nixparse.UnwrapParen(e)
	if isIdentNamed(u, "true") {
		return true, true
	}
	if isIdentNamed(u, "false") {
		return false, true
	}
	return false, false
}

// PERF191: Static-argument build flag helpers (`lib.cmakeBool`, `lib.cmakeFeature`, `lib.mesonBool`,
// `lib.mesonEnable`, `lib.mesonOption`, `lib.enableFeature`, `lib.enableFeatureAs`, `lib.withFeature`, `lib.withFeatureAs`).
func (a *analyzer) checkStaticBuildFlagHelper(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var out string
	switch short {
	case "cmakeBool":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + ":BOOL=TRUE"
		} else {
			out = "-D" + feat + ":BOOL=FALSE"
		}
	case "cmakeFeature":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		val, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		out = "-D" + feat + ":STRING=" + val
	case "mesonBool":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + "=true"
		} else {
			out = "-D" + feat + "=false"
		}
	case "mesonEnable":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		b, ok2 := staticBoolLit(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "-D" + feat + "=enabled"
		} else {
			out = "-D" + feat + "=disabled"
		}
	case "mesonOption":
		if len(args) != 2 {
			return
		}
		feat, ok1 := staticDoubleQuotedString(args[0])
		val, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		out = "-D" + feat + "=" + val
	case "enableFeature":
		if len(args) != 2 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "--enable-" + feat
		} else {
			out = "--disable-" + feat
		}
	case "withFeature":
		if len(args) != 2 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		if !ok1 || !ok2 {
			return
		}
		if b {
			out = "--with-" + feat
		} else {
			out = "--without-" + feat
		}
	case "enableFeatureAs":
		if len(args) != 3 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		val, ok3 := staticDoubleQuotedString(args[2])
		if !ok1 || !ok2 || !ok3 {
			return
		}
		if b {
			out = "--enable-" + feat + "=" + val
		} else {
			out = "--disable-" + feat
		}
	case "withFeatureAs":
		if len(args) != 3 {
			return
		}
		b, ok1 := staticBoolLit(args[0])
		feat, ok2 := staticDoubleQuotedString(args[1])
		val, ok3 := staticDoubleQuotedString(args[2])
		if !ok1 || !ok2 || !ok3 {
			return
		}
		if b {
			out = "--with-" + feat + "=" + val
		} else {
			out = "--without-" + feat
		}
	default:
		return
	}
	repl := formatNixStringLit(out)
	a.emit("PERF191", app.Span,
		fmt.Sprintf("`%s` with constant literal arguments evaluates pure-Nix assertions and string formatting at eval time.", fnName),
		fmt.Sprintf("Replace with constant flag literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold constant `%s` call into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF192: `lib.fileset.unions [ ]` -> `lib.fileset.empty` and `lib.fileset.unions [ a b ]` -> `lib.fileset.union a b`.
func (a *analyzer) checkTrivialFilesetUnions(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || (len(lst.Elems) != 0 && len(lst.Elems) != 2) {
		return
	}
	// Derive matching prefix (e.g. `lib.fileset.` or `fileset.`).
	idx := strings.LastIndex(fnName, ".")
	if idx < 0 {
		return
	}
	prefix := fnName[:idx+1]
	if len(lst.Elems) == 0 {
		repl := prefix + "empty"
		a.emit("PERF192", app.Span,
			fmt.Sprintf("`%s [ ]` runs list-folding fileset machinery for an empty fileset.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace empty `fileset.unions [ ]` with `fileset.empty`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if lst.Elems[0] == nil || lst.Elems[1] == nil {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%sunion %s %s", prefix, formatAsArg(a.file, lst.Elems[0]), formatAsArg(a.file, lst.Elems[1])))
	a.emit("PERF192", app.Span,
		fmt.Sprintf("`%s [ a b ]` allocates a temporary list and runs `foldl'` wrapper overhead instead of binary `%sunion`.", fnName, prefix),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace 2-element `fileset.unions` with `fileset.union`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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
	repl := formatNixStringLit(strings.Join(outParts, "."))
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
	repl := formatNixStringLit(padded)
	a.emit("PERF193", app.Span,
		fmt.Sprintf("`%s %d %d` runs pure-Nix string padding on constant integer literals.", fnName, w, num),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.fixedWidthNumber` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF194: Static `lib.getName "pkg-1.2.3"` and `lib.getVersion "pkg-1.2.3"` on constant string literals.
// Uses exact C++ Nix `builtins.parseDrvName` split rule: first `-` followed by a non-letter (restricted here to ASCII digit).
func parseStaticDrvNameSimple(s string) (name, version string, ok bool) {
	if s == "" {
		return "", "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e {
			return "", "", false
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '-' && i+1 < len(s) {
			next := s[i+1]
			isLetter := (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z')
			if !isLetter {
				// Be extra conservative: only fold when next char is an ASCII digit so we match parseDrvName identically.
				if next < '0' || next > '9' {
					return "", "", false
				}
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", true
}

func (a *analyzer) checkStaticGetNameOrVersion(app *nixparse.AppExpr, fnName, short string, arg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	s, ok := staticDoubleQuotedString(arg)
	if !ok {
		return
	}
	name, ver, ok := parseStaticDrvNameSimple(s)
	if !ok {
		return
	}
	val := name
	if short == "getVersion" {
		val = ver
	}
	repl := formatNixStringLit(val)
	a.emit("PERF194", app.Span,
		fmt.Sprintf("`%s %q` invokes `builtins.parseDrvName` on a constant string literal at evaluation time.", fnName, s),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Fold static `%s` into string literal", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
