package lint

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF172: `builtins.head [ e0 ... ]` -> `e0`, `lib.last [ ... eLast ]` -> `eLast`,
// `builtins.elemAt [ e0 e1 ... ] N` -> `eN`.
func (a *analyzer) checkStaticLiteralListIndex(app *nixparse.AppExpr, fnShort string, listArg nixparse.Expr, idxArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) == 0 {
		return
	}
	var idx int
	switch fnShort {
	case "head":
		idx = 0
	case "last":
		idx = len(lst.Elems) - 1
	case "elemAt":
		il, ok := nixparse.UnwrapParen(idxArg).(*nixparse.IntLit)
		if !ok {
			return
		}
		n, err := strconv.Atoi(il.Raw)
		if err != nil || n < 0 || n >= len(lst.Elems) {
			return
		}
		idx = n
	default:
		return
	}
	repl := strings.TrimSpace(a.file.Slice(lst.Elems[idx].GetSpan()))
	a.emit("PERF172", app.Span,
		fmt.Sprintf("`%s` on a literal list allocates a %d-element list just to extract element %d.", fnShort, len(lst.Elems), idx),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Inline `%s` on literal list", fnShort),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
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
	start, ok1 := extractSignedIntLit(startArg)
	length, ok2 := extractSignedIntLit(lenArg)
	s, ok3 := staticStringOf(strArg)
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
	repl := formatNixStringLit(out)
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
	s, ok3 := staticStringOf(strArg)
	if !ok1 || !ok2 || !ok3 || len(l1.Elems) == 0 || len(l1.Elems) != len(l2.Elems) || len(l1.Elems) > 8 {
		return
	}
	from := make([]string, len(l1.Elems))
	to := make([]string, len(l2.Elems))
	for i := range l1.Elems {
		f, okF := staticStringOf(l1.Elems[i])
		t, okT := staticStringOf(l2.Elems[i])
		if !okF || !okT || f == "" {
			return
		}
		from[i] = f
		to[i] = t
	}
	out := nixReplaceStrings(from, to, s)
	repl := formatNixStringLit(out)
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
	width, ok1 := extractSignedIntLit(widthArg)
	filler, ok2 := staticStringOf(fillerArg)
	s, ok3 := staticStringOf(strArg)
	if !ok1 || !ok2 || !ok3 || width < 0 || width > 64 || len(filler) != 1 || !isPrintableASCII(filler) || len(s) > int(width) {
		return
	}
	if s != "" && !isPrintableASCII(s) {
		return
	}
	out := strings.Repeat(filler, int(width)-len(s)) + s
	repl := formatNixStringLit(out)
	a.emit("PERF173", app.Span,
		fmt.Sprintf("`%s` on constant arguments runs pure-Nix string padding at evaluation time.", fnName),
		fmt.Sprintf("Replace with constant literal `%s`.", repl),
		&Fix{
			Title: "Fold static `lib.fixedWidthString` into string literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF174: `builtins.attrNames { a = ...; b = ...; }` on plain static attrset literal (<= 16 keys).
func (a *analyzer) checkStaticAttrNamesLiteral(app *nixparse.AppExpr, arg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) > 16 {
		return
	}
	if len(as.Bindings) == 0 {
		a.emit("PERF174", app.Span,
			"`builtins.attrNames { }` always returns `[ ]`.",
			"Replace with `[ ]`.",
			&Fix{
				Title: "Replace `attrNames { }` with `[ ]`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
			})
		return
	}
	keys := make([]string, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return
		}
		k := ab.Path[0].Static
		if seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lits := make([]string, len(keys))
	for i, k := range keys {
		lits[i] = formatNixStringLit(k)
	}
	repl := "[ " + strings.Join(lits, " ") + " ]"
	a.emit("PERF174", app.Span,
		fmt.Sprintf("`builtins.attrNames` on a plain %d-key attrset literal allocates an attrset just to extract its known keys.", len(keys)),
		fmt.Sprintf("Replace with literal `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.attrNames` on plain attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF076 upgrade: `builtins.mapAttrs f { }` -> `{ }`.
func (a *analyzer) checkMapAttrsEmpty(app *nixparse.AppExpr, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if !isEmptyAttrSet(setArg) {
		return
	}
	a.emit("PERF076", app.Span,
		"`mapAttrs f { }` always returns `{ }`.",
		"Replace with `{ }`.",
		&Fix{
			Title: "Replace `mapAttrs f { }` with `{ }`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
		})
}

// PERF076 upgrade: `lib.optional c x == [ ]` -> `!(c)` and `lib.optional c x != [ ]` -> `c`.
func (a *analyzer) checkOptionalEmptinessCmp(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	if a.hasOverlappingFix(b.Span) {
		return false
	}
	var optSide nixparse.Expr
	if isEmptyList(b.Right) {
		optSide = b.Left
	} else if isEmptyList(b.Left) {
		optSide = b.Right
	} else {
		return false
	}
	optFn, optArgs, ok := matchCall(optSide, "optional")
	if !ok || len(optArgs) != 2 {
		return false
	}
	if optFn != "optional" && optFn != "lib.optional" && optFn != "lib.lists.optional" && optFn != "lists.optional" {
		return false
	}
	if isIdentNamed(optArgs[0], "true") || isIdentNamed(optArgs[0], "false") {
		return false
	}
	var repl string
	if b.Op == nixparse.TokEq {
		repl = a.maybeWrapExpr("!(" + strings.TrimSpace(a.file.Slice(nixparse.UnwrapParen(optArgs[0]).GetSpan())) + ")")
	} else {
		repl = a.maybeWrapExpr(strings.TrimSpace(a.file.Slice(optArgs[0].GetSpan())))
	}
	a.emit("PERF076", b.Span,
		"`lib.optional cond x == [ ]` allocates a conditional list just to test the boolean `cond`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.optional` emptiness comparison with boolean condition",
			Safe:  true,
			Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
		})
	return true
}
