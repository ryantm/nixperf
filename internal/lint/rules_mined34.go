package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF225: Emptiness comparison over an allocation-heavy length-preserving transform:
//   - `map f xs == [ ]` / `!= [ ]` -> `xs == [ ]` / `xs != [ ]`
//   - `reverseList xs == [ ]` / `unique xs == [ ]` / `sort cmp xs == [ ]` -> `xs == [ ]`
//   - `listToAttrs xs == { }` / `!= { }` -> `xs == [ ]` / `xs != [ ]`
//   - `mapAttrs f s == { }` / `!= { }` -> `s == { }` / `s != { }`
func (a *analyzer) checkLengthPreservingTransformEmptyCmp(b *nixparse.BinaryExpr) bool {
	if b.Op != nixparse.TokEq && b.Op != nixparse.TokNeq {
		return false
	}
	if a.hasOverlappingFix(b.Span) {
		return false
	}
	opStr := "=="
	if b.Op == nixparse.TokNeq {
		opStr = "!="
	}
	checkPair := func(callSide, emptySide nixparse.Expr) bool {
		if isEmptyList(emptySide) {
			var inner nixparse.Expr
			var label string
			if _, args, ok := matchCall(callSide, "map"); ok && len(args) == 2 {
				inner, label = args[1], "map"
			} else if _, args, ok := matchCall(callSide, "reverseList"); ok && len(args) == 1 {
				inner, label = args[0], "reverseList"
			} else if _, args, ok := matchCall(callSide, "unique"); ok && len(args) == 1 {
				inner, label = args[0], "unique"
			} else if _, args, ok := matchCall(callSide, "sort"); ok && len(args) == 2 {
				inner, label = args[1], "sort"
			}
			if inner == nil {
				return false
			}
			repl := a.maybeWrapCompound(fmt.Sprintf("%s %s [ ]", formatAsEqOperand(a.file, inner), opStr), false)
			a.emit("PERF225", b.Span,
				fmt.Sprintf("Checking emptiness on `%s` allocates a transformed list only to compare against `[ ]`.", label),
				fmt.Sprintf("Compare the input list directly: `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Check emptiness before `%s`", label),
					Safe:  true,
					Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
				})
			return true
		}
		if isEmptyAttrSet(emptySide) {
			if _, args, ok := matchCall(callSide, "listToAttrs"); ok && len(args) == 1 {
				repl := a.maybeWrapCompound(fmt.Sprintf("%s %s [ ]", formatAsEqOperand(a.file, args[0]), opStr), false)
				a.emit("PERF225", b.Span,
					"`builtins.listToAttrs xs == { }` allocates an attrset only to check whether `xs` is empty.",
					fmt.Sprintf("Compare the input list directly: `%s`.", repl),
					&Fix{
						Title: "Check list emptiness before `listToAttrs`",
						Safe:  true,
						Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
					})
				return true
			}
			if _, args, ok := matchCall(callSide, "mapAttrs"); ok && len(args) == 2 {
				repl := a.maybeWrapCompound(fmt.Sprintf("%s %s { }", formatAsEqOperand(a.file, args[1]), opStr), false)
				a.emit("PERF225", b.Span,
					"`builtins.mapAttrs f s == { }` allocates a mapped attrset only to check whether `s` is empty.",
					fmt.Sprintf("Compare the input attrset directly: `%s`.", repl),
					&Fix{
						Title: "Check attrset emptiness before `mapAttrs`",
						Safe:  true,
						Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
					})
				return true
			}
		}
		return false
	}
	return checkPair(b.Left, b.Right) || checkPair(b.Right, b.Left)
}

// PERF226: Empty-list indexed/zip/exclusivity combinators:
//   - `lib.zipLists [ ] ys` / `xs [ ]` -> `[ ]`
//   - `lib.zipListsWith f [ ] ys` / `f xs [ ]` -> `[ ]`
//   - `lib.imap0 f [ ]` / `lib.imap1 f [ ]` -> `[ ]`
//   - `lib.concatImapStrings f [ ]` / `lib.concatImapStringsSep sep f [ ]` -> `""`
//   - `lib.mutuallyExclusive [ ] ys` / `xs [ ]` -> `true`
func (a *analyzer) checkEmptyIndexedOrZipCombinator(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var repl string
	switch short {
	case "zipLists":
		if len(args) == 2 && (isEmptyList(args[0]) || isEmptyList(args[1])) {
			repl = "[ ]"
		}
	case "zipListsWith":
		if len(args) == 3 && (isEmptyList(args[1]) || isEmptyList(args[2])) {
			repl = "[ ]"
		}
	case "imap0", "imap1":
		if len(args) == 2 && isEmptyList(args[1]) {
			repl = "[ ]"
		}
	case "concatImapStrings":
		if len(args) == 2 && isEmptyList(args[1]) {
			repl = `""`
		}
	case "concatImapStringsSep":
		if len(args) == 3 && isEmptyList(args[2]) {
			repl = `""`
		}
	case "mutuallyExclusive":
		if len(args) == 2 && (isEmptyList(args[0]) || isEmptyList(args[1])) {
			repl = "true"
		}
	}
	if repl == "" {
		return
	}
	a.emit("PERF226", app.Span,
		fmt.Sprintf("`%s` on an empty list `[ ]` allocates pure-Nix closures only to return `%s`.", fnName, repl),
		fmt.Sprintf("Replace directly with `%s`.", repl),
		&Fix{
			Title: fmt.Sprintf("Replace empty `%s` with `%s`", short, repl),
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
