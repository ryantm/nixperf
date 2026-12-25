package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func formatListSlice(file *nixparse.File, elems []nixparse.Expr) string {
	if len(elems) == 0 {
		return "[ ]"
	}
	parts := make([]string, len(elems))
	for i, el := range elems {
		parts[i] = strings.TrimSpace(file.Slice(el.GetSpan()))
	}
	return "[ " + strings.Join(parts, " ") + " ]"
}

// PERF211: Static literal list slicing (`lib.take N [ ... ]`, `lib.drop N [ ... ]`, `lib.init [ ... ]`).
func (a *analyzer) checkStaticLiteralListSlice(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) bool {
	if fnName == short && a.withDepth == 0 {
		return false
	}
	if a.hasOverlappingFix(app.Span) {
		return false
	}
	switch short {
	case "take", "drop":
		if len(args) != 2 {
			return false
		}
		n, ok := isNonNegIntLit(args[0])
		if !ok || n == 0 {
			return false // PERF076 handles 0
		}
		lst, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) > 32 {
			return false
		}
		var sliced []nixparse.Expr
		if short == "take" {
			if n >= len(lst.Elems) {
				sliced = lst.Elems
			} else {
				sliced = lst.Elems[:n]
			}
		} else {
			if n >= len(lst.Elems) {
				sliced = nil
			} else {
				sliced = lst.Elems[n:]
			}
		}
		repl := formatListSlice(a.file, sliced)
		a.emit("PERF211", app.Span,
			fmt.Sprintf("`%s %d` on a literal list runs pure-Nix `genList`/`elemAt` slicing at evaluation time.", fnName, n),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Fold static `%s` on literal list", short),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	case "init":
		if len(args) != 1 {
			return false
		}
		lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr)
		if !ok || len(lst.Elems) == 0 || len(lst.Elems) > 32 {
			return false
		}
		repl := formatListSlice(a.file, lst.Elems[:len(lst.Elems)-1])
		a.emit("PERF211", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list runs pure-Nix `genList`/`elemAt` slicing at evaluation time.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Fold static `lib.init` on literal list",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return true
	}
	return false
}

// PERF212: Trivial `lib.naturalSort [ ]` / `[ x ]` and `lib.sortOn f [ ]` / `[ x ]`.
func (a *analyzer) checkTrivialNaturalSortOrSortOn(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || len(lst.Elems) > 1 {
		return
	}
	repl := strings.TrimSpace(a.file.Slice(lst.GetSpan()))
	a.emit("PERF212", app.Span,
		fmt.Sprintf("`%s` on a %d-element literal list runs pure-Nix sorting machinery on an already-sorted list.", fnName, len(lst.Elems)),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Remove redundant `%s` on trivial literal list", short),
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF213: Empty `lib.zipAttrs [ ]` / `lib.zipAttrsWith f [ ]` -> `{ }` and `lib.toShellVars { }` -> `""`.
func (a *analyzer) checkEmptyZipAttrsOrShellVars(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if fnName == short && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	switch short {
	case "zipAttrs":
		if len(args) != 1 || !isEmptyList(args[0]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s [ ]` runs pure-Nix attrset zipping only to return `{ }`.", fnName),
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace empty `lib.zipAttrs [ ]` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "zipAttrsWith":
		if len(args) != 2 || !isEmptyList(args[1]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s f [ ]` runs pure-Nix attrset zipping only to return `{ }`.", fnName),
			"Replace with `{ }`.",
			&Fix{
				Title: "Replace empty `lib.zipAttrsWith f [ ]` with `{ }`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "{ }"}},
			})
	case "toShellVars":
		if len(args) != 1 || !isEmptyAttrSet(args[0]) {
			return
		}
		a.emit("PERF213", app.Span,
			fmt.Sprintf("`%s { }` runs pure-Nix shell variable formatting on an empty attrset.", fnName),
			`Replace with `+"`\"\"`"+`.`,
			&Fix{
				Title: `Replace empty lib.toShellVars { } with ""`,
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: `""`}},
			})
	}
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
