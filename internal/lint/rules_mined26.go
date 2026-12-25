package lint

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF195: `lib.matchAttrs { k1 = v1; ... } s` with 1..6 shallow constant non-attrset bindings
// and a pure atom/select target `s` -> `s ? k1 && s.k1 == v1 && ...`.
func (a *analyzer) checkMatchAttrsShallowLiteral(app *nixparse.AppExpr, fnName string, patArg, targetArg nixparse.Expr) {
	if fnName == "matchAttrs" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) || !isPureAtomOrSimpleSelect(targetArg) {
		return
	}
	as, ok := nixparse.UnwrapParen(patArg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || len(as.Bindings) == 0 || len(as.Bindings) > 6 {
		return
	}
	targetSel := formatAsSelectTarget(a.file, targetArg)
	clauses := make([]string, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" || ab.Value == nil {
			return
		}
		key := ab.Path[0].Static
		if seen[key] {
			return
		}
		seen[key] = true
		if !isCheapConstValue(ab.Value) {
			return
		}
		seg := formatStaticAttrPath([]string{key})
		valSrc := formatAsEqOperand(a.file, ab.Value)
		clauses = append(clauses, fmt.Sprintf("%s ? %s && %s.%s == %s", targetSel, seg, targetSel, seg, valSrc))
	}
	repl := a.maybeWrapCompound(strings.Join(clauses, " && "), true)
	a.emit("PERF195", app.Span,
		fmt.Sprintf("`%s` on a shallow literal pattern runs pure-Nix `attrNames` + `all` recursion instead of native `?` and `==` checks.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace shallow `lib.matchAttrs` literal with native `?` / `==` checks",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF196: Pure-Nix trivial wrappers `lib.boolToYesNo`, `lib.mapNullable`, and `lib.concat`.
func (a *analyzer) checkLibBoolToYesNo(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	if fnName == "boolToYesNo" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	var repl string
	if b, ok := staticBoolLit(arg); ok {
		if b {
			repl = `"yes"`
		} else {
			repl = `"no"`
		}
	} else {
		repl = a.maybeWrapLetOrIf(fmt.Sprintf("if %s then \"yes\" else \"no\"", strings.TrimSpace(a.file.Slice(arg.GetSpan()))))
	}
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s` invokes a pure-Nix wrapper function instead of native `if ... then \"yes\" else \"no\"`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.boolToYesNo`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLibMapNullable(app *nixparse.AppExpr, fnName string, fnArg, valArg nixparse.Expr) {
	if fnName == "mapNullable" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if isIdentNamed(nixparse.UnwrapParen(valArg), "null") {
		a.emit("PERF196", app.Span,
			fmt.Sprintf("`%s f null` always evaluates to `null`.", fnName),
			"Replace with `null`.",
			&Fix{
				Title: "Fold `lib.mapNullable f null` to `null`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "null"}},
			})
		return
	}
	if !isPureAtomOrSimpleSelect(valArg) {
		return
	}
	valEq := formatAsEqOperand(a.file, valArg)
	valCallArg := formatAsArg(a.file, valArg)
	var thenBranch string
	if lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr); ok && lam.Formals == nil && lam.Param != "" && lam.Param != "_" && !usesIdent(valArg, lam.Param) {
		// If valArg is the exact same identifier as lam.Param, inline body directly.
		if isIdentNamed(valArg, lam.Param) {
			thenBranch = strings.TrimSpace(a.file.Slice(lam.Body.GetSpan()))
		} else {
			thenBranch = fmt.Sprintf("%s %s", formatAsArg(a.file, fnArg), valCallArg)
		}
	} else {
		thenBranch = fmt.Sprintf("%s %s", formatAsArg(a.file, fnArg), valCallArg)
	}
	repl := a.maybeWrapLetOrIf(fmt.Sprintf("if %s == null then null else %s", valEq, thenBranch))
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s` adds pure-Nix curried closure overhead over a direct `null` check.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Inline `lib.mapNullable` with direct `null` check",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkLibConcatBinary(app *nixparse.AppExpr, fnName string, lhs, rhs nixparse.Expr) {
	if fnName == "concat" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	repl := a.maybeWrapCompound(fmt.Sprintf("%s ++ %s", formatAsConcatOperand(a.file, lhs), formatAsConcatOperand(a.file, rhs)), true)
	a.emit("PERF196", app.Span,
		fmt.Sprintf("`%s a b` is a curried pure-Nix wrapper around the native C++ `++` operator.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.concat a b` with `a ++ b`",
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
		n, ok := extractSignedIntLit(args[0])
		if !ok || n < 0 {
			return
		}
		repl := formatNixStringLit(strings.ToUpper(strconv.FormatInt(n, 16)))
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
		if len(args) != 2 || !isIntLitZero(args[0]) {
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
		if len(args) != 2 || !isIntLitZero(args[0]) {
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
