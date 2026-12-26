package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// wrapBinaryReplacement wraps a replacement containing binary operators (`||`, `&&`, `+`)
// in parentheses whenever the parent expression has higher or conflicting precedence.
func (a *analyzer) wrapBinaryReplacement(repl string) string {
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.BinaryExpr, *nixparse.HasAttrExpr:
		return "(" + repl + ")"
	}
	return repl
}

// PERF101: `builtins.sort (a: b: a < b)` bypasses C++ Nix's `prim_lessThan` fast path.
func (a *analyzer) checkSortLambdaLessThan(app *nixparse.AppExpr, cmpArg nixparse.Expr) {
	// Skip when wrapped in `reverseList (...)` so PERF052 handles the whole expression cleanly.
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, rArgs, ok := matchCall(pApp, "reverseList"); ok && len(rArgs) == 1 && nixparse.UnwrapParen(rArgs[0]) == app {
			return
		}
	}
	aParam, bParam, body, ok := extractTwoArgLambda(cmpArg)
	if !ok || aParam == bParam || aParam == "_" || bParam == "_" {
		return
	}
	body = nixparse.UnwrapParen(body)
	matched := false
	switch bn := body.(type) {
	case *nixparse.BinaryExpr:
		if bn.Op == nixparse.TokLt && isIdentNamed(bn.Left, aParam) && isIdentNamed(bn.Right, bParam) {
			matched = true
		}
	case *nixparse.AppExpr:
		if fn, args := nixparse.FlattenApp(bn); len(args) == 2 {
			if name, ok := nixparse.StaticCallPath(fn); ok && (name == "lessThan" || name == "builtins.lessThan") {
				if isIdentNamed(args[0], aParam) && isIdentNamed(args[1], bParam) {
					matched = true
				}
			}
		}
	}
	if !matched {
		return
	}
	a.emit("PERF101", cmpArg.GetSpan(),
		"`sort (a: b: a < b)` allocates two closure `Env` frames per O(n log n) comparison and misses C++ Nix's `prim_lessThan` fast path.",
		"Pass `builtins.lessThan` directly as the comparator.",
		&Fix{
			Title: "Replace `(a: b: a < b)` comparator with `builtins.lessThan`",
			Safe:  true,
			Edits: []TextEdit{{Start: cmpArg.GetSpan().Start, End: cmpArg.GetSpan().End, Replacement: "builtins.lessThan"}},
		})
}

func flattenConcatChain(e nixparse.Expr) []nixparse.Expr {
	b, ok := nixparse.UnwrapParen(e).(*nixparse.BinaryExpr)
	if !ok || b.Op != nixparse.TokConcat {
		return []nixparse.Expr{e}
	}
	left := flattenConcatChain(b.Left)
	right := flattenConcatChain(b.Right)
	return append(left, right...)
}

func isCheapPureAtom(e nixparse.Expr) bool {
	switch u := nixparse.UnwrapParen(e).(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit:
		return true
	case *nixparse.StringExpr:
		_, ok := u.StaticString()
		return ok
	case *nixparse.SelectExpr:
		if u.Default != nil {
			return false
		}
		for _, seg := range u.Path {
			if seg.IsDynamic {
				return false
			}
		}
		return isCheapPureAtom(u.Target)
	}
	return false
}

func isStaticFnRef(e nixparse.Expr) bool {
	_, ok := nixparse.StaticCallPath(e)
	return ok
}

