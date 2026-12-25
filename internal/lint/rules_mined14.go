package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

func (a *analyzer) hasOverlappingFix(span nixparse.Span) bool {
	for _, d := range a.diags {
		if d.Fix == nil {
			continue
		}
		for _, ed := range d.Fix.Edits {
			if ed.Start < span.End && span.Start < ed.End {
				return true
			}
		}
	}
	return false
}

func (a *analyzer) hasOverlappingRule(span nixparse.Span, ruleID string) bool {
	for _, d := range a.diags {
		if d.RuleID != ruleID {
			continue
		}
		if d.Span.Start < span.End && span.Start < d.Span.End {
			return true
		}
	}
	return false
}

func (a *analyzer) maybeWrapUpdateExpr(expr string) string {
	p := a.parent()
	switch pn := p.(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.ListExpr, *nixparse.UnaryExpr, *nixparse.HasAttrExpr:
		return "(" + expr + ")"
	case *nixparse.BinaryExpr:
		switch pn.Op {
		case nixparse.TokConcat, nixparse.TokStar, nixparse.TokSlash, nixparse.TokPlus, nixparse.TokMinus:
			return "(" + expr + ")"
		case nixparse.TokUpdate:
			// `//` is right-associative, so wrap if this appears on the left of another `//`
			if pn.Left != nil {
				return "(" + expr + ")"
			}
		}
	}
	return expr
}

// PERF151: `lib.mergeAttrs a b` -> `a // b`.
func (a *analyzer) checkLibMergeAttrs(app *nixparse.AppExpr, fnName string, lhs, rhs nixparse.Expr) {
	if fnName == "mergeAttrs" && a.withDepth == 0 {
		return
	}
	// Skip when PERF002 already flagged the enclosing fold.
	if a.foldDepth > 0 && a.hasOverlappingRule(app.Span, "PERF002") {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	repl := a.maybeWrapUpdateExpr(fmt.Sprintf("%s // %s",
		formatAsUpdateOperand(a.file, lhs), formatAsUpdateOperand(a.file, rhs)))
	a.emit("PERF151", app.Span,
		fmt.Sprintf("`%s a b` calls a curried pure-Nix wrapper around the native C++ `//` operator.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.mergeAttrs` with native `//`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF152: `lib.replicate n x` -> `builtins.genList (_: x) n`.
func (a *analyzer) checkLibReplicate(app *nixparse.AppExpr, fnName string, countArg, elemArg nixparse.Expr) {
	if fnName == "replicate" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) {
		return
	}
	param := "_"
	if usesIdent(elemArg, "_") {
		param = freshParam("_i", freeVars(elemArg))
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.genList (%s: %s) %s",
		param, strings.TrimSpace(a.file.Slice(elemArg.GetSpan())), formatAsArg(a.file, countArg)))
	a.emit("PERF152", app.Span,
		fmt.Sprintf("`%s n x` calls a pure-Nix curried wrapper around `builtins.genList`.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.replicate` with `builtins.genList`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF153: `lib.flip f a b` -> `f b a` (and `lib.flip f a b c...` -> `f b a c...`).
func (a *analyzer) checkLibFlip(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if fnName == "flip" && a.withDepth == 0 {
		return
	}
	if len(args) < 3 || a.hasOverlappingFix(app.Span) {
		return
	}
	parts := make([]string, 0, len(args))
	parts = append(parts, formatAsArg(a.file, args[0]), formatAsArg(a.file, args[2]), formatAsArg(a.file, args[1]))
	for _, extra := range args[3:] {
		parts = append(parts, formatAsArg(a.file, extra))
	}
	repl := a.maybeWrapExpr(strings.Join(parts, " "))
	a.emit("PERF153", app.Span,
		fmt.Sprintf("Fully applied `%s f a b` allocates 3 curried closures and `Env` frames just to swap two arguments.", fnName),
		fmt.Sprintf("Apply directly: `%s`.", repl),
		&Fix{
			Title: "Inline fully applied `lib.flip`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF154: `lib.id x` -> `x` and `lib.const x y` -> `x`.
func (a *analyzer) checkLibIdOrConst(app *nixparse.AppExpr, fnName, short string, args []nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	if short == "id" && len(args) == 1 {
		repl := strings.TrimSpace(a.file.Slice(args[0].GetSpan()))
		a.emit("PERF154", app.Span,
			fmt.Sprintf("`%s x` invokes a pure-Nix identity function wrapper instead of using `x` directly.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Remove redundant `lib.id` call",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if short == "const" && len(args) == 2 {
		repl := strings.TrimSpace(a.file.Slice(args[0].GetSpan()))
		a.emit("PERF154", app.Span,
			fmt.Sprintf("`%s x y` invokes a curried pure-Nix constant combinator just to return `x`.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Inline fully applied `lib.const`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF057 upgrade: `lib.mapAttrsToList lib.nameValuePair s` ->
// `builtins.attrValues (builtins.mapAttrs (name: value: { inherit name value; }) s)`.
func (a *analyzer) checkMapAttrsToListNameValuePair(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	p, ok := nixparse.StaticCallPath(fnArg)
	if !ok {
		return
	}
	if p != "lib.nameValuePair" && p != "lib.attrsets.nameValuePair" && p != "attrsets.nameValuePair" &&
		!(p == "nameValuePair" && a.withDepth > 0) {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.attrValues (builtins.mapAttrs (name: value: { inherit name value; }) %s)",
		formatAsArg(a.file, setArg)))
	a.emit("PERF057", app.Span,
		"`mapAttrsToList nameValuePair s` calls pure-Nix `mapAttrsToList` and curried `nameValuePair` on every attribute.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `mapAttrsToList nameValuePair` with `builtins.attrValues (builtins.mapAttrs ...)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF057 upgrade: `lib.nameValuePair k v` inside any traversal loop (when not already covered by a parent fix).
func (a *analyzer) checkNameValuePairInLoop(app *nixparse.AppExpr, fnName string, nameArg, valArg nixparse.Expr) {
	if a.loopDepth == 0 {
		return
	}
	if fnName == "nameValuePair" && a.withDepth == 0 {
		return
	}
	if a.hasOverlappingFix(app.Span) || a.hasOverlappingRule(app.Span, "PERF057") {
		return
	}
	repl := fmt.Sprintf("{ name = %s; value = %s; }",
		strings.TrimSpace(a.file.Slice(nameArg.GetSpan())),
		strings.TrimSpace(a.file.Slice(valArg.GetSpan())))
	a.emit("PERF057", app.Span,
		fmt.Sprintf("Calling curried pure-Nix `%s` inside a traversal loop allocates extra closures and thunks per element.", fnName),
		fmt.Sprintf("Replace with inline attrset literal `%s`.", repl),
		&Fix{
			Title: "Replace `lib.nameValuePair` with inline `{ name = ...; value = ...; }` literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}
