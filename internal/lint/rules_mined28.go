package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF203: `lib.generators.toJSON { } x` -> `builtins.toJSON x`.
func (a *analyzer) checkGeneratorsToJSONWrapper(app *nixparse.AppExpr, fnName string, cfgArg, valArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) || !isEmptyAttrSet(cfgArg) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.toJSON %s", formatAsArg(a.file, valArg)))
	a.emit("PERF203", app.Span,
		fmt.Sprintf("`%s { } x` wraps `builtins.toJSON` in a curried pure-Nix function that ignores `{ }`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.generators.toJSON { }` with `builtins.toJSON`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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
	repl := formatNixStringLit(out)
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

// PERF206: Empty/trivial `builtins.partition p [ ]`, `builtins.sort cmp [ ]` / `[ x ]`, `builtins.groupBy f [ ]`.
func (a *analyzer) checkEmptyBuiltinPartitionSortGroupBy(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) bool {
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok {
		return false
	}
	var repl, msg string
	switch short {
	case "partition":
		if len(lst.Elems) != 0 {
			return false
		}
		repl = "{ right = [ ]; wrong = [ ]; }"
		msg = fmt.Sprintf("`%s p [ ]` always returns `{ right = [ ]; wrong = [ ]; }`.", fnName)
	case "groupBy":
		if len(lst.Elems) != 0 {
			return false
		}
		repl = "{ }"
		msg = fmt.Sprintf("`%s f [ ]` always returns `{ }`.", fnName)
	case "sort":
		if len(lst.Elems) > 1 {
			return false
		}
		repl = strings.TrimSpace(a.file.Slice(lst.GetSpan()))
		msg = fmt.Sprintf("`%s cmp` on a %d-element literal list is already sorted.", fnName, len(lst.Elems))
	default:
		return false
	}
	a.emit("PERF206", app.Span, msg, fmt.Sprintf("Replace with `%s`.", repl), &Fix{
		Title: fmt.Sprintf("Simplify trivial `%s` on literal list", short),
		Safe:  true,
		Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
	})
	return true
}
