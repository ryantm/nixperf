package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type loopFrame struct {
	bound map[string]bool // callback parameters + any inner let/rec/lambda bindings inside this loop
}

func collectCallbackLambdaParams(e nixparse.Expr, maxParams int) (map[string]bool, bool) {
	u := nixparse.UnwrapParen(e)
	lam, ok := u.(*nixparse.LambdaExpr)
	if !ok {
		return nil, false
	}
	params := make(map[string]bool)
	cur := lam
	for depth := 0; depth < maxParams && cur != nil; depth++ {
		if cur.Param != "" && cur.Param != "_" {
			params[cur.Param] = true
		}
		for _, fm := range cur.Formals {
			if fm.Name != "" && fm.Name != "_" {
				params[fm.Name] = true
			}
		}
		next, ok := nixparse.UnwrapParen(cur.Body).(*nixparse.LambdaExpr)
		if !ok {
			break
		}
		cur = next
	}
	return params, true
}

func (a *analyzer) pushLoopLocals(names map[string]bool) {
	if len(a.loopFrames) == 0 || len(names) == 0 {
		return
	}
	top := a.loopFrames[len(a.loopFrames)-1]
	for k := range names {
		if k != "" && k != "_" {
			top.bound[k] = true
		}
	}
}

func (a *analyzer) isInsideLoopInvariantSpan(sp nixparse.Span) bool {
	for _, prev := range a.loopInvSpans {
		if sp.Start >= prev.Start && sp.End <= prev.End {
			return true
		}
	}
	return false
}

// PERF228: Loop-invariant expensive pure computation inside a traversal callback.
func (a *analyzer) checkLoopInvariantExpensiveCall(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	if len(a.loopFrames) == 0 || a.withDepth > 0 || a.hasOverlappingFix(app.Span) || a.isInsideLoopInvariantSpan(app.Span) {
		return
	}
	sh := shortFnName(fnName)
	var minArgs int
	switch sh {
	case "filterAttrs", "mapAttrs", "mapAttrsToList", "sort", "splitString", "split", "recursiveUpdate":
		minArgs = 2
	case "unique", "flatten", "mergeAttrsList", "listToAttrs", "toJSON":
		minArgs = 1
	default:
		return
	}
	if len(args) != minArgs {
		return
	}
	// Require canonical builtins./lib. prefix or unambiguous lib name to avoid false positives on user helpers.
	if !(strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") ||
		sh == "filterAttrs" || sh == "mapAttrs" || sh == "mapAttrsToList" || sh == "splitString" ||
		sh == "recursiveUpdate" || sh == "mergeAttrsList" || sh == "listToAttrs" || sh == "toJSON") {
		return
	}
	// Skip trivial empty/constant arguments handled by static-folding rules.
	lastArg := args[len(args)-1]
	if isEmptyList(lastArg) || isEmptyAttrSet(lastArg) {
		return
	}
	if _, ok := staticDoubleQuotedString(lastArg); ok {
		return
	}

	// Collect all free variables of the entire call arguments.
	fvs := make(map[string]bool)
	for _, arg := range args {
		for k := range freeVars(arg) {
			fvs[k] = true
		}
	}
	// Must reference at least one non-builtin/non-lib dynamic variable (otherwise pure constant).
	hasDynamic := false
	for k := range fvs {
		if k != "lib" && k != "builtins" && k != "true" && k != "false" && k != "null" {
			hasDynamic = true
			break
		}
	}
	if !hasDynamic {
		return
	}
	// Ensure ZERO free variables are bound by any active loop callback frame (params or inner locals).
	for _, fr := range a.loopFrames {
		for k := range fvs {
			if fr.bound[k] {
				return
			}
		}
	}

	a.loopInvSpans = append(a.loopInvSpans, app.Span)
	a.emit("PERF228", app.Span,
		fmt.Sprintf("Loop-invariant `%s` inside a traversal callback does not depend on loop parameters and is recomputed on every iteration.", fnName),
		fmt.Sprintf("Hoist `%s ...` into a `let` binding outside the traversal so Nix evaluates it once.", fnName),
		nil)
}

// PERF229: Repeated identical pure parsing call (`fromJSON`/`fromTOML`/`importJSON`/`importTOML`)
// on the same variable/select path within the same file.
func (a *analyzer) checkRepeatedParseCallInFile(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	sh := shortFnName(fnName)
	switch sh {
	case "fromJSON", "fromTOML", "importJSON", "importTOML":
	default:
		return
	}
	if !(strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") ||
		sh == "fromJSON" || sh == "fromTOML" || sh == "importJSON" || sh == "importTOML") {
		return
	}
	// Extract a canonical key for simple path / select / PathExpr arguments.
	var argKey string
	u := nixparse.UnwrapParen(arg)
	if cp, ok := nixparse.StaticCallPath(u); ok {
		argKey = cp
	} else if pe, ok := u.(*nixparse.PathExpr); ok {
		if lit, static := pe.StaticPath(); static {
			argKey = lit
		}
	} else if innerApp, ok := u.(*nixparse.AppExpr); ok {
		// e.g. `builtins.fromJSON (builtins.readFile ./data.json)` — key on inner readFile path
		if _, rfArgs, ok := matchCall(innerApp, "readFile"); ok && len(rfArgs) == 1 {
			if cp, ok := nixparse.StaticCallPath(rfArgs[0]); ok {
				argKey = "readFile:" + cp
			}
		}
	}
	if argKey == "" {
		return
	}
	if a.repeatedParseCalls == nil {
		a.repeatedParseCalls = make(map[string]int)
	}
	key := sh + ":" + argKey
	a.repeatedParseCalls[key]++
	if a.repeatedParseCalls[key] == 2 {
		a.emit("PERF229", app.Span,
			fmt.Sprintf("`%s` is called multiple times on the same input (`%s`) in this file; Nix does not memoize separate parse calls.", fnName, argKey),
			fmt.Sprintf("Bind `parsed = %s %s;` once in a shared `let` and reuse the binding.", fnName, strings.TrimSpace(a.file.Slice(arg.GetSpan()))),
			nil)
	}
}