// PERF102: `elem`/`any`/`all`/`length` over `a ++ b` allocates and copies the merged list.
func (a *analyzer) checkListConcatInConsumer(app *nixparse.AppExpr, kind string, args []nixparse.Expr) {
	var listArg nixparse.Expr
	if kind == "length" {
		if len(args) != 1 {
			return
		}
		listArg = args[0]
	} else {
		if len(args) != 2 {
			return
		}
		listArg = args[1]
	}
	parts := flattenConcatChain(listArg)
	if len(parts) < 2 {
		return
	}

	var fix *Fix
	var repl string
	switch kind {
	case "length":
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = "builtins.length " + formatAsArg(a.file, p)
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, " + "))
		fix = &Fix{
			Title: "Replace `length (a ++ b)` with `builtins.length a + builtins.length b`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		}
	case "elem":
		xText := formatAsArg(a.file, args[0])
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = fmt.Sprintf("builtins.elem %s %s", xText, formatAsArg(a.file, p))
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, " || "))
		if isCheapPureAtom(args[0]) {
			fix = &Fix{
				Title: "Short-circuit `elem x (a ++ b)` into `builtins.elem x a || builtins.elem x b`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	case "any", "all":
		op := " || "
		builtin := "builtins.any"
		if kind == "all" {
			op = " && "
			builtin = "builtins.all"
		}
		fText := formatAsArg(a.file, args[0])
		pieces := make([]string, len(parts))
		for i, p := range parts {
			pieces[i] = fmt.Sprintf("%s %s %s", builtin, fText, formatAsArg(a.file, p))
		}
		repl = a.wrapBinaryReplacement(strings.Join(pieces, op))
		if isStaticFnRef(args[0]) {
			fix = &Fix{
				Title: fmt.Sprintf("Short-circuit `%s f (a ++ b)` without concatenating lists", kind),
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
	}

	a.emit("PERF102", app.Span,
		fmt.Sprintf("`%s` over list concatenation (`++`) allocates and copies the combined list before traversing.", kind),
		fmt.Sprintf("Avoid the intermediate `++` copy: `%s`.", repl),
		fix)
}

// PERF103: `lib.count pred xs` runs pure-Nix `foldl'` instead of `builtins.length (builtins.filter pred xs)`.
func (a *analyzer) checkLibCount(app *nixparse.AppExpr, fnName string, predArg, listArg nixparse.Expr) {
	// Require explicit `lib.count` / `lib.lists.count` / `lists.count`, or bare `count` inside `with` scope,
	// to avoid false positives on user-defined `count` helpers.
	if fnName == "count" && a.withDepth == 0 {
		return
	}
	// Skip when parent is a PERF051 zero/non-zero comparison (`count pred xs == 0`, `> 0`, `!= 0`, `< 1`, `>= 1`).
	if pb, ok := a.enclosingNonParenParent().(*nixparse.BinaryExpr); ok {
		var numSide nixparse.Expr
		op := pb.Op
		if nixparse.UnwrapParen(pb.Left) == app {
			numSide = pb.Right
		} else if nixparse.UnwrapParen(pb.Right) == app {
			numSide = pb.Left
			op = flipComparison(pb.Op)
		}
		if numSide != nil {
			if ((op == nixparse.TokEq || op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0")) ||
				((op == nixparse.TokLt || op == nixparse.TokGeq) && isIntLitValue(numSide, "1")) {
				return
			}
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.length (builtins.filter %s %s)",
		formatAsArg(a.file, predArg), formatAsArg(a.file, listArg)))
	a.emit("PERF103", app.Span,
		"`lib.count pred xs` runs a pure-Nix `foldl'` with per-element closures instead of C++ `builtins.filter` + O(1) `builtins.length`.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `lib.count` with `builtins.length (builtins.filter ...)`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF104: Inline attrset literal dispatch `{ a = ...; b = ...; }.${x}` inside a lambda or loop.
func (a *analyzer) checkInlineAttrSetDispatch(sel *nixparse.SelectExpr) {
	if a.innerLambdaDepth == 0 && a.loopDepth == 0 {
		return
	}
	as, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || as.Legacy || len(as.Bindings) < 2 {
		return
	}
	hasDyn := false
	for _, seg := range sel.Path {
		if seg.IsDynamic {
			hasDyn = true
			break
		}
	}
	if !hasDyn {
		return
	}
	a.emit("PERF104", sel.Span,
		"Indexing an inline attrset literal dynamically (`{ ... }.${x}`) inside a lambda/loop allocates a fresh attrset and thunks on every invocation.",
		"Hoist the static lookup table to an outer `let` binding, or replace with an `if`/`else if` chain when branch bodies depend on lambda arguments.",
		nil)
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

// PERF106: Empty `let in expr` allocates an unused `Env` frame (and misses `env1AllocCache`).
func (a *analyzer) checkEmptyLetIn(le *nixparse.LetExpr) {
	if len(le.Bindings) != 0 || le.Body == nil {
		return
	}
	var fix *Fix
	header := a.file.Src[le.Span.Start:le.Body.GetSpan().Start]
	hasComment := strings.Contains(string(header), "#") || strings.Contains(string(header), "/*")
	bodyText := strings.TrimSpace(a.file.Slice(le.Body.GetSpan()))
	repl := bodyText
	switch a.parent().(type) {
	case *nixparse.AppExpr, *nixparse.SelectExpr, *nixparse.UnaryExpr,
		*nixparse.ListExpr, *nixparse.BinaryExpr, *nixparse.HasAttrExpr:
		switch le.Body.(type) {
		case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
			*nixparse.PathExpr, *nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.ParenExpr:
		default:
			repl = "(" + bodyText + ")"
		}
	}
	if !hasComment {
		fix = &Fix{
			Title: "Remove empty `let in` wrapper",
			Safe:  true,
			Edits: []TextEdit{{Start: le.Span.Start, End: le.Span.End, Replacement: repl}},
		}
	}
	a.emit("PERF106", le.Span,
		"Empty `let in expr` allocates a zero-slot `Env` frame on every evaluation (missing C++ Nix's size-1 `env1AllocCache`).",
		"Remove the empty `let in` wrapper.",
		fix)
}

// PERF107: `builtins.deepSeq` inside a fold re-traverses the entire accumulator in O(n^2 log n).
func (a *analyzer) checkDeepSeqInFold(app *nixparse.AppExpr) {
	if a.foldDepth == 0 {
		return
	}
	a.emit("PERF107", app.Span,
		"`builtins.deepSeq` inside a fold re-walks the entire accumulator graph with a fresh `std::set` on every iteration (O(n^2 log n)).",
		"Use `builtins.seq` on only the newly updated scalar/field inside the fold step, or move `builtins.deepSeq` outside the fold.",
		nil)
}

// PERF108: `builtins.scopedImport` bypasses `fileEvalCache` and leaks parsed ASTs.
func (a *analyzer) checkScopedImport(app *nixparse.AppExpr) {
	a.emit("PERF108", app.Span,
		"`builtins.scopedImport` bypasses Nix's `fileEvalCache` and `importResolutionCache`, re-parsing the file and permanently leaking AST nodes into `mem.exprs` per call.",
		"Use `import ./file.nix` returning a function `scope: ...` so Nix caches parsing and evaluation across calls.",
		nil)
}

// PERF109: `builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers.
func (a *analyzer) checkTryEvalInLoop(app *nixparse.AppExpr) {
	if a.loopDepth == 0 {
		return
	}
	a.emit("PERF109", app.Span,
		"`builtins.tryEval` inside a traversal loop unwinds C++ exceptions and registers Boehm GC finalizers (`ExceptionRef`) on every caught failure.",
		"Replace exception-driven control flow with explicit guards (`?`, `or`, `builtins.isAttrs`, `builtins.isNull`) where possible.",
		nil)
}

// PERF110: `stringLength`/`substring`/`unsafeDiscardStringContext` called on a path literal silently copies to `/nix/store`.
func (a *analyzer) checkPathInStringPrimop(app *nixparse.AppExpr, short string, args []nixparse.Expr) {
	var target nixparse.Expr
	switch short {
	case "stringLength", "unsafeDiscardStringContext":
		if len(args) != 1 {
			return
		}
		target = args[0]
	case "substring":
		if len(args) != 3 {
			return
		}
		target = args[2]
	default:
		return
	}
	p, ok := nixparse.UnwrapParen(target).(*nixparse.PathExpr)
	if !ok {
		return
	}
	a.emit("PERF110", app.Span,
		fmt.Sprintf("`builtins.%s` on path literal `%s` calls `coerceToString` with `copyToStore = true`, silently NAR-hashing and copying the path into `/nix/store` during evaluation.", short, strings.TrimSpace(a.file.Slice(p.Span))),
		"Convert with `builtins.toString` if you only need the source path string, or filter first with `lib.fileset` if a store path is intended.",
		nil)
}

// PERF111: Multi-dynamic attrset literal triggers O(K * (S + K) log(S + K)) repeated sorting in `ExprAttrs::eval`.
func (a *analyzer) checkMultiDynamicAttrSet(as *nixparse.AttrSetExpr) {
	if as.Legacy {
		return
	}
	dynCount := 0
	staticCount := 0
	for _, b := range as.Bindings {
		if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) > 0 {
			if ab.Path[0].IsDynamic {
				dynCount++
			} else {
				staticCount++
			}
		} else {
			staticCount++
		}
	}
	if dynCount >= 6 || (dynCount >= 3 && staticCount+dynCount >= 10) {
		a.emit("PERF111", as.Span,
			fmt.Sprintf("Attrset literal mixes %d dynamic keys with %d static keys, triggering O(K * (S + K) log(S + K)) re-sorting on legacy C++ Nix (< 2.24)/Lix.", dynCount, staticCount),
			"On legacy Nix/Lix, hoist the static base; on modern Nix (>= 2.24) and `iets`, keep the literal (avoid rewriting to `builtins.listToAttrs`, which increases allocations by +96%–148%).",
			nil)
	}
}

// PERF112: Repeated `lib.*` attribute lookups inside a loop callback lambda.
func (a *analyzer) checkUnhoistedLibSelectsInCallback(cb nixparse.Expr) {
	lam, ok := nixparse.UnwrapParen(cb).(*nixparse.LambdaExpr)
	if !ok {
		return
	}
	// If the lambda itself binds `lib`, don't flag.
	if lam.Param == "lib" {
		return
	}
	for _, fm := range lam.Formals {
		if fm.Name == "lib" {
			return
		}
	}
	libSelects := 0
	deepLibSelects := 0
	seen := make(map[string]bool)
	nixparse.Walk(lam.Body, func(e nixparse.Expr) bool {
		sel, ok := e.(*nixparse.SelectExpr)
		if !ok || sel.Default != nil {
			return true
		}
		if id, ok := nixparse.UnwrapParen(sel.Target).(*nixparse.Ident); ok && id.Name == "lib" && len(sel.Path) >= 1 && !sel.Path[0].IsDynamic {
			libSelects++
			key := "lib." + sel.Path[0].Static
			if len(sel.Path) >= 2 && !sel.Path[1].IsDynamic {
				deepLibSelects++
				key += "." + sel.Path[1].Static
			}
			seen[key] = true
			return false
		}
		return true
	})
	if libSelects >= 3 || deepLibSelects >= 2 {
		a.emit("PERF112", lam.Span,
			fmt.Sprintf("Loop callback performs %d repeated `lib.*` attribute lookups (%d distinct) on every element.", libSelects, len(seen)),
			"Hoist the functions once into lexical scope outside the loop using `let inherit (lib) ...; in` (turns repeated binary searches into O(1) lexical slot accesses).",
			nil)
	}
}
