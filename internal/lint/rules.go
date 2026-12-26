package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Options configures linting behavior.
type Options struct {
	EnabledRules  map[string]bool // if non-empty, only these rule IDs run
	DisabledRules map[string]bool // rule IDs to skip
	MinSeverity   Severity        // default SeverityInfo (include all)
}

func (o Options) ruleEnabled(id string, sev Severity) bool {
	if o.MinSeverity > 0 && sev < o.MinSeverity {
		return false
	}
	if len(o.EnabledRules) > 0 && !o.EnabledRules[id] {
		return false
	}
	if o.DisabledRules[id] {
		return false
	}
	return true
}

// AnalyzeFile runs all enabled lint rules on a parsed Nix file in a single AST pass.
func AnalyzeFile(f *nixparse.File, opts Options) []Diagnostic {
	if f == nil || f.Root == nil {
		return nil
	}
	a := &analyzer{
		file:   f,
		opts:   opts,
		supp:   parseSuppressions(f),
		scopes: []map[string]bool{{"builtins": true, "map": true, "import": true, "throw": true, "abort": true, "derivation": true}},
		scopeFrames: []scopeFrame{{
			id:       0,
			kind:     scopeGlobal,
			bindings: map[string]bool{"builtins": true, "map": true, "import": true, "throw": true, "abort": true, "derivation": true},
		}},
		parents: make([]nixparse.Expr, 0, 32),
	}
	a.visit(f.Root)
	a.checkFlakeLockDuplicateNixpkgs()
	a.checkNixOSModuleEagerIO()
	a.checkEGraphMultiStepFusion()
	return deduplicateSameSpan(a.diags)
}

type analyzer struct {
	file        *nixparse.File
	opts        Options
	supp        *suppressions
	diags       []Diagnostic
	scopes      []map[string]bool
	scopeFrames []scopeFrame
	nextScopeID int
	parents     []nixparse.Expr

	lambdaDepth      int // total enclosing lambdas
	innerLambdaDepth int // lambdas other than top-level file / fixpoint lambdas
	inFormalDefault  int // inside LambdaExpr Formal.Default (`{ x ? ... }:`)
	loopDepth        int // inside map/filter/fold/concatMap/mapAttrs/genList callback
	foldDepth        int // inside foldl'/foldl/foldr/foldlAttrs callback
	withDepth        int // inside `with`

	nixpkgsImports     int
	pkgsExtends        int
	staticReadFiles    map[string]int
	repeatedParseCalls map[string]int
	loopFrames         []*loopFrame
	loopInvSpans       []nixparse.Span
	absScopes          []map[string]absBinding
}

func (a *analyzer) parent() nixparse.Expr {
	if len(a.parents) == 0 {
		return nil
	}
	return a.parents[len(a.parents)-1]
}

func (a *analyzer) enclosingNonParenParent() nixparse.Expr {
	for i := len(a.parents) - 1; i >= 0; i-- {
		if _, isParen := a.parents[i].(*nixparse.ParenExpr); !isParen {
			return a.parents[i]
		}
	}
	return nil
}

func (a *analyzer) inScope(name string) bool {
	for i := len(a.scopeFrames) - 1; i >= 0; i-- {
		f := a.scopeFrames[i]
		if f.bindings[name] {
			return true
		}
		if f.kind == scopeWith && name == "lib" && (f.withNS == "pkgs" || f.withNS == "nixpkgs" || strings.HasSuffix(f.withNS, ".pkgs")) {
			return true
		}
	}
	return false
}

func (a *analyzer) pushScope(names map[string]bool) {
	a.scopes = append(a.scopes, names)
}

func (a *analyzer) popScope() {
	a.scopes = a.scopes[:len(a.scopes)-1]
}

func (a *analyzer) emit(ruleID string, span nixparse.Span, msg, suggestion string, fix *Fix) {
	meta, ok := LookupRule(ruleID)
	if !ok {
		return
	}
	if !a.opts.ruleEnabled(meta.ID, meta.Severity) {
		return
	}
	startPos := a.file.Lines.LineCol(span.Start)
	endOff := span.End
	if endOff > span.Start {
		endOff--
	}
	endPos := a.file.Lines.LineCol(endOff)
	if a.supp.isSuppressed(meta.ID, startPos.Line) {
		return
	}
	if suggestion == "" {
		suggestion = meta.FixGuide
	}
	snippet := strings.TrimSpace(a.file.LineText(startPos.Line))
	if len(snippet) > 160 {
		snippet = snippet[:157] + "..."
	}
	a.diags = append(a.diags, Diagnostic{
		File:       a.file.Path,
		RuleID:     meta.ID,
		RuleName:   meta.Name,
		Category:   meta.Category,
		Severity:   meta.Severity,
		Line:       startPos.Line,
		Col:        startPos.Col,
		EndLine:    endPos.Line,
		EndCol:     endPos.Col,
		Span:       span,
		Message:    msg,
		Impact:     meta.Impact,
		Suggestion: suggestion,
		DocsURL:    meta.DocsURL,
		Snippet:    snippet,
		Fix:        fix,
	})
}

func (a *analyzer) maybeWrapExpr(replacement string) string {
	p := a.parent()
	switch pn := p.(type) {
	case *nixparse.AppExpr:
		// If replacing the argument or fn of an AppExpr with an application or binary expr, wrap in parens.
		if strings.Contains(replacement, " ") {
			return "(" + replacement + ")"
		}
	case *nixparse.SelectExpr, *nixparse.UnaryExpr:
		if strings.Contains(replacement, " ") {
			return "(" + replacement + ")"
		}
	case *nixparse.ListExpr:
		if strings.Contains(replacement, " ") {
			return "(" + replacement + ")"
		}
	case *nixparse.BinaryExpr:
		if pn.Op != nixparse.TokArrow && pn.Op != nixparse.TokOrOr && pn.Op != nixparse.TokAndAnd {
			// If replacement is a binary expr like `s == {}`, wrap when inside higher-prec binary op.
			if strings.Contains(replacement, " == ") || strings.Contains(replacement, " != ") {
				return "(" + replacement + ")"
			}
		}
	}
	return replacement
}

func (a *analyzer) isOutermostApp(app *nixparse.AppExpr) bool {
	p := a.parent()
	if pApp, ok := p.(*nixparse.AppExpr); ok && pApp.Fn == app {
		return false
	}
	return true
}

func (a *analyzer) visit(e nixparse.Expr) {
	if e == nil {
		return
	}

	switch n := e.(type) {
	case *nixparse.AppExpr:
		if a.isOutermostApp(n) {
			a.checkApp(n)
		}
		a.parents = append(a.parents, n)
		// Track loop context when entering callback argument of traversal functions.
		fn, args := nixparse.FlattenApp(n)
		fnName, hasStatic := nixparse.StaticCallPath(fn)
		if a.isOutermostApp(n) && hasStatic && isTraversalFn(fn) && !a.isCallShadowed(fnName) && len(args) >= 2 {
			// Visit fn and non-callback args normally, callback arg with loopDepth++.
			a.visitTraversalApp(n, fn, args)
		} else {
			a.visit(n.Fn)
			a.visit(n.Arg)
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.BinaryExpr:
		a.checkBinary(n)
		a.checkFilterAttrsEmptyCheck(n)
		a.checkChainedStringPlus(n)
		a.checkChainedSameCondOptionalStringLit(n)
		a.checkComplementaryOptionalPair(n)
		a.parents = append(a.parents, n)
		a.visit(n.Left)
		a.visit(n.Right)
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.WithExpr:
		a.checkWith(n)
		a.parents = append(a.parents, n)
		a.visit(n.Namespace)
		withNS, _ := nixparse.StaticCallPath(n.Namespace)
		var withBindings map[string]bool
		withLit := false
		if as, ok := nixparse.UnwrapParen(n.Namespace).(*nixparse.AttrSetExpr); ok {
			withLit = true
			withBindings = make(map[string]bool, len(as.Bindings))
			addBindingNames(as.Bindings, withBindings)
		}
		a.pushScopeFrame(scopeWith, withBindings, nil, false, withNS, withLit)
		a.withDepth++
		a.visit(n.Body)
		a.withDepth--
		a.popScopeFrame()
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.AttrSetExpr:
		a.checkAttrSet(n)
		a.checkMultiDynamicAttrSet(n)
		if n.Rec || n.Legacy {
			a.checkRecursiveTailBindings(n.Bindings)
		}
		a.parents = append(a.parents, n)
		if n.Rec || n.Legacy {
			sc := make(map[string]bool)
			addBindingNames(n.Bindings, sc)
			std := a.classifyStandardBindings(n.Bindings)
			a.pushScope(sc)
			a.pushScopeFrame(scopeRec, sc, std, false, "", false)
			a.pushLoopLocals(sc)
		}
		a.visitBindings(n.Bindings)
		if n.Rec || n.Legacy {
			a.popScopeFrame()
			a.popScope()
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.LetExpr:
		a.checkEmptyLetIn(n)
		a.checkRecursiveTailBindings(n.Bindings)
		a.checkLetDeforestation(n)
		a.checkClosureEnvSpaceLeak(n)
		a.parents = append(a.parents, n)
		sc := make(map[string]bool)
		addBindingNames(n.Bindings, sc)
		std := a.classifyStandardBindings(n.Bindings)
		a.pushScope(sc)
		a.pushScopeFrame(scopeLet, sc, std, false, "", false)
		a.pushLoopLocals(sc)
		a.buildAbsScope(n.Bindings)
		a.visitBindings(n.Bindings)
		a.visit(n.Body)
		a.absScopes = a.absScopes[:len(a.absScopes)-1]
		a.popScopeFrame()
		a.popScope()
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.LambdaExpr:
		isTopFileLambda := a.enclosingNonParenParent() == nil
		isOneShot := isTopFileLambda || a.isFixpointOrBuilderLambda(n)
		a.parents = append(a.parents, n)
		sc := make(map[string]bool)
		if n.Param != "" {
			sc[n.Param] = true
		}
		for _, fm := range n.Formals {
			sc[fm.Name] = true
		}
		kind := scopeLambda
		if n.HasFormals {
			kind = scopeFormal
		}
		a.pushScope(sc)
		a.pushScopeFrame(kind, sc, nil, isTopFileLambda, "", false)
		a.pushLoopLocals(sc)
		for _, fm := range n.Formals {
			if fm.Default != nil {
				a.inFormalDefault++
				a.visit(fm.Default)
				a.inFormalDefault--
			}
		}
		a.lambdaDepth++
		if !isOneShot {
			a.innerLambdaDepth++
		}
		a.visit(n.Body)
		if !isOneShot {
			a.innerLambdaDepth--
		}
		a.lambdaDepth--
		a.popScopeFrame()
		a.popScope()
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.StringExpr:
		a.checkString(n)
		a.parents = append(a.parents, n)
		for _, part := range n.Parts {
			if part.IsExpr {
				a.visit(part.Expr)
			}
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.PathExpr:
		a.parents = append(a.parents, n)
		for _, part := range n.Parts {
			if part.IsExpr {
				a.visit(part.Expr)
			}
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.ListExpr:
		a.parents = append(a.parents, n)
		for _, el := range n.Elems {
			a.visit(el)
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.IfExpr:
		a.checkIfHasPrefixSuffixRemove(n)
		a.checkIfHasAttrGetAttrElse(n)
		a.parents = append(a.parents, n)
		a.visit(n.Cond)
		a.visit(n.Then)
		a.visit(n.Else)
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.AssertExpr:
		a.parents = append(a.parents, n)
		a.visit(n.Cond)
		a.visit(n.Body)
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.SelectExpr:
		a.checkImpureEvalCacheBusterSelect(n)
		a.checkInlineAttrSetDispatch(n)
		a.checkPartitionSingleSide(n)
		a.parents = append(a.parents, n)
		a.visit(n.Target)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				a.visit(seg.Dynamic)
			}
		}
		if n.Default != nil {
			a.visit(n.Default)
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.HasAttrExpr:
		a.checkHasAttrOpOfMapAttrs(n)
		a.checkStaticHasAttrOpLiteral(n)
		a.parents = append(a.parents, n)
		a.visit(n.Target)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				a.visit(seg.Dynamic)
			}
		}
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.UnaryExpr:
		a.parents = append(a.parents, n)
		a.visit(n.Expr)
		a.parents = a.parents[:len(a.parents)-1]
		return

	case *nixparse.ParenExpr:
		a.parents = append(a.parents, n)
		a.visit(n.Expr)
		a.parents = a.parents[:len(a.parents)-1]
		return
	}
}

func (a *analyzer) visitBindings(bindings []nixparse.Binding) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			// Check PERF016: src = ./. or ../. (skip when wrapped inside cleanSourceWith / fileset.toSource / filterSource)
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic && nb.Path[0].Static == "src" && !a.isInsideSourceFilterAttrSet() {
				if p, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
					if lit, static := p.StaticPath(); static && isRootOrParentPath(lit) {
						a.emit("PERF016", nb.Span,
							fmt.Sprintf("Unfiltered `src = %s` copies the entire working/parent tree into the Nix store on evaluation.", lit),
							fmt.Sprintf("Wrap with `lib.cleanSource %s`, `lib.fileset.toSource`, or `builtins.path { path = %s; filter = ...; }`.", lit, lit),
							nil)
					}
				}
			}
			// Check PERF236: indirect unfiltered repo-root taint flowing into `src = <var>;`
			a.checkTaintedSrcBinding(nb)
			// Check PERF083: dynamic `imports = ... readDir/listFilesRecursive ...`
			a.checkModuleDynamicImports(nb)
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					a.visit(seg.Dynamic)
				}
			}
			a.visit(nb.Value)
		case *nixparse.InheritBinding:
			// PERF095: single-attr `inherit (expr) a;` inside loop allocates extra Env + thunk
			a.checkSingleAttrInheritFromInLoop(nb)
			if nb.From != nil {
				a.visit(nb.From)
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					a.visit(seg.Dynamic)
				}
			}
		}
	}
}

func (a *analyzer) visitTraversalApp(app *nixparse.AppExpr, fn nixparse.Expr, args []nixparse.Expr) {
	a.visit(fn)
	fnName, _ := nixparse.StaticCallPath(fn)
	isFold := isFoldFn(fnName) || shortFnName(fnName) == "foldlAttrs"
	// First arg is the callback for map/filter/concatMap/foldl'/foldr/any/all/genList/mapAttrs/filterAttrs.
	cbIdx := 0
	if shortFnName(fnName) == "forEach" || shortFnName(fnName) == "genAttrs" || shortFnName(fnName) == "concatMapStringsSep" || shortFnName(fnName) == "concatMapAttrsStringSep" {
		cbIdx = 1
	}
	for i, arg := range args {
		if i == cbIdx {
			a.checkUnhoistedLibSelectsInCallback(arg)
			maxParams := 1
			sh := shortFnName(fnName)
			if isFold || sh == "mapAttrs" || sh == "filterAttrs" || sh == "mapAttrsToList" || sh == "mapAttrs'" || sh == "concatMapAttrs" || sh == "imap0" || sh == "imap1" || sh == "concatImapStrings" || sh == "concatImapStringsSep" || sh == "concatMapAttrsStringSep" {
				maxParams = 2
			}
			if sh == "foldlAttrs" {
				maxParams = 3
			}
			pushedFrame := false
			if params, ok := collectCallbackLambdaParams(arg, maxParams); ok {
				a.loopFrames = append(a.loopFrames, &loopFrame{bound: params})
				pushedFrame = true
			}
			a.loopDepth++
			if isFold {
				a.foldDepth++
			}
			a.visit(arg)
			if isFold {
				a.foldDepth--
			}
			a.loopDepth--
			if pushedFrame {
				a.loopFrames = a.loopFrames[:len(a.loopFrames)-1]
			}
		} else {
			a.visit(arg)
		}
	}
}

func isTraversalFn(fn nixparse.Expr) bool {
	name, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return false
	}
	switch shortFnName(name) {
	case "map", "filter", "concatMap", "foldl'", "foldl", "foldr", "fold", "foldlAttrs",
		"any", "all", "genList", "mapAttrs", "filterAttrs", "concatMapStrings",
		"concatMapStringsSep", "concatMapAttrsStringSep", "genAttrs", "forEach":
		return true
	}
	return false
}

func shortFnName(full string) string {
	if idx := strings.LastIndex(full, "."); idx >= 0 {
		return full[idx+1:]
	}
	return full
}

func isBuiltinOrLib(full, name string) bool {
	return full == name || full == "builtins."+name || full == "lib."+name ||
		strings.HasSuffix(full, "."+name) && (strings.HasPrefix(full, "lib.") || strings.HasPrefix(full, "builtins."))
}

// checkApp inspects outermost function applications for PERF001-PERF017, PERF020-PERF024.
func (a *analyzer) checkApp(app *nixparse.AppExpr) {
	fn, args := nixparse.FlattenApp(app)
	fnName, hasStaticFn := nixparse.StaticCallPath(fn)

	// Check PERF015 (`extend`/`appendOverlays`) and PERF169 (`overrideAttrs`/`override`)
	if sel, ok := nixparse.UnwrapParen(fn).(*nixparse.SelectExpr); ok && len(sel.Path) == 1 && !sel.Path[0].IsDynamic {
		method := sel.Path[0].Static
		if (method == "extend" || method == "appendOverlays") && len(args) >= 1 {
			a.checkPkgsExtend(app, sel, method, args)
		}
		if (method == "overrideAttrs" || method == "override") && len(args) >= 1 {
			a.checkChainedPackageOverride(app, sel, method)
		}
	}

	if !hasStaticFn {
		return
	}

	// Soundness guard: never apply builtin/lib rewrite or lint rules when the callee is lexically or `with`-shadowed.
	if a.isCallShadowed(fnName) {
		return
	}

	// PERF202: deprecated `lib.overrideDerivation` and no-op `.override { }` / `.overrideAttrs { }`
	a.checkDeprecatedOverrideDerivationOrNoop(app, fn, fnName, args)

	// PERF200: empty-collection combinators (`genAttrs [ ]`, `filterAttrs _ { }`, `mapAttrsToList _ { }`, `foldl' _ init [ ]`, etc.)
	if a.checkEmptyCollectionCombinator(app, fnName, shortFnName(fnName), args) {
		return
	}
	// PERF199: identity `concatMap`
	if a.checkIdentityConcatMap(app, fnName, shortFnName(fnName), args) {
		return
	}
	// PERF203: `lib.generators.toJSON { } x` -> `builtins.toJSON x`
	if len(args) == 2 && (fnName == "lib.generators.toJSON" || fnName == "generators.toJSON") {
		a.checkGeneratorsToJSONWrapper(app, fnName, args[0], args[1])
	}
	// PERF204: static `lib.escapeRegex` / `lib.escapeXML`
	if len(args) == 1 && (fnName == "lib.escapeRegex" || fnName == "lib.strings.escapeRegex" || fnName == "strings.escapeRegex" || fnName == "escapeRegex" ||
		fnName == "lib.escapeXML" || fnName == "lib.strings.escapeXML" || fnName == "strings.escapeXML" || fnName == "escapeXML") {
		a.checkStaticEscapeRegexOrXML(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF205: static `lib.versionOlder` / `lib.versionAtLeast`
	if len(args) == 2 && (fnName == "lib.versionOlder" || fnName == "lib.strings.versionOlder" || fnName == "strings.versionOlder" || fnName == "versionOlder" ||
		fnName == "lib.versionAtLeast" || fnName == "lib.strings.versionAtLeast" || fnName == "strings.versionAtLeast" || fnName == "versionAtLeast") {
		a.checkStaticVersionCompare(app, fnName, shortFnName(fnName), args[0], args[1])
	}
	// PERF206: trivial `builtins.partition p [ ]`, `builtins.groupBy f [ ]`, `builtins.sort cmp [ ]` / `[ x ]`
	if len(args) == 2 && (isBuiltinOrLib(fnName, "partition") || isBuiltinOrLib(fnName, "groupBy") || isBuiltinOrLib(fnName, "sort")) {
		if a.checkEmptyBuiltinPartitionSortGroupBy(app, fnName, shortFnName(fnName), args[1]) {
			return
		}
	}
	// PERF207: static `lib.showAttrPath [ "a" "b" ]`
	if len(args) == 1 && (fnName == "lib.showAttrPath" || fnName == "lib.attrsets.showAttrPath" || fnName == "lib.strings.showAttrPath" || fnName == "showAttrPath") {
		a.checkStaticShowAttrPath(app, fnName, args[0])
	}
	// PERF208: static `builtins.baseNameOf` / `builtins.dirOf`
	if len(args) == 1 && (isBuiltinOrLib(fnName, "baseNameOf") || isBuiltinOrLib(fnName, "dirOf")) {
		a.checkStaticBaseNameOrDirOf(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF209: trivial `builtins.toJSON` / `builtins.typeOf`
	if len(args) == 1 && (isBuiltinOrLib(fnName, "toJSON") || isBuiltinOrLib(fnName, "typeOf")) {
		a.checkStaticToJSONOrTypeOf(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF210: unlocked remote `builtins.getFlake` and `builtins.trace` / `lib.traceVal*` in loops
	if len(args) == 1 && (fnName == "builtins.getFlake" || fnName == "getFlake") {
		a.checkUnpinnedGetFlake(app, fnName, args[0])
	}
	if (len(args) == 2 && (fnName == "builtins.trace" || fnName == "trace")) ||
		(len(args) >= 1 && (fnName == "lib.traceVal" || fnName == "lib.traceValSeq" || fnName == "lib.traceValSeqN" || fnName == "lib.debug.traceVal")) {
		a.checkTraceInLoop(app, fnName)
	}
	// PERF212: trivial `lib.naturalSort` / `lib.sortOn`
	if len(args) == 1 && (fnName == "lib.naturalSort" || fnName == "lib.lists.naturalSort" || fnName == "lists.naturalSort" || fnName == "naturalSort") {
		a.checkTrivialNaturalSortOrSortOn(app, fnName, "naturalSort", args[0])
	}
	if len(args) == 2 && (fnName == "lib.sortOn" || fnName == "lib.lists.sortOn" || fnName == "lists.sortOn" || fnName == "sortOn") {
		a.checkTrivialNaturalSortOrSortOn(app, fnName, "sortOn", args[1])
	}
	// PERF213: empty `lib.zipAttrs [ ]` / `lib.zipAttrsWith f [ ]` / `lib.toShellVars { }`
	switch shortFnName(fnName) {
	case "zipAttrs", "zipAttrsWith", "toShellVars":
		if fnName == shortFnName(fnName) || strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "attrsets.") || strings.HasPrefix(fnName, "strings.") {
			a.checkEmptyZipAttrsOrShellVars(app, fnName, shortFnName(fnName), args)
		}
	}
	// PERF214: static `lib.strings.charToInt "A"`
	if len(args) == 1 && (fnName == "lib.strings.charToInt" || fnName == "strings.charToInt" || fnName == "lib.charToInt" || fnName == "charToInt") {
		a.checkStaticCharToInt(app, fnName, args[0])
	}
	// PERF215: static `builtins.length [ ... ]` / `builtins.tail [ ... ]`
	if len(args) == 1 && (isBuiltinOrLib(fnName, "length") || isBuiltinOrLib(fnName, "tail")) {
		a.checkStaticLengthOrTailLiteralList(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF216: static `builtins.attrValues { ... }`
	if len(args) == 1 && isBuiltinOrLib(fnName, "attrValues") {
		a.checkStaticAttrValuesLiteral(app, fnName, args[0])
	}
	// PERF217: static `builtins.hasAttr "k" { ... }`
	if len(args) == 2 && isBuiltinOrLib(fnName, "hasAttr") {
		a.checkStaticHasAttrCallLiteral(app, fnName, args[0], args[1])
	}
	// PERF218: `builtins.genList f 0` -> `[ ]`
	if len(args) == 2 && isBuiltinOrLib(fnName, "genList") {
		a.checkEmptyGenListZero(app, fnName, args[1])
	}

	// PERF001, PERF002, PERF003, PERF004, PERF013, PERF026, PERF028, PERF053, PERF055, PERF115, PERF176, PERF233 & PERF237: Fold rules
	if len(args) == 3 && isFoldFn(fnName) {
		a.checkFold(app, fnName, args[0], args[1], args[2])
		a.checkFoldCountLength(app, fnName, args[0], args[1], args[2])
		a.checkFoldlWHNFThunkLeak(app, fnName, args[0], args[1], false)
		a.checkInterproceduralQuadraticFold(app, fnName, args[0])
	}
	if (len(args) == 2 || len(args) == 3) && isFoldFn(fnName) {
		a.checkFoldlLambdaArith(app, fnName, args[0], args[1])
	}
	// PERF001-PERF004, PERF046, PERF055, PERF097, PERF233 & PERF237: foldlAttrs rules
	if len(args) == 3 && (fnName == "foldlAttrs" || fnName == "lib.foldlAttrs" || fnName == "lib.attrsets.foldlAttrs") {
		a.checkFoldlAttrs(app, fnName, args[0], args[1], args[2])
		a.checkFoldlAttrsUnusedValue(app, args[0], args[1], args[2])
		a.checkFoldlWHNFThunkLeak(app, fnName, args[0], args[1], true)
		a.checkInterproceduralQuadraticFold(app, fnName, args[0])
	}

	// PERF045 & PERF185: static/dynamic literal path passed to attrByPath/hasAttrByPath/getAttrFromPath/setAttrByPath
	a.checkStaticAttrPathHelper(app, fnName, args)
	a.checkDynamicAttrPathHelper(app, fnName, args)

	// PERF047 & PERF097: `lib.concatMapAttrsStringSep` unused key / unused value
	if len(args) == 3 && (fnName == "concatMapAttrsStringSep" || fnName == "lib.concatMapAttrsStringSep" || fnName == "lib.strings.concatMapAttrsStringSep") {
		a.checkConcatMapAttrsStringSepUnusedKey(app, args[0], args[1], args[2])
		a.checkConcatMapAttrsStringSepUnusedValue(app, args[0], args[1], args[2])
	}

	// PERF048 & PERF094: `concatMap` checks
	if len(args) == 2 && isBuiltinOrLib(fnName, "concatMap") {
		a.checkConcatMapSingletonOrFilter(app, args[0], args[1])
		a.checkEtaReducibleLoopCallback(app, fnName, args[0], args[1])
	}

	// PERF049: identity `concatMapStringsSep` / `concatMapStrings`
	if isBuiltinOrLib(fnName, "concatMapStringsSep") || isBuiltinOrLib(fnName, "concatMapStrings") {
		a.checkIdentityConcatMapStrings(app, shortFnName(fnName), args)
	}

	// PERF052, PERF076 & PERF162: `lib.reverseList` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "reverseList") {
		a.checkReverseListOfSort(app, args[0])
		a.checkDoubleReverseList(app, args[0])
		a.checkLibReverseLiteral(app, fnName, args[0])
	}
	// PERF162: `lib.intersperse sep [ ... ]`
	if len(args) == 2 && (fnName == "lib.intersperse" || fnName == "lib.lists.intersperse" || fnName == "lists.intersperse" || fnName == "intersperse") {
		a.checkLibIntersperseLiteral(app, fnName, args[0], args[1])
	}
	// PERF159, PERF164, PERF165 & PERF189: static & loop-body `lib.hasPrefix`/`hasSuffix`/`hasInfix`/`removePrefix`/`removeSuffix`
	if len(args) == 2 && (fnName == "lib.hasPrefix" || fnName == "lib.strings.hasPrefix" || fnName == "strings.hasPrefix" || fnName == "hasPrefix") {
		if !a.checkStaticRemoveOrHasStringOp(app, fnName, "hasPrefix", args[0], args[1]) {
			a.checkLibHasPrefixStaticInLoop(app, fnName, args[0], args[1])
		}
	}
	if len(args) == 2 && (fnName == "lib.hasSuffix" || fnName == "lib.strings.hasSuffix" || fnName == "strings.hasSuffix" || fnName == "hasSuffix") {
		if !a.checkStaticRemoveOrHasStringOp(app, fnName, "hasSuffix", args[0], args[1]) {
			a.checkLibHasSuffixStaticInLoop(app, fnName, args[0], args[1])
		}
	}
	if len(args) == 2 && (fnName == "lib.hasInfix" || fnName == "lib.strings.hasInfix" || fnName == "strings.hasInfix" || fnName == "hasInfix") {
		if !a.checkStaticRemoveOrHasStringOp(app, fnName, "hasInfix", args[0], args[1]) {
			a.checkLibHasInfixStaticInLoop(app, fnName, args[0], args[1])
		}
	}
	if len(args) == 2 && (fnName == "lib.removePrefix" || fnName == "lib.strings.removePrefix" || fnName == "strings.removePrefix" || fnName == "removePrefix") {
		a.checkStaticRemoveOrHasStringOp(app, fnName, "removePrefix", args[0], args[1])
	}
	if len(args) == 2 && (fnName == "lib.removeSuffix" || fnName == "lib.strings.removeSuffix" || fnName == "strings.removeSuffix" || fnName == "removeSuffix") {
		a.checkStaticRemoveOrHasStringOp(app, fnName, "removeSuffix", args[0], args[1])
	}
	// PERF076 upgrade: `lib.and a b` / `lib.or a b`
	if len(args) == 2 && (fnName == "lib.and" || fnName == "lib.trivial.and" || fnName == "lib.or" || fnName == "lib.trivial.or") {
		a.checkLibAndOr(app, fnName, shortFnName(fnName), args[0], args[1])
	}

	// PERF076, PERF132 & PERF211: `lib.take` / `lib.drop` / `lib.init`
	if len(args) == 2 && (isBuiltinOrLib(fnName, "take") || isBuiltinOrLib(fnName, "drop")) {
		a.checkZeroTakeOrDrop(app, shortFnName(fnName), args[0], args[1])
		if !a.checkStaticLiteralListSlice(app, fnName, shortFnName(fnName), args) && shortFnName(fnName) == "drop" {
			a.checkLibDropOne(app, fnName, args[0], args[1])
		}
	}
	if len(args) == 1 && (fnName == "lib.init" || fnName == "lib.lists.init" || fnName == "lists.init" || fnName == "init") {
		a.checkStaticLiteralListSlice(app, fnName, "init", args)
	}
	if len(args) == 2 && (fnName == "lib.removePrefix" || fnName == "lib.strings.removePrefix" || fnName == "strings.removePrefix" || (fnName == "removePrefix" && a.withDepth > 0) ||
		fnName == "lib.removeSuffix" || fnName == "lib.strings.removeSuffix" || fnName == "strings.removeSuffix" || (fnName == "removeSuffix" && a.withDepth > 0)) {
		a.checkNoopRemovePrefixSuffix(app, fnName, shortFnName(fnName), args[0], args[1])
	}
	if len(args) == 3 && (fnName == "lib.sublist" || fnName == "lib.lists.sublist" || fnName == "lists.sublist" || (fnName == "sublist" && a.withDepth > 0)) {
		a.checkZeroSublist(app, fnName, args[1])
	}

	// PERF150: redundant double idempotent lib calls (`flatten`, `toLower`, `toUpper`, `trim`, `cleanSource`)
	if len(args) == 1 {
		sh := shortFnName(fnName)
		if sh == "flatten" || sh == "toLower" || sh == "toUpper" || sh == "trim" || sh == "cleanSource" {
			a.checkDoubleIdempotentCall(app, fnName, sh, args[0])
		}
	}

	// PERF098: `lib.forEach xs f` -> `builtins.map f xs`
	if len(args) == 2 && (fnName == "lib.forEach" || fnName == "lib.lists.forEach" || fnName == "forEach") {
		a.checkLibForEach(app, args[0], args[1])
	}

	// PERF099, PERF177 & PERF201: `builtins.concatStringsSep` checks
	if len(args) == 2 && isBuiltinOrLib(fnName, "concatStringsSep") {
		if !a.checkSingletonStringConcatStringsSep(app, fnName, args[1]) {
			a.checkConcatStringsLiteralList(app, args[0], args[1])
			a.checkConcatStringsSepOfOptional(app, args[1])
		}
	}
	// PERF178: `lib.findFirst (x: x == "lit") def xs`
	if len(args) == 3 && (fnName == "lib.findFirst" || fnName == "lib.lists.findFirst" || fnName == "lists.findFirst" || fnName == "findFirst") {
		a.checkFindFirstEqLiteral(app, fnName, args[0], args[1], args[2])
	}
	// PERF179: static `lib.versions.major`/`minor`/`patch`/`majorMinor`
	if len(args) == 1 && (fnName == "lib.versions.major" || fnName == "versions.major" ||
		fnName == "lib.versions.minor" || fnName == "versions.minor" ||
		fnName == "lib.versions.patch" || fnName == "versions.patch" ||
		fnName == "lib.versions.majorMinor" || fnName == "versions.majorMinor") {
		a.checkStaticLibVersions(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF191: static build-flag helpers (`cmakeBool`, `cmakeFeature`, `mesonBool`, `mesonEnable`, `mesonOption`, `enableFeature*`, `withFeature*`)
	switch shortFnName(fnName) {
	case "cmakeBool", "cmakeFeature", "mesonBool", "mesonEnable", "mesonOption",
		"enableFeature", "enableFeatureAs", "withFeature", "withFeatureAs":
		if fnName == shortFnName(fnName) || strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "strings.") {
			a.checkStaticBuildFlagHelper(app, fnName, shortFnName(fnName), args)
		}
	}
	// PERF192: trivial `lib.fileset.unions [ ]` / `[ a b ]`
	if len(args) == 1 && (fnName == "lib.fileset.unions" || fnName == "fileset.unions") {
		a.checkTrivialFilesetUnions(app, fnName, args[0])
	}
	// PERF193: static `lib.versions.pad` and `lib.fixedWidthNumber`
	if len(args) == 2 && (fnName == "lib.versions.pad" || fnName == "versions.pad") {
		a.checkStaticVersionsPad(app, fnName, args[0], args[1])
	}
	if len(args) == 2 && (fnName == "lib.fixedWidthNumber" || fnName == "lib.strings.fixedWidthNumber" || fnName == "strings.fixedWidthNumber" || fnName == "fixedWidthNumber") {
		a.checkStaticFixedWidthNumber(app, fnName, args[0], args[1])
	}
	// PERF194: static `lib.getName` / `lib.getVersion`
	if len(args) == 1 && (fnName == "lib.getName" || fnName == "lib.strings.getName" || fnName == "strings.getName" || fnName == "getName" ||
		fnName == "lib.getVersion" || fnName == "lib.strings.getVersion" || fnName == "strings.getVersion" || fnName == "getVersion") {
		a.checkStaticGetNameOrVersion(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF195: `lib.matchAttrs { shallow } s`
	if len(args) == 2 && (fnName == "lib.matchAttrs" || fnName == "lib.attrsets.matchAttrs" || fnName == "attrsets.matchAttrs" || fnName == "matchAttrs") {
		a.checkMatchAttrsShallowLiteral(app, fnName, args[0], args[1])
	}
	// PERF196: `lib.boolToYesNo`, `lib.mapNullable`, `lib.concat`
	if len(args) == 1 && (fnName == "lib.boolToYesNo" || fnName == "lib.trivial.boolToYesNo" || fnName == "trivial.boolToYesNo" || fnName == "boolToYesNo") {
		a.checkLibBoolToYesNo(app, fnName, args[0])
	}
	if len(args) == 2 && (fnName == "lib.mapNullable" || fnName == "lib.trivial.mapNullable" || fnName == "trivial.mapNullable" || fnName == "mapNullable") {
		a.checkLibMapNullable(app, fnName, args[0], args[1])
	}
	if len(args) == 2 && (fnName == "lib.concat" || fnName == "lib.trivial.concat" || fnName == "trivial.concat" || fnName == "concat") {
		a.checkLibConcatBinary(app, fnName, args[0], args[1])
	}
	// PERF197: static `lib.toHexString` / `lib.fromHexString` and zero-count `lib.takeEnd` / `lib.dropEnd`
	switch shortFnName(fnName) {
	case "toHexString", "fromHexString", "takeEnd", "dropEnd":
		if fnName == shortFnName(fnName) || strings.HasPrefix(fnName, "lib.") || strings.HasPrefix(fnName, "trivial.") || strings.HasPrefix(fnName, "lists.") {
			a.checkStaticHexOrEndSlice(app, fnName, shortFnName(fnName), args)
		}
	}
	// PERF198: trivial `lib.unique [ ]` / `[ x ]` and redundant `lib.uniqueStrings`
	if len(args) == 1 && (fnName == "lib.unique" || fnName == "lib.lists.unique" || fnName == "lists.unique" || fnName == "unique" ||
		fnName == "lib.uniqueStrings" || fnName == "lib.lists.uniqueStrings" || fnName == "lists.uniqueStrings" || fnName == "uniqueStrings") {
		a.checkTrivialUniqueOrUniqueStrings(app, fnName, shortFnName(fnName), args[0])
	}

	// PERF100: `builtins.fetchGit` with remote URL and no `shallow = true`
	if len(args) == 1 && (fnName == "builtins.fetchGit" || fnName == "fetchGit") {
		a.checkNonShallowFetchGit(app, args[0])
	}

	// PERF054: redundant `lib.unique (attrNames ...)` / `lib.unique (lib.unique ...)`
	if len(args) == 1 && isBuiltinOrLib(fnName, "unique") {
		a.checkRedundantUnique(app, args[0])
	}

	// PERF029, PERF058, PERF076, PERF094, PERF143 & PERF170: `map` checks
	if len(args) == 2 && (fnName == "map" || fnName == "builtins.map" || fnName == "lib.map") {
		a.checkMapAttrNamesGetAttr(app, args[0], args[1])
		a.checkMapAttrOfFilterHasAttr(app, args[0], args[1])
		a.checkIdentityMap(app, args[0], args[1])
		a.checkNestedInlineMap(app, args[0], args[1])
		a.checkEtaReducibleLoopCallback(app, fnName, args[0], args[1])
		a.checkMapStaticSplitString(app, args[0], args[1])
	}

	// PERF076, PERF133 & PERF171: `mapAttrs` checks
	if len(args) == 2 && isBuiltinOrLib(fnName, "mapAttrs") {
		if !a.checkMapAttrsOfGenAttrs(app, false, args[0], args[1]) {
			a.checkMapAttrsEmpty(app, args[1])
			a.checkIdentityMapAttrs(app, args[0], args[1])
			a.checkNestedInlineMapAttrs(app, args[0], args[1])
		}
	}

	// PERF076 & PERF102: `length` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "length") {
		a.checkLengthOfLengthPreserving(app, args[0])
		a.checkListConcatInConsumer(app, "length", args)
	}

	// PERF076: `builtins.toString "literal"` and `builtins.hasAttr k (builtins.mapAttrs f s)`
	if len(args) == 1 && (fnName == "builtins.toString" || fnName == "toString") {
		a.checkToStringOnStringLiteral(app, args[0])
	}
	if len(args) == 2 && isBuiltinOrLib(fnName, "hasAttr") {
		a.checkHasAttrOfMapAttrs(app, args[0], args[1])
	}

	// PERF101: `sort (a: b: a < b)` bypasses `prim_lessThan` fast path (works for 1- or 2-arg applications)
	if (len(args) == 1 || len(args) == 2) && isBuiltinOrLib(fnName, "sort") {
		a.checkSortLambdaLessThan(app, args[0])
	}

	// PERF103 & PERF190: `lib.count pred xs`
	if len(args) == 2 && (fnName == "lib.count" || fnName == "lib.lists.count" || fnName == "lists.count" || fnName == "count") {
		if !a.checkConstantPredicateListQuantifier(app, fnName, "count", args[0], args[1]) {
			a.checkLibCount(app, fnName, args[0], args[1])
		}
	}
	// PERF190: `lib.sublist start 0 xs` -> `[ ]`
	if len(args) == 3 && (fnName == "lib.sublist" || fnName == "lib.lists.sublist" || fnName == "lists.sublist" || fnName == "sublist") {
		a.checkZeroCountSublist(app, fnName, args[1])
	}

	// PERF107: `builtins.deepSeq` inside a fold
	if len(args) == 2 && isBuiltinOrLib(fnName, "deepSeq") {
		a.checkDeepSeqInFold(app)
	}

	// PERF108: `builtins.scopedImport` bypasses fileEvalCache
	if (len(args) == 1 || len(args) == 2) && (fnName == "builtins.scopedImport" || fnName == "scopedImport") {
		a.checkScopedImport(app)
	}

	// PERF109: `builtins.tryEval` inside a loop
	if len(args) == 1 && (fnName == "builtins.tryEval" || fnName == "tryEval") {
		a.checkTryEvalInLoop(app)
	}

	// PERF110 & PERF173: `stringLength`/`substring`/`unsafeDiscardStringContext` checks
	if isBuiltinOrLib(fnName, "stringLength") || isBuiltinOrLib(fnName, "substring") || isBuiltinOrLib(fnName, "unsafeDiscardStringContext") {
		a.checkPathInStringPrimop(app, shortFnName(fnName), args)
		if shortFnName(fnName) == "substring" && len(args) == 3 {
			a.checkStaticSubstringFold(app, args[0], args[1], args[2])
		}
	}
	if len(args) == 3 && (fnName == "lib.fixedWidthString" || fnName == "lib.strings.fixedWidthString" || fnName == "strings.fixedWidthString" || fnName == "fixedWidthString") {
		a.checkStaticFixedWidthStringFold(app, fnName, args[0], args[1], args[2])
	}

	// PERF076: `lib.attrVals (attrNames s) s`
	if len(args) == 2 && (fnName == "attrVals" || fnName == "lib.attrVals" || fnName == "lib.attrsets.attrVals") {
		a.checkAttrValsOfAttrNames(app, args[0], args[1])
	}

	// PERF077: `builtins.fetchTarball` / `builtins.fetchurl` without `sha256`
	if len(args) == 1 && (fnName == "builtins.fetchTarball" || fnName == "fetchTarball" || fnName == "builtins.fetchurl") {
		a.checkUnpinnedFetchTarball(app, args[0])
	}

	// PERF030, PERF057, PERF097 & PERF181: `lib.mapAttrsToList` checks
	if len(args) == 2 && (fnName == "mapAttrsToList" || fnName == "lib.mapAttrsToList" || fnName == "lib.attrsets.mapAttrsToList") {
		if !a.isParentListToAttrsOfMapAttrsToList(app) {
			a.checkMapAttrsToListNameValuePair(app, args[0], args[1])
			a.checkMapAttrsToListUnusedKey(app, args[0], args[1])
			if !a.checkMapAttrsToListFilterAttrsUnusedValue(app, args[0], args[1]) {
				a.checkMapAttrsToListUnusedValue(app, args[0], args[1])
			}
		}
	}
	// PERF182: static `lib.trim` and empty `makeBinPath`/`makeLibraryPath`/`makeSearchPath`/`escapeShellArgs`
	if len(args) == 1 && (fnName == "lib.trim" || fnName == "lib.strings.trim" || fnName == "strings.trim" || fnName == "trim") {
		a.checkStaticLibTrim(app, fnName, args[0])
	}
	if len(args) == 1 && (fnName == "lib.makeBinPath" || fnName == "lib.strings.makeBinPath" || fnName == "makeBinPath" ||
		fnName == "lib.makeLibraryPath" || fnName == "lib.strings.makeLibraryPath" || fnName == "makeLibraryPath" ||
		fnName == "lib.escapeShellArgs" || fnName == "lib.strings.escapeShellArgs" || fnName == "escapeShellArgs") {
		a.checkEmptyStringBuilderHelper(app, fnName, shortFnName(fnName), args[0])
	}
	if len(args) == 2 && (fnName == "lib.makeSearchPath" || fnName == "lib.strings.makeSearchPath" || fnName == "makeSearchPath") {
		a.checkEmptyStringBuilderHelper(app, fnName, "makeSearchPath", args[1])
	}
	if len(args) == 3 && (fnName == "lib.makeSearchPathOutput" || fnName == "lib.strings.makeSearchPathOutput" || fnName == "makeSearchPathOutput") {
		a.checkEmptyStringBuilderHelper(app, fnName, "makeSearchPathOutput", args[2])
	}
	// PERF219: empty recursive attrset helpers
	if len(args) == 2 && (fnName == "lib.updateManyAttrsByPath" || fnName == "lib.attrsets.updateManyAttrsByPath" || fnName == "attrsets.updateManyAttrsByPath" || fnName == "updateManyAttrsByPath" ||
		fnName == "lib.filterAttrsRecursive" || fnName == "lib.attrsets.filterAttrsRecursive" || fnName == "attrsets.filterAttrsRecursive" || fnName == "filterAttrsRecursive" ||
		fnName == "lib.mapAttrsRecursive" || fnName == "lib.attrsets.mapAttrsRecursive" || fnName == "attrsets.mapAttrsRecursive" || fnName == "mapAttrsRecursive") {
		a.checkEmptyRecursiveAttrsetOps(app, fnName, shortFnName(fnName), args)
	}
	if len(args) == 3 && (fnName == "lib.mapAttrsRecursiveCond" || fnName == "lib.attrsets.mapAttrsRecursiveCond" || fnName == "attrsets.mapAttrsRecursiveCond" || fnName == "mapAttrsRecursiveCond") {
		a.checkEmptyRecursiveAttrsetOps(app, fnName, "mapAttrsRecursiveCond", args)
	}
	// PERF220: static `escapeShellArg`, `escapeNixIdentifier`, `escapeNixString`
	if len(args) == 1 && (fnName == "lib.escapeShellArg" || fnName == "lib.strings.escapeShellArg" || fnName == "strings.escapeShellArg" || fnName == "escapeShellArg" ||
		fnName == "lib.escapeNixIdentifier" || fnName == "lib.strings.escapeNixIdentifier" || fnName == "strings.escapeNixIdentifier" || fnName == "escapeNixIdentifier" ||
		fnName == "lib.escapeNixString" || fnName == "lib.strings.escapeNixString" || fnName == "strings.escapeNixString" || fnName == "escapeNixString") {
		a.checkStaticEscapeHelpers(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF221: static `sanitizeDerivationName`
	if len(args) == 1 && (fnName == "lib.sanitizeDerivationName" || fnName == "lib.strings.sanitizeDerivationName" || fnName == "strings.sanitizeDerivationName" || fnName == "sanitizeDerivationName") {
		a.checkStaticSanitizeDerivationName(app, fnName, args[0])
	}
	// PERF224: static `normalizePath`
	if len(args) == 1 && (fnName == "lib.normalizePath" || fnName == "lib.strings.normalizePath" || fnName == "strings.normalizePath" || fnName == "normalizePath") {
		a.checkStaticNormalizePath(app, fnName, args[0])
	}
	// PERF226: empty indexed/zip/exclusivity combinators
	if len(args) == 2 && (fnName == "lib.zipLists" || fnName == "lib.lists.zipLists" || fnName == "lists.zipLists" || fnName == "zipLists" ||
		fnName == "lib.imap0" || fnName == "lib.lists.imap0" || fnName == "lists.imap0" || fnName == "imap0" ||
		fnName == "lib.imap1" || fnName == "lib.lists.imap1" || fnName == "lists.imap1" || fnName == "imap1" ||
		fnName == "lib.concatImapStrings" || fnName == "lib.strings.concatImapStrings" || fnName == "strings.concatImapStrings" || fnName == "concatImapStrings" ||
		fnName == "lib.mutuallyExclusive" || fnName == "lib.lists.mutuallyExclusive" || fnName == "lists.mutuallyExclusive" || fnName == "mutuallyExclusive") {
		a.checkEmptyIndexedOrZipCombinator(app, fnName, shortFnName(fnName), args)
	}
	if len(args) == 3 && (fnName == "lib.zipListsWith" || fnName == "lib.lists.zipListsWith" || fnName == "lists.zipListsWith" || fnName == "zipListsWith" ||
		fnName == "lib.concatImapStringsSep" || fnName == "lib.strings.concatImapStringsSep" || fnName == "strings.concatImapStringsSep" || fnName == "concatImapStringsSep") {
		a.checkEmptyIndexedOrZipCombinator(app, fnName, shortFnName(fnName), args)
	}
	// PERF227: static `builtins.splitVersion`
	if len(args) == 1 && isBuiltinOrLib(fnName, "splitVersion") {
		a.checkStaticSplitVersion(app, fnName, args[0])
	}
	// PERF228: loop-invariant expensive pure computation inside traversal callback
	a.checkLoopInvariantExpensiveCall(app, fnName, args)
	// PERF229: repeated identical pure parse call in same file; PERF236: indirect static IFD taint
	if len(args) == 1 {
		a.checkRepeatedParseCallInFile(app, fnName, args[0])
		a.checkTaintedIFDCall(app, fnName, args[0])
	}
	// PERF232: empty `cartesianProduct`, `attrsToList`, `crossLists`
	if len(args) == 1 && (fnName == "lib.cartesianProduct" || fnName == "lib.attrsets.cartesianProduct" || fnName == "attrsets.cartesianProduct" || fnName == "cartesianProduct" ||
		fnName == "lib.attrsToList" || fnName == "lib.attrsets.attrsToList" || fnName == "attrsets.attrsToList" || fnName == "attrsToList") {
		a.checkEmptyCombinatorialOrAttrsHelper(app, fnName, shortFnName(fnName), args)
	}
	if len(args) == 2 && (fnName == "lib.crossLists" || fnName == "lib.lists.crossLists" || fnName == "lists.crossLists" || fnName == "crossLists") {
		a.checkEmptyCombinatorialOrAttrsHelper(app, fnName, "crossLists", args)
	}
	// PERF057 upgrade: `lib.nameValuePair k v` inside any traversal loop
	if len(args) == 2 && (fnName == "lib.nameValuePair" || fnName == "lib.attrsets.nameValuePair" || fnName == "attrsets.nameValuePair" || fnName == "nameValuePair") {
		a.checkNameValuePairInLoop(app, fnName, args[0], args[1])
	}
	// PERF151: `lib.mergeAttrs a b` -> `a // b`
	if len(args) == 2 && (fnName == "lib.mergeAttrs" || fnName == "lib.attrsets.mergeAttrs" || fnName == "attrsets.mergeAttrs" || fnName == "mergeAttrs") {
		a.checkLibMergeAttrs(app, fnName, args[0], args[1])
	}
	// PERF152: `lib.replicate n x` -> `builtins.genList (_: x) n`
	if len(args) == 2 && (fnName == "lib.replicate" || fnName == "lib.lists.replicate" || fnName == "lists.replicate" || fnName == "replicate") {
		a.checkLibReplicate(app, fnName, args[0], args[1])
	}
	// PERF153: `lib.flip f a b` -> `f b a`
	if len(args) >= 3 && (fnName == "lib.flip" || fnName == "lib.trivial.flip" || fnName == "trivial.flip" || fnName == "flip") {
		a.checkLibFlip(app, fnName, args)
	}
	// PERF154: `lib.id x` -> `x` and `lib.const x y` -> `x`
	if (len(args) == 1 && (fnName == "lib.id" || fnName == "lib.trivial.id" || fnName == "trivial.id")) ||
		(len(args) == 2 && (fnName == "lib.const" || fnName == "lib.trivial.const" || fnName == "trivial.const")) {
		a.checkLibIdOrConst(app, fnName, shortFnName(fnName), args)
	}
	// PERF157: `lib.min` / `lib.max` inside a traversal loop
	if len(args) == 2 && (fnName == "lib.min" || fnName == "lib.trivial.min" || fnName == "trivial.min" || fnName == "min" ||
		fnName == "lib.max" || fnName == "lib.trivial.max" || fnName == "trivial.max" || fnName == "max") {
		a.checkLibMinMaxInLoop(app, fnName, shortFnName(fnName), args[0], args[1])
	}
	// PERF158: static `lib.range` / `lib.toInt` / `lib.toIntBase10`
	if len(args) == 2 && (fnName == "lib.range" || fnName == "lib.lists.range" || fnName == "lists.range" || fnName == "range") {
		a.checkStaticLibRange(app, fnName, args[0], args[1])
	}
	if len(args) == 1 && (fnName == "lib.toInt" || fnName == "lib.strings.toInt" || fnName == "strings.toInt" || fnName == "toInt" ||
		fnName == "lib.toIntBase10" || fnName == "lib.strings.toIntBase10" || fnName == "strings.toIntBase10" || fnName == "toIntBase10") {
		a.checkStaticLibToInt(app, fnName, shortFnName(fnName), args[0])
	}
	// PERF129 & PERF139: `builtins.listToAttrs` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "listToAttrs") {
		a.checkListToAttrsOfMapAttrsToList(app, args[0])
		a.checkStaticListToAttrsLiteral(app, args[0])
	}
	if len(args) == 1 && isBuiltinOrLib(fnName, "attrValues") {
		if _, maArgs, ok := matchCall(args[0], "mapAttrs"); ok && len(maArgs) == 2 {
			a.checkMapAttrsToListUnusedKey(app, maArgs[0], maArgs[1])
		}
		// PERF033: `attrValues (filterAttrs (_: v: pred) s)`
		if _, faArgs, ok := matchCall(args[0], "filterAttrs"); ok && len(faArgs) == 2 {
			a.checkAttrValuesOfFilterAttrs(app, faArgs[0], faArgs[1])
		}
	}

	// PERF033, PERF076 & PERF174: `attrNames` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "attrNames") {
		if _, faArgs, ok := matchCall(args[0], "filterAttrs"); ok && len(faArgs) == 2 {
			a.checkAttrNamesOfFilterAttrs(app, faArgs[0], faArgs[1])
		}
		a.checkAttrNamesOfMapAttrs(app, args[0])
		a.checkStaticAttrNamesLiteral(app, args[0])
	}

	// PERF031, PERF032, PERF067, PERF076, PERF166, PERF183 & PERF222: `filterAttrs` checks
	if len(args) == 2 && (fnName == "filterAttrs" || fnName == "lib.filterAttrs" || fnName == "lib.attrsets.filterAttrs") {
		a.checkTrivialFilterAttrsTrue(app, args[0], args[1])
		if !a.checkFilterAttrsOfFilterAttrs(app, fnName, args[0], args[1]) &&
			!a.checkFilterAttrsHasAttrOther(app, args[0], args[1]) &&
			!a.checkFilterAttrsKeyOnlyOfMapAttrs(app, fnName, args[0], args[1]) &&
			!a.checkFilterAttrsSingleKeyEq(app, args[0], args[1]) {
			a.checkFilterAttrsBuiltins(app, args[0], args[1])
		}
	}

	// PERF068, PERF114 & PERF145: `lib.optional`/`optionals`/`optionalAttrs`/`optionalString` checks
	redundantOpt := false
	if len(args) == 2 {
		sh := shortFnName(fnName)
		if sh == "optional" || sh == "optionals" || sh == "optionalString" || sh == "optionalAttrs" {
			redundantOpt = a.checkOptionalConstBool(app, fnName, sh, args[0], args[1])
		}
		if !redundantOpt && (sh == "optionals" || sh == "optionalString" || sh == "optionalAttrs") {
			redundantOpt = a.checkRedundantNonEmptyOptional(app, sh, args[0], args[1])
		}
	}
	if !redundantOpt {
		a.checkOptionalHelperInLoop(app, fnName, args)
	}

	// PERF143: `lib.splitString "sep" "static"`
	if len(args) == 2 && (fnName == "lib.splitString" || fnName == "lib.strings.splitString" || fnName == "strings.splitString" || (fnName == "splitString" && a.withDepth > 0)) {
		a.checkStaticSplitString(app, args[0], args[1])
	}

	// PERF144: `lib.toList` on known list or non-list literal
	if len(args) == 1 && (fnName == "lib.toList" || fnName == "lib.lists.toList" || fnName == "lists.toList" || fnName == "toList") {
		a.checkLibToListKnownType(app, fnName, args[0])
	}

	// PERF146: `lib.stringToCharacters` on static ASCII string
	if len(args) == 1 && (fnName == "lib.stringToCharacters" || fnName == "lib.strings.stringToCharacters" || fnName == "strings.stringToCharacters" || fnName == "stringToCharacters") {
		a.checkStaticStringToCharacters(app, fnName, args[0])
	}

	// PERF147: `lib.lists.findFirstIndex (x: x == val) default [ "a" "b" "c" ... ]`
	if len(args) == 3 && (fnName == "lib.findFirstIndex" || fnName == "lib.lists.findFirstIndex" || fnName == "lists.findFirstIndex" || fnName == "findFirstIndex") {
		a.checkFindFirstIndexStaticEnum(app, fnName, args[0], args[1], args[2])
	}

	// PERF148: `lib.toLower` / `lib.toUpper` on static string literal
	if len(args) == 1 && (fnName == "lib.toLower" || fnName == "lib.strings.toLower" || fnName == "strings.toLower" || fnName == "toLower" ||
		fnName == "lib.toUpper" || fnName == "lib.strings.toUpper" || fnName == "strings.toUpper" || fnName == "toUpper") {
		a.checkStaticToLowerUpper(app, fnName, shortFnName(fnName), args[0])
	}

	// PERF071: `lib.allUnique xs` runs O(n^2) `length (unique xs) == length xs`
	if len(args) == 1 && (fnName == "lib.allUnique" || fnName == "lib.lists.allUnique" || (fnName == "allUnique" && a.withDepth > 0)) {
		a.checkLibAllUnique(app)
	}

	// PERF116 & PERF163: `lib.mkIf` checks
	if len(args) == 2 && (fnName == "mkIf" || fnName == "lib.mkIf" || fnName == "lib.modules.mkIf") {
		if !a.checkMkIfConstTrue(app, fnName, args[0], args[1]) {
			a.checkNestedMkIf(app, fn, args[0], args[1])
		}
	}

	// PERF117: `lib.getAttrs [ "a" "b" ] s` -> `{ inherit (s) a b; }`
	if len(args) == 2 && (fnName == "getAttrs" || fnName == "lib.getAttrs" || fnName == "lib.attrsets.getAttrs") {
		a.checkGetAttrsStaticList(app, args[0], args[1])
	}

	// PERF118: `lib.foldAttrs` lazy `foldr` per key
	if len(args) == 3 && (fnName == "foldAttrs" || fnName == "lib.foldAttrs" || fnName == "lib.attrsets.foldAttrs") {
		a.checkLibFoldAttrs(app, args[0], args[1], args[2])
	}

	// PERF119: `lib.replaceString` -> `builtins.replaceStrings`
	if len(args) == 3 && (fnName == "lib.replaceString" || fnName == "lib.strings.replaceString" || fnName == "strings.replaceString" || (fnName == "replaceString" && a.withDepth > 0)) {
		a.checkLibReplaceString(app, args[0], args[1], args[2])
	}

	// PERF120: `lib.singleton x` -> `[ x ]`
	if len(args) == 1 && (fnName == "lib.singleton" || fnName == "lib.lists.singleton" || fnName == "lists.singleton" || fnName == "singleton") {
		a.checkLibSingleton(app, fnName, args[0])
	}

	// PERF121 & PERF231: `head`/`last`/`elemAt` over `lib.splitString` or `builtins.map`
	if isBuiltinOrLib(fnName, "head") || isBuiltinOrLib(fnName, "last") || isBuiltinOrLib(fnName, "elemAt") {
		a.checkHeadOrLastOfSplitString(app, shortFnName(fnName), args)
		a.checkIndexOfMap(app, fn, shortFnName(fnName), args)
	}

	// PERF122: Legacy regex/glob source filters and stacked `filterSource`/`cleanSourceWith`
	if shortFnName(fnName) == "sourceByRegex" || shortFnName(fnName) == "sourceByGlobs" ||
		shortFnName(fnName) == "sourceFilesBySuffices" || shortFnName(fnName) == "filterSource" ||
		shortFnName(fnName) == "cleanSourceWith" {
		a.checkLegacySourceFilter(app, shortFnName(fnName), args)
	}

	// PERF124: `lib.stringAsChars`
	if len(args) == 2 && (fnName == "lib.stringAsChars" || fnName == "lib.strings.stringAsChars" || fnName == "strings.stringAsChars" || fnName == "stringAsChars") {
		a.checkLibStringAsChars(app, fnName)
	}

	// PERF125: `lib.concatMapAttrs` single-key `{ ${k} = ...; }` / `optionalAttrs` / `if ... else {}`
	if len(args) == 2 && (fnName == "concatMapAttrs" || fnName == "lib.concatMapAttrs" || fnName == "lib.attrsets.concatMapAttrs" || fnName == "attrsets.concatMapAttrs") {
		a.checkConcatMapAttrsSingleKey(app, fnName, args[0], args[1])
	}

	// PERF126: `lib.boolToString b` -> `if b then "true" else "false"`
	if len(args) == 1 && (fnName == "lib.boolToString" || fnName == "lib.strings.boolToString" || fnName == "strings.boolToString" || fnName == "boolToString") {
		a.checkLibBoolToString(app, fnName, args[0])
	}

	// PERF127: `lib.defaultTo d x` -> `if x == null then d else x`
	if len(args) == 2 && (fnName == "lib.defaultTo" || fnName == "lib.trivial.defaultTo" || fnName == "trivial.defaultTo" || fnName == "defaultTo") {
		a.checkLibDefaultTo(app, fnName, args[0], args[1])
	}

	// PERF130: `lib.compareLists lib.compare`
	if len(args) >= 1 && (fnName == "lib.compareLists" || fnName == "lib.lists.compareLists" || fnName == "lists.compareLists" || (fnName == "compareLists" && a.withDepth > 0)) {
		a.checkCompareListsCall(app, args[0])
	}

	// PERF131: `lib.isDerivation x` inside a traversal loop
	if len(args) == 1 && (fnName == "lib.isDerivation" || fnName == "lib.attrsets.isDerivation" || fnName == "attrsets.isDerivation" || fnName == "isDerivation") {
		a.checkLibIsDerivationInLoop(app, fnName, args[0])
	}

	// PERF069: redundant 0-1 stage `lib.pipe` or fusable adjacent stages inside `lib.pipe`
	if len(args) == 2 && (fnName == "pipe" || fnName == "lib.pipe" || fnName == "lib.trivial.pipe") {
		a.checkPipePatterns(app, args[0], args[1])
	}

	// PERF070: strict `lib.types.attrsOf` on package sets or nested attrsets
	if len(args) == 1 && (fnName == "types.attrsOf" || fnName == "lib.types.attrsOf") {
		a.checkStrictAttrsOf(app, fnName, args[0])
	}

	// PERF082: `lib.types.either` / `lib.types.oneOf` ordering (complex composite before cheap scalar)
	if len(args) >= 1 && (shortFnName(fnName) == "either" || shortFnName(fnName) == "oneOf") {
		a.checkModuleTypesEitherOrOneOf(app, fnName, args)
	}

	// PERF084 & PERF163: `lib.mkMerge` checks
	if len(args) == 1 && (fnName == "mkMerge" || fnName == "lib.mkMerge" || fnName == "lib.modules.mkMerge") {
		if !a.checkMkMergeWithMkIfFalse(app, fn, args[0]) {
			a.checkRedundantMkMerge(app, args[0])
		}
	}

	// PERF085: `lib.recursiveUpdate` with shallow non-attrset RHS -> `//`
	if len(args) == 2 && (fnName == "recursiveUpdate" || fnName == "lib.recursiveUpdate" || fnName == "lib.attrsets.recursiveUpdate") {
		a.checkRecursiveUpdateShallowRHS(app, args[0], args[1])
	}

	// PERF087: unbounded recursive attrset walk on `pkgs`/`nixpkgs`/`final`/`prev`
	if len(args) == 2 && (shortFnName(fnName) == "mapAttrsRecursive" || shortFnName(fnName) == "filterAttrsRecursive" || shortFnName(fnName) == "collect") {
		a.checkUnboundedRecursiveAttrsetWalk(app, fnName, args)
	}

	// PERF088: expensive pure-Nix parsing/allocation inside `builtins.sort` comparator
	if len(args) == 2 && isBuiltinOrLib(fnName, "sort") {
		a.checkExpensiveSortComparator(app, args[0])
	}

	// PERF089: heavy `runCommand` builder for trivial static file or symlink
	if len(args) == 3 && (shortFnName(fnName) == "runCommand" || shortFnName(fnName) == "runCommandLocal") {
		a.checkHeavyBuilderForStaticFile(app, fnName, args)
	}

	// PERF092: `dockerTools.buildImage` instead of `buildLayeredImage`
	if len(args) == 1 && shortFnName(fnName) == "buildImage" {
		a.checkDockerMonolithicBuildImage(app, fnName)
	}

	// PERF093: `fetchFromGitHub`/`fetchFromGitLab`/`fetchgit`/`fetchGit` with `leaveDotGit` or `fetchSubmodules`
	if len(args) == 1 {
		a.checkFetchSubmodulesOrDotGit(app, fnName, args[0])
	}

	// PERF034, PERF113 & PERF133: `lib.mapAttrs'` checks
	if len(args) == 2 && (fnName == "mapAttrs'" || fnName == "lib.mapAttrs'" || fnName == "lib.attrsets.mapAttrs'") {
		if !a.checkMapAttrsOfGenAttrs(app, true, args[0], args[1]) && !a.checkMapAttrsPrimeOfFilterAttrs(app, args[0], args[1]) {
			a.checkMapAttrsPrimeSameKey(app, args[0], args[1])
		}
	}

	// PERF035 & PERF167: `lib.genAttrs` checks
	if len(args) == 2 && (fnName == "genAttrs" || fnName == "lib.genAttrs" || fnName == "lib.attrsets.genAttrs") {
		a.checkGenAttrsOfAttrNames(app, args[0], args[1])
		a.checkGenAttrsSmallStaticList(app, fnName, args[0], args[1])
	}
	// PERF168: `lib.composeManyExtensions [ ]` / `[ f ]`
	if len(args) == 1 && (fnName == "composeManyExtensions" || fnName == "lib.composeManyExtensions" || fnName == "lib.fixedPoints.composeManyExtensions") {
		a.checkComposeManyExtensionsTrivial(app, fnName, args[0])
	}

	// PERF137: nested `removeAttrs`; PERF138: `concatLines (map ...)`
	if len(args) == 2 && isBuiltinOrLib(fnName, "removeAttrs") {
		a.checkNestedRemoveAttrs(app, args[0], args[1])
	}
	if len(args) == 1 && (fnName == "lib.concatLines" || fnName == "lib.strings.concatLines" || fnName == "strings.concatLines" || (fnName == "concatLines" && a.withDepth > 0)) {
		a.checkConcatLinesOfMapString(app, args[0])
		a.checkLibConcatLinesSmallLiteral(app, fnName, args[0])
	}

	// PERF036, PERF037, PERF063, PERF076, PERF086, PERF094, PERF102, PERF134, PERF190, PERF223 & PERF238: `any`/`all` checks
	if len(args) == 2 && (isBuiltinOrLib(fnName, "any") || isBuiltinOrLib(fnName, "all")) {
		if !a.checkConstantPredicateListQuantifier(app, fnName, shortFnName(fnName), args[0], args[1]) &&
			!a.checkAnyAllOfFilter(app, shortFnName(fnName), args[0], args[1]) &&
			!a.checkQuantifierOverConcat(app, shortFnName(fnName), args[0], args[1]) {
			a.checkAnyAllPatterns(app, shortFnName(fnName), args[0], args[1])
			if !a.hasOverlappingFix(app.Span) {
				a.checkAnyEqOrAllNeqOverElem(app, shortFnName(fnName), args[0], args[1])
			}
			a.checkOrderInvariantConsumer(app, shortFnName(fnName), args[0], args[1])
			if shortFnName(fnName) == "any" {
				a.checkAnyElemOverAttrNames(app, args[0], args[1])
			}
			a.checkLoopDirectLargeStaticElem(app, fnName, args[0], args[1])
			a.checkEtaReducibleLoopCallback(app, fnName, args[0], args[1])
			a.checkListConcatInConsumer(app, shortFnName(fnName), args)
		}
	}

	// PERF059 & PERF172: `last` / `elemAt` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "last") {
		a.checkLastOfReverseList(app, args[0])
		a.checkStaticLiteralListIndex(app, "last", args[0], nil)
	}
	if len(args) == 2 && isBuiltinOrLib(fnName, "elemAt") {
		a.checkElemAtOfDrop(app, args[0], args[1])
		if isIntLitValue(args[1], "0") {
			a.checkHeadOfReverseList(app, args[0], true)
		}
		a.checkStaticLiteralListIndex(app, "elemAt", args[0], args[1])
	}

	// PERF061: `lib.mergeAttrsList [ a b ]`
	if len(args) == 1 && (fnName == "mergeAttrsList" || fnName == "lib.mergeAttrsList" || fnName == "lib.attrsets.mergeAttrsList") {
		a.checkMergeAttrsListSmall(app, args[0])
	}

	// PERF062: `lib.imap0` / `lib.imap1` / `lib.ifilter0` / `lib.concatImapStrings` / `lib.concatImapStringsSep` ignoring index
	if len(args) == 2 && (fnName == "imap0" || fnName == "lib.imap0" || fnName == "lib.lists.imap0" ||
		fnName == "imap1" || fnName == "lib.imap1" || fnName == "lib.lists.imap1") {
		a.checkImapUnusedIndex(app, args[0], args[1])
		if shortFnName(fnName) == "imap0" {
			a.checkImap0UnusedValue(app, args[0], args[1])
		}
	}
	if len(args) == 2 && (fnName == "ifilter0" || fnName == "lib.ifilter0" || fnName == "lib.lists.ifilter0") {
		a.checkIfilterUnusedIndex(app, args[0], args[1])
	}
	if len(args) == 2 && (fnName == "concatImapStrings" || fnName == "lib.concatImapStrings" || fnName == "lib.strings.concatImapStrings") {
		a.checkConcatImapStringsUnusedIndex(app, nil, args[0], args[1])
	}
	if len(args) == 3 && (fnName == "concatImapStringsSep" || fnName == "lib.concatImapStringsSep" || fnName == "lib.strings.concatImapStringsSep") {
		a.checkConcatImapStringsUnusedIndex(app, args[0], args[1], args[2])
	}

	// PERF064: `lib.remove val xs` -> `builtins.filter (x: x != val) xs`
	if len(args) == 2 && (fnName == "lib.remove" || fnName == "lib.lists.remove" || fnName == "lists.remove") {
		a.checkLibRemove(app, args[0], args[1])
	}

	// PERF066: `lib.overrideExisting a b`
	if len(args) == 2 && (fnName == "overrideExisting" || fnName == "lib.overrideExisting" || fnName == "lib.attrsets.overrideExisting") {
		a.checkOverrideExisting(app, args[0], args[1])
	}

	// PERF016 enhancement: `builtins.path { path = ./.; ... }` without `filter`
	if len(args) == 1 && fnName == "builtins.path" {
		a.checkBuiltinsPathUnfilteredRoot(app, args[0])
	}

	// PERF065: repeated static `readFile`/`readDir`/`importJSON`/`importTOML` on same path in one file
	if len(args) == 1 && (fnName == "builtins.readFile" || fnName == "lib.readFile" ||
		fnName == "builtins.readDir" || fnName == "lib.importJSON" || fnName == "lib.importTOML") {
		a.checkRepeatedReadFile(app, fnName, args[0])
	}

	// PERF039 & PERF076: `subtractLists`/`intersectLists` checks
	if len(args) == 2 && (isBuiltinOrLib(fnName, "subtractLists") || isBuiltinOrLib(fnName, "intersectLists")) {
		a.checkListSetOpAttrNames(app, shortFnName(fnName), args[0], args[1])
		a.checkEmptyListSetOp(app, shortFnName(fnName), args[0], args[1])
	}

	// PERF040: `map f (range a b)` -> `builtins.genList`
	if len(args) == 2 && (fnName == "map" || fnName == "builtins.map" || fnName == "lib.map") {
		a.checkMapOfRange(app, args[0], args[1])
	}

	// PERF042, PERF099 & PERF201: `concatStrings` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "concatStrings") {
		if !a.checkSingletonStringConcatStringsSep(app, fnName, args[0]) {
			a.checkConcatStringsIntersperse(app, args[0])
			a.checkConcatStringsLiteralList(app, nil, args[0])
		}
	}

	// PERF043, PERF060, PERF075, PERF076, PERF086, PERF094, PERF136 & PERF186: `filter` checks
	if len(args) == 2 && isBuiltinOrLib(fnName, "filter") {
		a.checkTrivialFilterTrue(app, args[0], args[1])
		if !a.checkFilterAttrNamesOverIntersect(app, args[0], args[1]) {
			if !a.checkNestedFilter(app, args[0], args[1]) {
				a.checkFilterOfFilter(app, args[0], args[1])
			}
			a.checkFilterOfUnique(app, args[0], args[1])
			a.checkFilterNonNullOfMapIf(app, args[0], args[1])
			a.checkLoopDirectLargeStaticElem(app, fnName, args[0], args[1])
			a.checkEtaReducibleLoopCallback(app, fnName, args[0], args[1])
		}
	}

	// PERF044: `listFilesRecursive ./.`
	if len(args) == 1 && (fnName == "listFilesRecursive" || fnName == "lib.filesystem.listFilesRecursive" || fnName == "filesystem.listFilesRecursive") {
		a.checkRootListFilesRecursive(app, args[0])
	}

	// PERF005, PERF009, PERF074, PERF076, PERF086, PERF102, PERF135, PERF180 & PERF238: `elem` checks
	if len(args) == 2 && (fnName == "builtins.elem" || fnName == "lib.elem" || fnName == "lib.lists.elem" || fnName == "elem") {
		if !a.checkQuantifierOverConcat(app, "elem", args[0], args[1]) {
			a.checkElemOfReverseList(app, args[0], args[1])
			a.checkOrderInvariantConsumer(app, "elem", args[0], args[1])
			a.checkListConcatInConsumer(app, "elem", args)
			if !a.checkElemSingletonOrEmpty(app, args[0], args[1]) && !a.checkElemTinyLiteralInLoop(app, args[0], args[1]) {
				a.checkElem(app, args[0], args[1])
				a.checkElemLargeStaticListInLoop(app, args[1])
			}
		}
	}

	// PERF007, PERF041 & PERF059: `head (filter pred xs)` / `head (reverseList xs)` / `head (tail/drop ...)`
	if len(args) == 1 && (fnName == "builtins.head" || fnName == "lib.head" || fnName == "head") {
		if innerFn, innerArgs, ok := matchCall(args[0], "filter"); ok && len(innerArgs) == 2 {
			_ = innerFn
			a.emit("PERF007", app.Span,
				"`head (filter ...)` evaluates the predicate on every element and allocates all matches before taking the first.",
				fmt.Sprintf("For expensive predicates or many matches, use `lib.findFirst %s (throw \"not found\") %s` (note: for trivial predicates, C++ `builtins.filter` can be faster than `lib.findFirst`).",
					formatAsArg(a.file, innerArgs[0]), formatAsArg(a.file, innerArgs[1])),
				nil)
		}
		a.checkHeadOfReverseList(app, args[0], false)
		a.checkHeadOfTailOrDrop(app, args[0])
		a.checkStaticLiteralListIndex(app, "head", args[0], nil)
	}

	// PERF008, PERF076, PERF156 & PERF188: `concatLists` checks
	if len(args) == 1 && isBuiltinOrLib(fnName, "concatLists") {
		a.checkConcatListsSingleton(app, args[0])
		if !a.checkConcatListsOfLiteralLists(app, args[0]) {
			a.checkConcatListsTwoElem(app, args[0])
		}
		if _, mapArgs, ok := matchCall(args[0], "map"); ok && len(mapArgs) == 2 {
			repl := fmt.Sprintf("builtins.concatMap %s %s", formatAsArg(a.file, mapArgs[0]), formatAsArg(a.file, mapArgs[1]))
			repl = a.maybeWrapExpr(repl)
			a.emit("PERF008", app.Span,
				"`concatLists (map f xs)` allocates an intermediate list of lists before flattening.",
				fmt.Sprintf("Replace with `%s` (single-pass C++ primop).", repl),
				&Fix{
					Title: "Fuse `concatLists (map ...)` into `builtins.concatMap`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
		} else if _, matlArgs, ok := matchCall(args[0], "mapAttrsToList"); ok && len(matlArgs) == 2 {
			if keyParam, valParam, body, ok := extractTwoArgLambda(matlArgs[0]); ok && !usesIdent(body, keyParam) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatMap (%s: %s) (builtins.attrValues %s)",
					valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, matlArgs[1])))
				a.emit("PERF008", app.Span,
					"`concatLists (mapAttrsToList (_: v: ...) s)` allocates both a throwaway attrset and an intermediate list of lists.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Fuse `concatLists (mapAttrsToList ...)` into `builtins.concatMap` over `builtins.attrValues`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
			} else {
				a.checkConcatListsMapAttrsToListUnusedValue(app, matlArgs[0], matlArgs[1])
			}
		}
	}

	// PERF010 & PERF057: `listToAttrs (map ...)`
	if len(args) == 1 && isBuiltinOrLib(fnName, "listToAttrs") {
		a.checkListToAttrsMap(app, args[0])
		a.checkListToAttrsNameValuePair(app, args[0])
	}

	// PERF012: `genList (i: ... elemAt xs i ...) (length xs)`
	if len(args) == 2 && isBuiltinOrLib(fnName, "genList") {
		a.checkGenListElemAt(app, args[0], args[1])
	}

	// PERF014 & PERF072: `import nixpkgs { ... }`
	// Check specialized auto-fixable PERF072 (flake system-only import) before generic advisory PERF014.
	if fnName == "import" && len(args) >= 1 {
		before := len(a.diags)
		a.checkFlakeImportNixpkgsSystemOnly(app, args)
		if len(a.diags) == before {
			a.checkImportNixpkgs(app, args)
		}
	}

	// PERF017: Import From Derivation (IFD)
	if len(args) >= 1 && (fnName == "builtins.readFile" || fnName == "builtins.readDir" ||
		fnName == "builtins.pathExists" || fnName == "import") {
		if drvName := findDerivationCall(args[0]); drvName != "" {
			a.emit("PERF017", app.Span,
				fmt.Sprintf("Potential Import From Derivation (IFD): `%s` consumes derivation built by `%s`.", fnName, drvName),
				"Compute the value purely in Nix, commit generated metadata, or defer reading to build time.",
				nil)
		}
	}

	// PERF020: `builtins.readDir ./.` or `../.`
	if len(args) == 1 && fnName == "builtins.readDir" {
		if p, ok := nixparse.UnwrapParen(args[0]).(*nixparse.PathExpr); ok {
			if lit, static := p.StaticPath(); static && isRootOrParentPath(lit) {
				a.emit("PERF020", app.Span,
					fmt.Sprintf("`builtins.readDir %s` scans the root/parent directory and invalidates eval cache on unrelated changes.", lit),
					"Scope `builtins.readDir` to a specific subdirectory (e.g. `./modules` or `./pkgs`).",
					nil)
			}
		}
	}

	// PERF021: loop-invariant I/O or import inside a traversal loop/map/fold
	if a.loopDepth > 0 && len(args) >= 1 {
		a.checkLoopInvariantIO(app, fnName, args)
	}

	// PERF022, PERF090 & PERF091: `mkDerivation` checks
	if len(args) == 1 && isMkDerivationFn(fnName) {
		if attr, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr); ok && attr.Rec && !attr.Legacy {
			if recSetHasSelfRef(attr) {
				a.emit("PERF022", attr.Span,
					fmt.Sprintf("`%s rec { ... }` allocates recursive closure environments and hinders `overrideAttrs` laziness.", fnName),
					fmt.Sprintf("Prefer `%s (finalAttrs: { ... })` and reference `finalAttrs.<attr>`.", fnName),
					nil)
			}
		}
		a.checkMkDerivationBuildPerf(app, fnName, args[0])
	}

	// PERF023: `lib.flatten (map ...)` or `lib.flatten [ [...] [...] ]`
	if len(args) == 1 && (fnName == "lib.flatten" || fnName == "lib.lists.flatten") {
		a.checkLibFlatten(app, args[0])
	}

	// PERF024, PERF076 & PERF173: `builtins.replaceStrings` checks
	if len(args) == 3 && isBuiltinOrLib(fnName, "replaceStrings") {
		if !a.checkNoopReplaceStrings(app, args[0], args[1], args[2]) {
			a.checkStaticReplaceStringsFold(app, args[0], args[1], args[2])
			if innerFn, innerArgs, ok := matchCall(args[2], "replaceStrings"); ok && len(innerArgs) == 3 {
				_ = innerFn
				a.emit("PERF024", app.Span,
					"Nested `replaceStrings` allocates and scans an intermediate string per layer.",
					"If replacement patterns do not feed into each other, merge both pairs into one `builtins.replaceStrings` call.",
					nil)
			}
		}
	}

	// PERF135: `builtins.elem val (builtins.map f xs)` -> `builtins.any`
	if len(args) == 2 && isBuiltinOrLib(fnName, "elem") && !a.hasOverlappingFix(app.Span) {
		a.checkElemOfMapOverAny(app, args[0], args[1])
	}
}

func isFoldFn(name string) bool {
	switch shortFnName(name) {
	case "foldl'", "foldl", "foldr", "fold":
		return name == shortFnName(name) || strings.HasPrefix(name, "builtins.") || strings.HasPrefix(name, "lib.")
	}
	return false
}

func isFoldrFn(name string) bool {
	s := shortFnName(name)
	return s == "foldr" || s == "fold"
}

func extractTwoArgLambda(e nixparse.Expr) (p1, p2 string, body nixparse.Expr, ok bool) {
	l1, ok1 := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	if !ok1 || l1.HasFormals || l1.Param == "" {
		return "", "", nil, false
	}
	l2, ok2 := nixparse.UnwrapParen(l1.Body).(*nixparse.LambdaExpr)
	if !ok2 || l2.HasFormals || l2.Param == "" {
		return "", "", nil, false
	}
	return l1.Param, l2.Param, l2.Body, true
}

func (a *analyzer) checkFold(app *nixparse.AppExpr, fnName string, stepFn, initExpr, listExpr nixparse.Expr) {
	// PERF224: pure-Nix `foldr`/`foldl`/`fold` on empty list `[ ]` -> `init`
	if a.checkEmptyPureNixFold(app, fnName, initExpr, listExpr) {
		return
	}
	// PERF026: pure-Nix lazy `foldl` or legacy `lib.fold` (not `foldl'`)
	if shortFnName(fnName) == "foldl" || shortFnName(fnName) == "fold" {
		a.emit("PERF026", app.Span,
			fmt.Sprintf("Lazy `%s` is implemented in pure Nix and builds an O(n) thunk chain.", fnName),
			"Use strict native `builtins.foldl'` unless you specifically rely on lazy accumulator short-circuiting.",
			nil)
	}

	// Check PERF002 / PERF004 / PERF013 / PERF028 when stepFn is a direct function identifier
	if stepPath, ok := nixparse.StaticCallPath(stepFn); ok {
		short := shortFnName(stepPath)
		if short == "recursiveUpdate" {
			if lst, ok := nixparse.UnwrapParen(listExpr).(*nixparse.ListExpr); ok && len(lst.Elems) <= 3 {
				return
			}
			a.emit("PERF004", app.Span,
				fmt.Sprintf("Folding `%s` over a list recursively clones nested attrsets in O(n^2 * depth).", stepPath),
				"Use `lib.mkMerge` in NixOS/Home Manager modules, `lib.zipAttrsWith`, or a balanced binary merge.",
				nil)
			return
		}
		if short == "concat" && isEmptyList(initExpr) {
			repl := a.maybeWrapExpr("builtins.concatLists " + formatAsArg(a.file, listExpr))
			a.emit("PERF001", app.Span,
				fmt.Sprintf("Folding `%s` over a list copies the growing list in O(n^2).", stepPath),
				fmt.Sprintf("Replace with native `%s`.", repl),
				&Fix{
					Title: "Replace quadratic `concat` fold with `builtins.concatLists`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		if short == "mergeAttrs" {
			var fix *Fix
			if isEmptyAttrSet(initExpr) && a.inScope("lib") && !a.isCallShadowed("lib.mergeAttrsList") {
				repl := a.maybeWrapExpr("lib.mergeAttrsList " + formatAsArg(a.file, listExpr))
				fix = &Fix{
					Title: "Replace quadratic `foldl' mergeAttrs` with `lib.mergeAttrsList`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
			a.emit("PERF002", app.Span,
				fmt.Sprintf("Folding `%s` over a list copies attrset bindings in O(n^2).", stepPath),
				fmt.Sprintf("Use `lib.mergeAttrsList %s` for O(n log n) binary merging.", formatAsArg(a.file, listExpr)),
				fix)
			return
		}
		if (short == "or" && isIdentNamed(initExpr, "false")) || (short == "and" && isIdentNamed(initExpr, "true")) {
			builtin := "builtins.any"
			if short == "and" {
				builtin = "builtins.all"
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("%s (x: x) %s", builtin, formatAsArg(a.file, listExpr)))
			a.emit("PERF028", app.Span,
				fmt.Sprintf("`%s %s` evaluates all list elements instead of short-circuiting.", fnName, stepPath),
				fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Replace boolean fold with `%s`", builtin),
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
		if isFoldrFn(fnName) && (short == "add" || short == "mul") && isNumericLit(initExpr) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.foldl' %s %s %s",
				formatAsArg(a.file, stepFn), formatAsArg(a.file, initExpr), formatAsArg(a.file, listExpr)))
			a.emit("PERF013", app.Span,
				fmt.Sprintf("Lazy `%s` builds an O(n) thunk chain for numeric reduction.", fnName),
				fmt.Sprintf("Replace with strict `%s`.", repl),
				&Fix{
					Title: "Replace lazy `foldr` with strict `builtins.foldl'`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				})
			return
		}
	}

	p1, p2, body, ok := extractTwoArgLambda(stepFn)
	if !ok {
		return
	}
	isRight := isFoldrFn(fnName)
	accParam, elemParam := p1, p2
	if isRight {
		elemParam, accParam = p1, p2
	}
	bodyUnwrapped := unwrapLetBody(nixparse.UnwrapParen(body))
	isDirectBody := bodyUnwrapped == nixparse.UnwrapParen(body)

	// PERF053: `foldl' (acc: k: removeAttrs acc [ k ]) s keys` -> `builtins.removeAttrs s keys`
	if a.checkFoldRemoveAttrs(app, fnName, accParam, elemParam, bodyUnwrapped, initExpr, listExpr, isDirectBody) {
		return
	}

	// PERF055: O(n^3) `unique` inside fold accumulator
	if a.checkUniqueInFoldBody(app, fnName, accParam, elemParam, bodyUnwrapped, initExpr, listExpr, isDirectBody && !isRight) {
		return
	}

	// Check PERF004 (`recursiveUpdate`), PERF002 (`mergeAttrs` inside lambda), and PERF001 (`concatLists [ acc ... ]`)
	if callFn, callArgs := nixparse.FlattenApp(bodyUnwrapped); len(callArgs) >= 1 {
		if cp, ok := nixparse.StaticCallPath(callFn); ok {
			short := shortFnName(cp)
			if short == "recursiveUpdate" && len(callArgs) == 2 {
				if isIdentNamed(callArgs[0], accParam) || isIdentNamed(callArgs[1], accParam) {
					if lst, ok := nixparse.UnwrapParen(listExpr).(*nixparse.ListExpr); ok && len(lst.Elems) <= 3 {
						return
					}
					a.emit("PERF004", app.Span,
						"Folding `recursiveUpdate` inside a lambda clones nested attrsets quadratically.",
						"Use `lib.mkMerge`, `lib.zipAttrsWith`, or a divide-and-conquer merge.",
						nil)
					return
				}
			}
			if short == "mergeAttrs" && len(callArgs) == 2 {
				if isIdentNamed(callArgs[0], accParam) || isIdentNamed(callArgs[1], accParam) {
					var fix *Fix
					suggestion := "Use `lib.mergeAttrsList` (O(n log n) binary merge) instead of folding `mergeAttrs`."
					if isDirectBody && !isRight && isEmptyAttrSet(initExpr) && isIdentNamed(callArgs[0], accParam) && !usesIdent(callArgs[1], accParam) && a.inScope("lib") && !a.isCallShadowed("lib.mergeAttrsList") {
						var repl string
						if isIdentNamed(callArgs[1], elemParam) {
							repl = fmt.Sprintf("lib.mergeAttrsList %s", formatAsArg(a.file, listExpr))
						} else {
							repl = fmt.Sprintf("lib.mergeAttrsList (builtins.map (%s: %s) %s)", elemParam, a.file.Slice(callArgs[1].GetSpan()), formatAsArg(a.file, listExpr))
						}
						repl = a.maybeWrapExpr(repl)
						suggestion = fmt.Sprintf("Replace with `%s`.", repl)
						fix = &Fix{
							Title: "Replace quadratic `mergeAttrs` fold with `lib.mergeAttrsList`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						}
					}
					a.emit("PERF002", app.Span,
						fmt.Sprintf("Quadratic `mergeAttrs` inside `%s` copies growing binding arrays every iteration.", fnName),
						suggestion, fix)
					return
				}
			}
			if short == "concatLists" && len(callArgs) == 1 {
				if lst, ok := nixparse.UnwrapParen(callArgs[0]).(*nixparse.ListExpr); ok && len(lst.Elems) == 2 &&
					(isIdentNamed(lst.Elems[0], accParam) || isIdentNamed(lst.Elems[1], accParam)) {
					var fix *Fix
					suggestion := "Use `builtins.concatLists` or `builtins.concatMap` outside the fold instead of concatenating inside a fold."
					if isDirectBody && !isRight && isEmptyList(initExpr) && isIdentNamed(lst.Elems[0], accParam) && !usesIdent(lst.Elems[1], accParam) {
						rhs := nixparse.UnwrapParen(lst.Elems[1])
						var repl string
						if isIdentNamed(rhs, elemParam) {
							repl = fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, listExpr))
						} else {
							repl = fmt.Sprintf("builtins.concatMap (%s: %s) %s", elemParam, a.file.Slice(rhs.GetSpan()), formatAsArg(a.file, listExpr))
						}
						repl = a.maybeWrapExpr(repl)
						suggestion = fmt.Sprintf("Replace with `%s`.", repl)
						fix = &Fix{
							Title: "Replace quadratic `concatLists` fold with `builtins.concatLists`/`builtins.concatMap`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						}
					}
					a.emit("PERF001", app.Span,
						fmt.Sprintf("Quadratic list concatenation via `concatLists` inside `%s` copies the accumulator on every element.", fnName),
						suggestion, fix)
					return
				}
			}
		}
	}

	// PERF028 enhancement: `foldl' (acc: x: if pred x then true else acc) false xs` -> `builtins.any (x: pred x) xs`
	// and `foldl' (acc: x: if pred x then acc else false) true xs` -> `builtins.all (x: pred x) xs`.
	if isDirectBody {
		if ie, ok := bodyUnwrapped.(*nixparse.IfExpr); ok && !usesIdent(ie.Cond, accParam) {
			if isIdentNamed(initExpr, "false") && isIdentNamed(ie.Then, "true") && isIdentNamed(ie.Else, accParam) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s) %s",
					elemParam, strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan())), formatAsArg(a.file, listExpr)))
				a.emit("PERF028", app.Span,
					fmt.Sprintf("`%s` with `if ... then true else acc` evaluates every element instead of short-circuiting.", fnName),
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace boolean `if` fold with short-circuiting `builtins.any`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
			if isIdentNamed(initExpr, "true") && isIdentNamed(ie.Then, accParam) && isIdentNamed(ie.Else, "false") {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.all (%s: %s) %s",
					elemParam, strings.TrimSpace(a.file.Slice(ie.Cond.GetSpan())), formatAsArg(a.file, listExpr)))
				a.emit("PERF028", app.Span,
					fmt.Sprintf("`%s` with `if ... then acc else false` evaluates every element instead of short-circuiting.", fnName),
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace boolean `if` fold with short-circuiting `builtins.all`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}

	// Check binary expressions in fold body (direct)
	if bin, ok := bodyUnwrapped.(*nixparse.BinaryExpr); ok {
		switch bin.Op {
		case nixparse.TokOrOr:
			if isDirectBody && isIdentNamed(initExpr, "false") {
				var pred nixparse.Expr
				if isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
					pred = bin.Right
				} else if isIdentNamed(bin.Right, accParam) && !usesIdent(bin.Left, accParam) {
					pred = bin.Left
				}
				if pred != nil {
					repl := a.maybeWrapExpr(fmt.Sprintf("builtins.any (%s: %s) %s",
						elemParam, a.file.Slice(pred.GetSpan()), formatAsArg(a.file, listExpr)))
					a.emit("PERF028", app.Span,
						fmt.Sprintf("`%s` with `||` evaluates every element instead of short-circuiting on the first `true`.", fnName),
						fmt.Sprintf("Replace with `%s`.", repl),
						&Fix{
							Title: "Replace `||` fold with short-circuiting `builtins.any`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						})
					return
				}
			}
		case nixparse.TokAndAnd:
			if isDirectBody && isIdentNamed(initExpr, "true") {
				var pred nixparse.Expr
				if isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
					pred = bin.Right
				} else if isIdentNamed(bin.Right, accParam) && !usesIdent(bin.Left, accParam) {
					pred = bin.Left
				}
				if pred != nil {
					repl := a.maybeWrapExpr(fmt.Sprintf("builtins.all (%s: %s) %s",
						elemParam, a.file.Slice(pred.GetSpan()), formatAsArg(a.file, listExpr)))
					a.emit("PERF028", app.Span,
						fmt.Sprintf("`%s` with `&&` evaluates every element instead of short-circuiting on the first `false`.", fnName),
						fmt.Sprintf("Replace with `%s`.", repl),
						&Fix{
							Title: "Replace `&&` fold with short-circuiting `builtins.all`",
							Safe:  true,
							Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
						})
					return
				}
			}
		case nixparse.TokConcat:
			// PERF001: `acc ++ rhs` or `lhs ++ acc`
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Use `builtins.map`, `builtins.concatMap`, or `builtins.concatLists` instead of accumulating with `++`."
				var itemExpr nixparse.Expr
				if isDirectBody && isEmptyList(initExpr) {
					if !isRight && isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
						itemExpr = nixparse.UnwrapParen(bin.Right)
					} else if isRight && isIdentNamed(bin.Right, accParam) && !usesIdent(bin.Left, accParam) {
						itemExpr = nixparse.UnwrapParen(bin.Left)
					}
				}
				if itemExpr != nil {
					var repl string
					if isIdentNamed(itemExpr, elemParam) {
						repl = fmt.Sprintf("builtins.concatLists %s", formatAsArg(a.file, listExpr))
					} else if listLit, ok := itemExpr.(*nixparse.ListExpr); ok && len(listLit.Elems) == 1 {
						el := listLit.Elems[0]
						repl = fmt.Sprintf("builtins.map (%s: %s) %s", elemParam, a.file.Slice(el.GetSpan()), formatAsArg(a.file, listExpr))
					} else {
						repl = fmt.Sprintf("builtins.concatMap (%s: %s) %s", elemParam, a.file.Slice(itemExpr.GetSpan()), formatAsArg(a.file, listExpr))
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Replace quadratic `++` fold with `builtins.map`/`builtins.concatMap`/`builtins.concatLists`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF001", app.Span,
					fmt.Sprintf("Quadratic list concatenation (`++`) inside `%s` copies the accumulator on every element.", fnName),
					suggestion, fix)
				return
			}

		case nixparse.TokUpdate:
			// PERF002: `acc // rhs` or `lhs // acc`
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				var fix *Fix
				suggestion := "Use `lib.mergeAttrsList` (O(n log n) binary merge) or `builtins.listToAttrs` when keys are unique."
				if isDirectBody && !isRight && isIdentNamed(bin.Left, accParam) && isEmptyAttrSet(initExpr) && !usesIdent(bin.Right, accParam) && a.inScope("lib") && !a.isCallShadowed("lib.mergeAttrsList") {
					var repl string
					if isIdentNamed(bin.Right, elemParam) {
						repl = fmt.Sprintf("lib.mergeAttrsList %s", formatAsArg(a.file, listExpr))
					} else {
						repl = fmt.Sprintf("lib.mergeAttrsList (builtins.map (%s: %s) %s)", elemParam, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, listExpr))
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Replace quadratic `//` fold with `lib.mergeAttrsList`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF002", app.Span,
					fmt.Sprintf("Quadratic attribute set update (`//`) inside `%s` copies growing binding arrays every iteration.", fnName),
					suggestion, fix)
				return
			}

		case nixparse.TokPlus:
			// PERF003 (string concat) vs PERF013 (lazy foldr numeric)
			if isStringExpr(initExpr) && (isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) || leftMostPlusIs(bin, accParam)) {
				var fix *Fix
				suggestion := "Use `builtins.concatStringsSep` instead of repeated `+` in a fold."
				if isDirectBody && !isRight && isEmptyString(initExpr) && isIdentNamed(bin.Left, accParam) && !usesIdent(bin.Right, accParam) {
					var repl string
					if isIdentNamed(bin.Right, elemParam) {
						repl = fmt.Sprintf(`builtins.concatStringsSep "" %s`, formatAsArg(a.file, listExpr))
					} else {
						repl = fmt.Sprintf(`builtins.concatStringsSep "" (builtins.map (%s: %s) %s)`, elemParam, a.file.Slice(bin.Right.GetSpan()), formatAsArg(a.file, listExpr))
					}
					repl = a.maybeWrapExpr(repl)
					suggestion = fmt.Sprintf("Replace with `%s`.", repl)
					fix = &Fix{
						Title: "Replace quadratic string `+` fold with `builtins.concatStringsSep`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					}
				}
				a.emit("PERF003", app.Span,
					fmt.Sprintf("Quadratic string concatenation (`+`) inside `%s` copies the accumulated string on every element.", fnName),
					suggestion, fix)
				return
			}
			if isDirectBody && isRight && isNumericLit(initExpr) && (isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam)) {
				other := bin.Right
				if isIdentNamed(bin.Right, accParam) {
					other = bin.Left
				}
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.foldl' (%s: %s: %s + %s) %s %s",
					accParam, elemParam, accParam, a.file.Slice(other.GetSpan()),
					formatAsArg(a.file, initExpr), formatAsArg(a.file, listExpr)))
				a.emit("PERF013", app.Span,
					fmt.Sprintf("Lazy `%s` with `+` allocates an O(n) chain of nested thunks.", fnName),
					fmt.Sprintf("Replace with strict `%s`.", repl),
					&Fix{
						Title: "Replace lazy `foldr` numeric sum with strict `builtins.foldl'`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}

		case nixparse.TokStar:
			if isDirectBody && isRight && isNumericLit(initExpr) && (isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam)) {
				other := bin.Right
				if isIdentNamed(bin.Right, accParam) {
					other = bin.Left
				}
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.foldl' (%s: %s: %s * %s) %s %s",
					accParam, elemParam, accParam, a.file.Slice(other.GetSpan()),
					formatAsArg(a.file, initExpr), formatAsArg(a.file, listExpr)))
				a.emit("PERF013", app.Span,
					fmt.Sprintf("Lazy `%s` with `*` allocates an O(n) chain of nested thunks.", fnName),
					fmt.Sprintf("Replace with strict `%s`.", repl),
					&Fix{
						Title: "Replace lazy `foldr` numeric product with strict `builtins.foldl'`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
	}

	// Conditional quadratic accumulation inside `if ... then ... else ...` in a fold body
	// e.g. `foldl' (acc: x: if cond then acc else acc ++ [ x ]) [] xs`
	if ifExpr, ok := bodyUnwrapped.(*nixparse.IfExpr); ok {
		for _, branch := range []nixparse.Expr{ifExpr.Then, ifExpr.Else} {
			bExpr := unwrapLetBody(nixparse.UnwrapParen(branch))
			bin, ok := bExpr.(*nixparse.BinaryExpr)
			if !ok {
				continue
			}
			switch bin.Op {
			case nixparse.TokConcat:
				if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
					a.emit("PERF001", app.Span,
						fmt.Sprintf("Conditional quadratic list concatenation (`++`) inside `%s` copies the accumulator on every appended element.", fnName),
						"Use `builtins.filter`, `builtins.concatMap`, or `builtins.listToAttrs` instead of conditionally appending with `++`.",
						nil)
					return
				}
			case nixparse.TokUpdate:
				if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
					a.emit("PERF002", app.Span,
						fmt.Sprintf("Conditional quadratic attribute set update (`//`) inside `%s` copies growing binding arrays.", fnName),
						"Build a list of updates and merge with `lib.mergeAttrsList` or `builtins.listToAttrs`.",
						nil)
					return
				}
			case nixparse.TokPlus:
				if isStringExpr(initExpr) && (isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) || leftMostPlusIs(bin, accParam)) {
					a.emit("PERF003", app.Span,
						fmt.Sprintf("Conditional quadratic string concatenation (`+`) inside `%s` copies the growing string.", fnName),
						"Collect segments and join once with `builtins.concatStringsSep`.",
						nil)
					return
				}
			}
		}
	}

	// PERF003 via string interpolation: `foldl' (acc: x: "${acc}${expr}") "" xs`
	if str, ok := bodyUnwrapped.(*nixparse.StringExpr); ok && isStringExpr(initExpr) && len(str.Parts) >= 2 {
		if str.Parts[0].IsExpr && isIdentNamed(str.Parts[0].Expr, accParam) {
			a.emit("PERF003", app.Span,
				fmt.Sprintf("Quadratic string interpolation inside `%s` copies the growing string every iteration.", fnName),
				"Use `builtins.concatStringsSep` (or `lib.concatMapStrings`) instead of interpolating the fold accumulator.",
				nil)
		}
	}
}

func unwrapLetBody(e nixparse.Expr) nixparse.Expr {
	for {
		e = nixparse.UnwrapParen(e)
		if l, ok := e.(*nixparse.LetExpr); ok {
			e = l.Body
			continue
		}
		return e
	}
}

func isStringExpr(e nixparse.Expr) bool {
	_, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	return ok
}

func leftMostPlusIs(b *nixparse.BinaryExpr, ident string) bool {
	cur := nixparse.Expr(b)
	for {
		bin, ok := nixparse.UnwrapParen(cur).(*nixparse.BinaryExpr)
		if !ok || bin.Op != nixparse.TokPlus {
			return isIdentNamed(cur, ident)
		}
		cur = bin.Left
	}
}

func (a *analyzer) checkElem(app *nixparse.AppExpr, needle, haystack nixparse.Expr) {
	// PERF009: `elem k (attrNames s)` -> `builtins.hasAttr k s`
	if _, attrArgs, ok := a.matchCall(haystack, "attrNames"); ok && len(attrArgs) == 1 {
		repl := a.maybeWrapExpr(fmt.Sprintf("builtins.hasAttr %s %s", formatAsArg(a.file, needle), formatAsArg(a.file, attrArgs[0])))
		a.emit("PERF009", app.Span,
			"`elem k (attrNames s)` allocates a list of all attribute names and scans linearly.",
			fmt.Sprintf("Replace with `%s` (O(log n) zero-allocation binary search).", repl),
			&Fix{
				Title: "Replace `elem k (attrNames s)` with `builtins.hasAttr k s`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}

	// PERF005: `elem` inside loop/filter/map on a non-tiny haystack (skip large static string lists handled by PERF086)
	if a.loopDepth > 0 {
		if listLit, ok := nixparse.UnwrapParen(haystack).(*nixparse.ListExpr); ok && len(listLit.Elems) <= 6 {
			return
		}
		if _, isLargeStatic := extractLargeStaticStringList(haystack, largeStaticElemThreshold); isLargeStatic {
			return
		}
		a.emit("PERF005", app.Span,
			"`elem` performs an O(m) linear scan inside a traversal loop (O(n * m) overall).",
			"Convert the searched list to a lookup attrset once with `builtins.listToAttrs` and test `set ? ${x}` in O(log m).",
			nil)
	}
}

func (a *analyzer) checkBinary(b *nixparse.BinaryExpr) {
	// PERF038: long chained list concat `a ++ b ++ c ++ d ++ e ++ f ++ g`
	if b.Op == nixparse.TokConcat {
		if !a.checkChainedListConcat(b) {
			a.checkChainedSameCondOptionals(b)
		}
		return
	}
	// PERF096 & PERF149: chained literal attrset updates / same-cond `optionalAttrs` updates
	if b.Op == nixparse.TokUpdate {
		if !a.checkChainedLiteralAttrsetUpdate(b) {
			a.checkChainedSameCondOptionalAttrs(b)
		}
		return
	}
	// PERF006, PERF011, PERF027, PERF050, PERF051: emptiness and zero comparisons
	switch b.Op {
	case nixparse.TokEq, nixparse.TokNeq, nixparse.TokGt, nixparse.TokLt, nixparse.TokGeq, nixparse.TokLeq:
		if a.checkFilterEmptiness(b) {
			return
		}
		if a.checkAttrNamesEmptiness(b) {
			return
		}
		if a.checkListSetOpEmptiness(b) {
			return
		}
		if a.checkCountZeroCheck(b) {
			return
		}
		if a.checkLengthUniqueDuplicateCheck(b) {
			return
		}
		if a.checkFindFirstNullCheck(b) {
			return
		}
		if a.checkLengthSplitStringInfix(b) {
			return
		}
		if a.checkCompareListsZeroCmp(b) {
			return
		}
		if a.checkOptionalEmptinessCmp(b) {
			return
		}
		if a.checkLengthPreservingTransformEmptyCmp(b) {
			return
		}
		a.checkLengthEmptyList(b)
	}
}

func (a *analyzer) checkLengthEmptyList(b *nixparse.BinaryExpr) {
	checkSide := func(lenSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		_, lenArgs, ok := matchCall(lenSide, "length")
		if !ok || len(lenArgs) != 1 {
			return false
		}
		var opStr string
		switch {
		case op == nixparse.TokEq && isIntLitValue(numSide, "0"):
			opStr = "=="
		case (op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0"):
			opStr = "!="
		case op == nixparse.TokGeq && isIntLitValue(numSide, "1"):
			opStr = "!="
		default:
			return false
		}
		a.emit("PERF027", b.Span,
			"`length xs` comparison against 0 invokes the `length` primop instead of direct empty-list comparison.",
			fmt.Sprintf("If `%s` is known to be a list, prefer `%s %s [ ]`.",
				a.file.Slice(lenArgs[0].GetSpan()), formatAsEqOperand(a.file, lenArgs[0]), opStr),
			nil)
		return true
	}
	if checkSide(b.Left, b.Right, b.Op) {
		return
	}
	checkSide(b.Right, b.Left, flipComparison(b.Op))
}

func (a *analyzer) checkMapAttrNamesGetAttr(app *nixparse.AppExpr, fnArg, listArg nixparse.Expr) {
	_, attrArgs, ok := matchCall(listArg, "attrNames")
	if !ok || len(attrArgs) != 1 {
		return
	}
	setExpr := attrArgs[0]
	setPath, hasSetPath := nixparse.StaticCallPath(setExpr)
	if !hasSetPath {
		return
	}
	lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	kParam := lam.Param
	body := nixparse.UnwrapParen(lam.Body)

	matched := false
	// Pattern A: `k: s.${k}`
	if sel, ok := body.(*nixparse.SelectExpr); ok && sel.Default == nil && len(sel.Path) == 1 && sel.Path[0].IsDynamic {
		if targetPath, ok := nixparse.StaticCallPath(sel.Target); ok && targetPath == setPath && isIdentNamed(sel.Path[0].Dynamic, kParam) {
			matched = true
		}
	}
	// Pattern B: `k: builtins.getAttr k s`
	if !matched {
		if _, gaArgs, ok := matchCall(body, "getAttr"); ok && len(gaArgs) == 2 {
			if isIdentNamed(gaArgs[0], kParam) {
				if targetPath, ok := nixparse.StaticCallPath(gaArgs[1]); ok && targetPath == setPath {
					matched = true
				}
			}
		}
	}
	if !matched {
		return
	}
	repl := a.maybeWrapExpr("builtins.attrValues " + formatAsArg(a.file, setExpr))
	a.emit("PERF029", app.Span,
		"`map (k: s.${k}) (attrNames s)` allocates a key list and looks up every attribute individually.",
		fmt.Sprintf("Replace with native `%s`.", repl),
		&Fix{
			Title: "Replace `map (k: s.${k}) (attrNames s)` with `builtins.attrValues`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkMapAttrsToListUnusedKey(app *nixparse.AppExpr, fnArg, setArg nixparse.Expr) {
	// Skip if parent is `concatLists` (handled in one pass by PERF008) or `lib.flatten` with provably flat list (handled by PERF023).
	if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
		if _, clArgs, ok := matchCall(pApp, "concatLists"); ok && len(clArgs) == 1 && nixparse.UnwrapParen(clArgs[0]) == app {
			return
		}
		if pFn, flArgs, ok := matchCall(pApp, "flatten"); ok && len(flArgs) == 1 && nixparse.UnwrapParen(flArgs[0]) == app && (pFn == "lib.flatten" || pFn == "lib.lists.flatten") {
			if kParam, _, body, ok := extractTwoArgLambda(fnArg); ok {
				if bodyList, ok := nixparse.UnwrapParen(body).(*nixparse.ListExpr); ok && isProvablyFlatListWithStrings(bodyList, kParam) {
					return
				}
			}
		}
	}
	keyParam, valParam, body, ok := extractTwoArgLambda(fnArg)
	if !ok {
		// Also handle 1-arg curried lambda discarding key: `mapAttrsToList (_: f) s` -> `builtins.map f (builtins.attrValues s)`.
		if lam1, ok1 := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr); ok1 && !lam1.HasFormals && lam1.Param != "" {
			if _, isLam2 := nixparse.UnwrapParen(lam1.Body).(*nixparse.LambdaExpr); !isLam2 && !usesIdent(lam1.Body, lam1.Param) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map %s (builtins.attrValues %s)",
					formatAsArg(a.file, lam1.Body), formatAsArg(a.file, setArg)))
				a.emit("PERF030", app.Span,
					"`mapAttrsToList (_: f) s` ignores the attribute key and allocates a throwaway intermediate attrset.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace curried unused-key `mapAttrsToList` with `builtins.map` over `builtins.attrValues`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
			}
		}
		return
	}
	// Identity key projection: `mapAttrsToList (k: _: k) s` or `attrValues (mapAttrs (k: _: k) s)` -> `builtins.attrNames s`
	if isIdentNamed(body, keyParam) {
		repl := a.maybeWrapExpr("builtins.attrNames " + formatAsArg(a.file, setArg))
		a.emit("PERF030", app.Span,
			"`mapAttrsToList (k: _: k) s` allocates a throwaway intermediate attrset just to extract attribute names.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace key-identity `mapAttrsToList` with `builtins.attrNames`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if usesIdent(body, keyParam) {
		return
	}
	// PERF056: `mapAttrsToList (_: v: body) (filterAttrs (_: v: pred) s)` -> fused `builtins.map` + `builtins.filter` over `builtins.attrValues`
	if a.checkMapAttrsToListOfFilterAttrs(app, keyParam, valParam, body, setArg) {
		return
	}
	// Identity value projection: `mapAttrsToList (_: v: v) s` -> `builtins.attrValues s`
	if isIdentNamed(body, valParam) {
		repl := a.maybeWrapExpr("builtins.attrValues " + formatAsArg(a.file, setArg))
		a.emit("PERF030", app.Span,
			"`mapAttrsToList (_: v: v) s` allocates a throwaway intermediate attrset just to extract attribute values.",
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace value-identity `mapAttrsToList` with `builtins.attrValues`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) (builtins.attrValues %s)",
		valParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, setArg)))
	a.emit("PERF030", app.Span,
		"`mapAttrsToList` / `attrValues (mapAttrs ...)` ignores the key and allocates a throwaway intermediate attrset.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace key-ignoring `mapAttrsToList` with `builtins.map` over `builtins.attrValues`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkRecursiveTailBindings(bindings []nixparse.Binding) {
	for _, b := range bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			continue
		}
		fnName := ab.Path[0].Static
		// Only inspect bindings that define a function (lambda).
		if _, isLam := nixparse.UnwrapParen(ab.Value).(*nixparse.LambdaExpr); !isLam {
			continue
		}
		// Walk the function body looking for a recursive call to fnName passing `tail ...`.
		reported := false
		nixparse.Walk(ab.Value, func(n nixparse.Expr) bool {
			if reported {
				return false
			}
			app, ok := n.(*nixparse.AppExpr)
			if !ok {
				return true
			}
			fn, args := nixparse.FlattenApp(app)
			if !isIdentNamed(fn, fnName) {
				return true
			}
			for _, arg := range args {
				if _, tailArgs, ok := matchCall(arg, "tail"); ok && len(tailArgs) == 1 {
					reported = true
					a.emit("PERF025", app.Span,
						fmt.Sprintf("Recursive call `%s (... tail ...)` copies the remaining list array on every step (O(n^2)).", fnName),
						"Track an integer index with `builtins.elemAt` and `builtins.length`, or use `builtins.foldl'`/`builtins.genList`.",
						nil)
					return false
				}
				if _, initArgs, ok := matchCall(arg, "init"); ok && len(initArgs) == 1 {
					reported = true
					a.emit("PERF025", app.Span,
						fmt.Sprintf("Recursive call `%s (... init ...)` copies the remaining list array on every step (O(n^2)).", fnName),
						"Track an integer index with `builtins.elemAt` and `builtins.length`, or use `builtins.foldl'`/`builtins.genList`.",
						nil)
					return false
				}
				if _, dropArgs, ok := matchCall(arg, "drop"); ok && len(dropArgs) == 2 {
					reported = true
					a.emit("PERF025", app.Span,
						fmt.Sprintf("Recursive call `%s (... drop ...)` copies the remaining list array on every step (O(n^2)).", fnName),
						"Track an integer index with `builtins.elemAt` and `builtins.length`, or use `builtins.foldl'`/`builtins.genList`.",
						nil)
					return false
				}
			}
			return true
		})
	}
}

func (a *analyzer) checkFilterEmptiness(b *nixparse.BinaryExpr) bool {
	// Case 1: `filter p xs == []` or `[] == filter p xs` (or !=)
	if b.Op == nixparse.TokEq || b.Op == nixparse.TokNeq {
		var filterArgs []nixparse.Expr
		if _, args, ok := a.matchCall(b.Left, "filter"); ok && len(args) == 2 && isEmptyList(b.Right) {
			filterArgs = args
		} else if _, args, ok := a.matchCall(b.Right, "filter"); ok && len(args) == 2 && isEmptyList(b.Left) {
			filterArgs = args
		}
		if filterArgs != nil {
			anyExpr := fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, filterArgs[0]), formatAsArg(a.file, filterArgs[1]))
			repl := anyExpr
			if b.Op == nixparse.TokEq {
				repl = "!(" + anyExpr + ")"
			} else {
				repl = a.maybeWrapExpr(repl)
			}
			a.emit("PERF006", b.Span,
				"Comparing `filter ...` against `[]` evaluates the predicate on every element and allocates a list.",
				fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
				&Fix{
					Title: "Replace `filter ... == []` with `builtins.any`",
					Safe:  true,
					Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
				})
			return true
		}
	}

	// Case 2: `length (filter p xs) == 0` / `!= 0` / `> 0` / `>= 1` (and symmetric)
	checkSide := func(lenSide, numSide nixparse.Expr, op nixparse.TokenKind) (matched bool, isEmptyCheck bool) {
		_, lenArgs, ok := a.matchCall(lenSide, "length")
		if !ok || len(lenArgs) != 1 {
			return false, false
		}
		_, filterArgs, ok := a.matchCall(lenArgs[0], "filter")
		if !ok || len(filterArgs) != 2 {
			return false, false
		}
		switch {
		case op == nixparse.TokEq && isIntLitValue(numSide, "0"):
			matched, isEmptyCheck = true, true
		case (op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0"):
			matched, isEmptyCheck = true, false
		case op == nixparse.TokGeq && isIntLitValue(numSide, "1"):
			matched, isEmptyCheck = true, false
		default:
			return false, false
		}
		anyExpr := fmt.Sprintf("builtins.any %s %s", formatAsArg(a.file, filterArgs[0]), formatAsArg(a.file, filterArgs[1]))
		repl := anyExpr
		if isEmptyCheck {
			repl = "!(" + anyExpr + ")"
		} else {
			repl = a.maybeWrapExpr(repl)
		}
		a.emit("PERF006", b.Span,
			"`length (filter ...)` evaluates the entire list and allocates all matches just to check emptiness.",
			fmt.Sprintf("Replace with short-circuiting `%s`.", repl),
			&Fix{
				Title: "Replace `length (filter ...)` emptiness check with `builtins.any`",
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true, isEmptyCheck
	}

	if ok, _ := checkSide(b.Left, b.Right, b.Op); ok {
		return true
	}
	if ok, _ := checkSide(b.Right, b.Left, flipComparison(b.Op)); ok {
		return true
	}
	return false
}

func matchAttrKeysOrValues(e nixparse.Expr) (string, nixparse.Expr, bool) {
	if _, args, ok := matchCall(e, "attrNames"); ok && len(args) == 1 {
		return "attrNames", args[0], true
	}
	if _, args, ok := matchCall(e, "attrValues"); ok && len(args) == 1 {
		return "attrValues", args[0], true
	}
	return "", nil, false
}

func (a *analyzer) checkAttrNamesEmptiness(b *nixparse.BinaryExpr) bool {
	// Case 1: `attrNames s == []` / `attrValues s == []` (or !=)
	if b.Op == nixparse.TokEq || b.Op == nixparse.TokNeq {
		var kind string
		var setExpr nixparse.Expr
		if k, s, ok := matchAttrKeysOrValues(b.Left); ok && isEmptyList(b.Right) {
			kind, setExpr = k, s
		} else if k, s, ok := matchAttrKeysOrValues(b.Right); ok && isEmptyList(b.Left) {
			kind, setExpr = k, s
		}
		if setExpr != nil {
			opStr := "=="
			if b.Op == nixparse.TokNeq {
				opStr = "!="
			}
			repl := a.maybeWrapExpr(fmt.Sprintf("%s %s {}", formatAsEqOperand(a.file, setExpr), opStr))
			a.emit("PERF011", b.Span,
				fmt.Sprintf("`%s s == []` allocates a list of every attribute in `s` just to test emptiness.", kind),
				fmt.Sprintf("Replace with O(1) `%s`.", repl),
				&Fix{
					Title: fmt.Sprintf("Replace `%s` emptiness check with `{}` comparison", kind),
					Safe:  true,
					Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
				})
			return true
		}
	}

	// Case 2: `length (attrNames/attrValues s) == 0` / `!= 0` / `> 0` / `>= 1`
	checkSide := func(lenSide, numSide nixparse.Expr, op nixparse.TokenKind) bool {
		_, lenArgs, ok := matchCall(lenSide, "length")
		if !ok || len(lenArgs) != 1 {
			return false
		}
		kind, setExpr, ok := matchAttrKeysOrValues(lenArgs[0])
		if !ok {
			return false
		}
		var opStr string
		switch {
		case op == nixparse.TokEq && isIntLitValue(numSide, "0"):
			opStr = "=="
		case (op == nixparse.TokNeq || op == nixparse.TokGt) && isIntLitValue(numSide, "0"):
			opStr = "!="
		case op == nixparse.TokGeq && isIntLitValue(numSide, "1"):
			opStr = "!="
		default:
			return false
		}
		repl := a.maybeWrapExpr(fmt.Sprintf("%s %s {}", formatAsEqOperand(a.file, setExpr), opStr))
		a.emit("PERF011", b.Span,
			fmt.Sprintf("`length (%s s)` allocates a list of all attributes just to test emptiness.", kind),
			fmt.Sprintf("Replace with O(1) `%s`.", repl),
			&Fix{
				Title: fmt.Sprintf("Replace `length (%s s)` emptiness check with `{}` comparison", kind),
				Safe:  true,
				Edits: []TextEdit{{Start: b.Span.Start, End: b.Span.End, Replacement: repl}},
			})
		return true
	}

	if checkSide(b.Left, b.Right, b.Op) {
		return true
	}
	return checkSide(b.Right, b.Left, flipComparison(b.Op))
}

func flipComparison(op nixparse.TokenKind) nixparse.TokenKind {
	switch op {
	case nixparse.TokLt:
		return nixparse.TokGt
	case nixparse.TokGt:
		return nixparse.TokLt
	case nixparse.TokLeq:
		return nixparse.TokGeq
	case nixparse.TokGeq:
		return nixparse.TokLeq
	default:
		return op
	}
}

func (a *analyzer) checkListToAttrsMap(app *nixparse.AppExpr, arg nixparse.Expr) {
	_, mapArgs, ok := matchCall(arg, "map")
	if !ok || len(mapArgs) != 2 {
		return
	}
	_, attrArgs, ok := matchCall(mapArgs[1], "attrNames")
	if !ok || len(attrArgs) != 1 {
		return
	}
	setExpr := attrArgs[0]
	lam, ok := nixparse.UnwrapParen(mapArgs[0]).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	keyParam := lam.Param
	body := nixparse.UnwrapParen(lam.Body)

	var valExpr nixparse.Expr
	// Pattern A: `{ name = k; value = expr; }`
	if as, ok := body.(*nixparse.AttrSetExpr); ok && !as.Rec && !as.Legacy && len(as.Bindings) == 2 {
		var nameVal, valueVal nixparse.Expr
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				continue
			}
			switch ab.Path[0].Static {
			case "name":
				nameVal = ab.Value
			case "value":
				valueVal = ab.Value
			}
		}
		if nameVal != nil && valueVal != nil && isIdentNamed(nameVal, keyParam) {
			valExpr = valueVal
		}
	}
	// Pattern B: `lib.nameValuePair k expr`
	if valExpr == nil {
		if _, nvpArgs, ok := matchCall(body, "nameValuePair"); ok && len(nvpArgs) == 2 && isIdentNamed(nvpArgs[0], keyParam) {
			valExpr = nvpArgs[1]
		}
	}
	if valExpr == nil {
		return
	}

	// Build a clean deterministic replacement: `builtins.mapAttrs (k: _: <valExpr>) <set>`
	// (If valExpr references `set.${k}` and set is a simple ident, we can even substitute a clean `v` param!)
	valParam := "_"
	valSrc := a.file.Slice(valExpr.GetSpan())
	if setID, ok := nixparse.UnwrapParen(setExpr).(*nixparse.Ident); ok {
		fv := freeVars(valExpr)
		cand := "v"
		if fv[cand] || cand == keyParam {
			cand = "_v"
		}
		if !fv[cand] && cand != keyParam {
			replaced, count := replaceAttrDynamicSelect(a.file, valExpr, setID.Name, keyParam, cand)
			if count > 0 {
				valParam = cand
				valSrc = replaced
			}
		}
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.mapAttrs (%s: %s: %s) %s", keyParam, valParam, valSrc, formatAsArg(a.file, setExpr)))
	a.emit("PERF010", app.Span,
		"`listToAttrs (map ... (attrNames s))` allocates key lists, temporary `{name; value;}` sets, and re-sorts bindings.",
		fmt.Sprintf("Replace with native O(n) `%s`.", repl),
		&Fix{
			Title: "Replace `listToAttrs (map ... (attrNames s))` with `builtins.mapAttrs`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// replaceAttrDynamicSelect replaces occurrences of `setName.${keyName}` inside root with `newIdent`.
func replaceAttrDynamicSelect(f *nixparse.File, root nixparse.Expr, setName, keyName, newIdent string) (string, int) {
	base := root.GetSpan().Start
	var edits []TextEdit
	nixparse.Walk(root, func(e nixparse.Expr) bool {
		sel, ok := e.(*nixparse.SelectExpr)
		if !ok || sel.Default != nil || len(sel.Path) != 1 || !sel.Path[0].IsDynamic {
			return true
		}
		if isIdentNamed(sel.Target, setName) && isIdentNamed(sel.Path[0].Dynamic, keyName) {
			edits = append(edits, TextEdit{
				Start:       sel.Span.Start - base,
				End:         sel.Span.End - base,
				Replacement: newIdent,
			})
			return false
		}
		return true
	})
	if len(edits) == 0 {
		return f.Slice(root.GetSpan()), 0
	}
	orig := []byte(f.Slice(root.GetSpan()))
	out, n, _ := ApplyFixes(orig, []Diagnostic{{Fix: &Fix{Safe: true, Edits: edits}}}, false)
	return string(out), n
}

func (a *analyzer) checkGenListElemAt(app *nixparse.AppExpr, fnArg, lenArg nixparse.Expr) {
	_, lenArgs, ok := matchCall(lenArg, "length")
	if !ok || len(lenArgs) != 1 {
		return
	}
	listExpr := lenArgs[0]
	listIdent, ok := nixparse.UnwrapParen(listExpr).(*nixparse.Ident)
	if !ok {
		return
	}
	lam, ok := nixparse.UnwrapParen(fnArg).(*nixparse.LambdaExpr)
	if !ok || lam.HasFormals || lam.Param == "" {
		return
	}
	idxParam := lam.Param

	// Find all `elemAt listIdent idxParam` calls and count total references to idxParam in lam.Body.
	var elemAtSpans []nixparse.Span
	totalIdxRefs := 0
	elemAtIdxRefs := 0
	nixparse.Walk(lam.Body, func(e nixparse.Expr) bool {
		if id, ok := e.(*nixparse.Ident); ok && id.Name == idxParam {
			totalIdxRefs++
			return true
		}
		if appNode, ok := e.(*nixparse.AppExpr); ok {
			if _, eaArgs, ok := matchCall(appNode, "elemAt"); ok && len(eaArgs) == 2 {
				if isIdentNamed(eaArgs[0], listIdent.Name) && isIdentNamed(eaArgs[1], idxParam) {
					elemAtSpans = append(elemAtSpans, appNode.Span)
					elemAtIdxRefs++
					return false // don't double-count inside matched elemAt
				}
			}
		}
		return true
	})

	// If idxParam appears ONLY inside `elemAt xs i` calls, `builtins.map` is 100% equivalent!
	if elemAtIdxRefs == 0 || totalIdxRefs != 0 {
		return
	}
	fv := freeVars(lam.Body)
	elemParam := "x"
	if fv[elemParam] || elemParam == listIdent.Name {
		elemParam = "_elem"
	}
	base := lam.Body.GetSpan().Start
	var edits []TextEdit
	for _, sp := range elemAtSpans {
		edits = append(edits, TextEdit{
			Start:       sp.Start - base,
			End:         sp.End - base,
			Replacement: elemParam,
		})
	}
	bodySrc := []byte(a.file.Slice(lam.Body.GetSpan()))
	rewrittenBody, _, _ := ApplyFixes(bodySrc, []Diagnostic{{Fix: &Fix{Safe: true, Edits: edits}}}, false)
	repl := a.maybeWrapExpr(fmt.Sprintf("builtins.map (%s: %s) %s", elemParam, string(rewrittenBody), listIdent.Name))
	a.emit("PERF012", app.Span,
		"`genList (i: ... elemAt xs i ...) (length xs)` creates index thunks and repeated bounds checks instead of direct iteration.",
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace `genList` + `elemAt` with `builtins.map`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkImportNixpkgs(app *nixparse.AppExpr, args []nixparse.Expr) {
	if a.inFormalDefault > 0 {
		return
	}
	target := nixparse.UnwrapParen(args[0])
	isNixpkgs := false
	switch t := target.(type) {
	case *nixparse.SearchPath:
		if t.Raw == "<nixpkgs>" {
			isNixpkgs = true
		}
	case *nixparse.Ident:
		if t.Name == "nixpkgs" {
			isNixpkgs = true
		}
	case *nixparse.SelectExpr:
		if p, ok := nixparse.StaticCallPath(t); ok {
			if p == "inputs.nixpkgs" || p == "pkgs.path" || strings.HasSuffix(p, ".nixpkgs") {
				isNixpkgs = true
			}
		}
	}
	if !isNixpkgs {
		return
	}
	a.nixpkgsImports++
	if a.loopDepth > 0 || a.innerLambdaDepth > 0 || a.nixpkgsImports >= 2 {
		reason := "Multiple `import nixpkgs` instantiations in the same file"
		if a.loopDepth > 0 {
			reason = "`import nixpkgs` inside a map/filter/fold callback"
		} else if a.innerLambdaDepth > 0 {
			reason = "`import nixpkgs` inside a function body"
		}
		a.emit("PERF014", app.Span,
			reason+" evaluates separate Nixpkgs fixpoints (50–250 MiB RSS each).",
			"Instantiate `pkgs = import nixpkgs { ... }` once at the entry point and pass `pkgs` down as an argument.",
			nil)
	}
}

func (a *analyzer) checkPkgsExtend(app *nixparse.AppExpr, sel *nixparse.SelectExpr, method string, args []nixparse.Expr) {
	target := nixparse.UnwrapParen(sel.Target)
	// Case 1: Chained `(pkgs.extend a).extend b`
	if innerApp, ok := target.(*nixparse.AppExpr); ok {
		innerFn, _ := nixparse.FlattenApp(innerApp)
		if innerSel, ok := nixparse.UnwrapParen(innerFn).(*nixparse.SelectExpr); ok && len(innerSel.Path) == 1 {
			im := innerSel.Path[0].Static
			if im == "extend" || im == "appendOverlays" {
				a.emit("PERF015", app.Span,
					fmt.Sprintf("Chained `.%s` after `.%s` evaluates the full Nixpkgs fixpoint multiple times.", method, im),
					"Compose overlays into a single `pkgs.extend (lib.composeManyExtensions [ ... ])` or pass `overlays = [ ... ]` to `import nixpkgs`.",
					nil)
				return
			}
		}
	}
	// Case 2: Repeated `pkgs.extend` inside a file or inside a loop
	isPkgsTarget := false
	if id, ok := target.(*nixparse.Ident); ok && (id.Name == "pkgs" || strings.HasSuffix(id.Name, "Pkgs")) {
		isPkgsTarget = true
	} else if p, ok := nixparse.StaticCallPath(target); ok && strings.HasSuffix(p, ".pkgs") {
		isPkgsTarget = true
	}
	if !isPkgsTarget {
		return
	}
	a.pkgsExtends++
	if a.loopDepth > 0 || a.pkgsExtends >= 2 {
		msg := fmt.Sprintf("Repeated `pkgs.%s` in the same file re-evaluates the Nixpkgs fixpoint each time.", method)
		if a.loopDepth > 0 {
			msg = fmt.Sprintf("`pkgs.%s` inside a loop/map re-evaluates Nixpkgs per element.", method)
		}
		a.emit("PERF015", app.Span, msg,
			"Apply overlays once via top-level `nixpkgs.overlays` or a single composed `pkgs.extend`.",
			nil)
	}
}

func (a *analyzer) checkLoopInvariantIO(app *nixparse.AppExpr, fnName string, args []nixparse.Expr) {
	var isIO bool
	switch fnName {
	case "builtins.readFile", "builtins.readDir", "builtins.fromTOML":
		isIO = true
	case "builtins.fromJSON":
		// Flag `fromJSON (readFile ./const)` as a single finding rather than double-flagging.
		if _, rfArgs, ok := matchCall(args[0], "readFile"); ok && len(rfArgs) == 1 && isStaticPathExpr(rfArgs[0]) {
			a.emit("PERF021", app.Span,
				"`builtins.fromJSON (builtins.readFile <const-path>)` inside a lambda re-reads and re-parses JSON on every call.",
				"Hoist into a `let` binding outside the lambda so the file is parsed once.",
				nil)
			return
		}
		return
	}
	if !isIO {
		return
	}
	// Avoid double-reporting `readFile` when parent (unwrapping parens) is `fromJSON` or `fromTOML`.
	if fnName == "builtins.readFile" {
		if pApp, ok := a.enclosingNonParenParent().(*nixparse.AppExpr); ok {
			if pFn, ok := nixparse.StaticCallPath(pApp.Fn); ok && (pFn == "builtins.fromJSON" || pFn == "builtins.fromTOML") {
				return
			}
		}
	}
	if isStaticPathExpr(args[0]) {
		a.emit("PERF021", app.Span,
			fmt.Sprintf("`%s` on constant path `%s` inside a loop/map callback re-executes on every iteration.", fnName, a.file.Slice(args[0].GetSpan())),
			"Hoist this expression into a `let` binding outside the loop/lambda.",
			nil)
	}
}

func (a *analyzer) checkLibFlatten(app *nixparse.AppExpr, arg nixparse.Expr) {
	// Pattern 1: `lib.flatten (map f xs)`
	if _, mapArgs, ok := matchCall(arg, "map"); ok && len(mapArgs) == 2 {
		var fix *Fix
		suggestion := "If `f` returns 1-level lists, replace with native `builtins.concatMap` (10x–50x faster than pure-Nix `lib.flatten`)."
		if isProvablyFlatListFn(mapArgs[0]) {
			repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatMap %s %s", formatAsArg(a.file, mapArgs[0]), formatAsArg(a.file, mapArgs[1])))
			suggestion = fmt.Sprintf("Replace with native `%s`.", repl)
			fix = &Fix{
				Title: "Replace `lib.flatten (map ...)` with `builtins.concatMap`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			}
		}
		a.emit("PERF023", app.Span,
			"`lib.flatten (map ...)` recursively flattens in pure Nix instead of using the native C++ `builtins.concatMap` primop.",
			suggestion, fix)
		return
	}

	// Pattern 1b: `lib.flatten (lib.forEach xs f)`
	if _, feArgs, ok := matchCall(arg, "forEach"); ok && len(feArgs) == 2 {
		var fix *Fix
		suggestion := "If `f` returns 1-level lists, replace with native `builtins.concatMap` (avoids pure-Nix `lib.flatten` and `lib.forEach`)."
		if lam, ok := nixparse.UnwrapParen(feArgs[1]).(*nixparse.LambdaExpr); ok {
			if bodyList, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.ListExpr); ok && isProvablyFlatList(bodyList) {
				repl := a.maybeWrapExpr(fmt.Sprintf("builtins.concatMap %s %s", formatAsArg(a.file, feArgs[1]), formatAsArg(a.file, feArgs[0])))
				suggestion = fmt.Sprintf("Replace with native `%s`.", repl)
				fix = &Fix{
					Title: "Replace `lib.flatten (forEach ...)` with `builtins.concatMap`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
		}
		a.emit("PERF023", app.Span,
			"`lib.flatten (forEach ...)` recursively flattens in pure Nix instead of using the native C++ `builtins.concatMap` primop.",
			suggestion, fix)
		return
	}

	// Pattern 2: `lib.flatten (mapAttrsToList f s)` -> `builtins.concatLists` (or `builtins.concatMap` if key unused)
	if _, matlArgs, ok := matchCall(arg, "mapAttrsToList"); ok && len(matlArgs) == 2 {
		var fix *Fix
		suggestion := "If `f` returns 1-level lists, replace `lib.flatten` with native `builtins.concatLists` (avoids pure-Nix recursive traversal)."
		if kParam, vParam, body, ok := extractTwoArgLambda(matlArgs[0]); ok {
			if bodyList, ok := nixparse.UnwrapParen(body).(*nixparse.ListExpr); ok && isProvablyFlatListWithStrings(bodyList, kParam) {
				var repl string
				if !usesIdent(body, kParam) {
					repl = a.maybeWrapExpr(fmt.Sprintf("builtins.concatMap (%s: %s) (builtins.attrValues %s)",
						vParam, a.file.Slice(body.GetSpan()), formatAsArg(a.file, matlArgs[1])))
				} else {
					repl = a.maybeWrapExpr("builtins.concatLists " + formatAsArg(a.file, arg))
				}
				suggestion = fmt.Sprintf("Replace with native `%s`.", repl)
				fix = &Fix{
					Title: "Replace `lib.flatten (mapAttrsToList ...)` with native `builtins.concatLists`/`builtins.concatMap`",
					Safe:  true,
					Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
				}
			}
		}
		a.emit("PERF023", app.Span,
			"`lib.flatten (mapAttrsToList ...)` recursively walks every element in pure Nix instead of using native `builtins.concatLists`.",
			suggestion, fix)
		return
	}

	// Pattern 3: `lib.flatten (attrValues s)` or `lib.flatten (concatMap f xs)`
	if _, avArgs, ok := a.matchCall(arg, "attrValues"); ok && len(avArgs) == 1 {
		// Python PEP 621 `optional-dependencies` frequently contain nested lists of extras.
		if strings.Contains(a.file.Slice(avArgs[0].GetSpan()), "optional-dependencies") {
			return
		}
		a.emit("PERF023", app.Span,
			"`lib.flatten (attrValues ...)` recursively walks every element in pure Nix instead of single-level `builtins.concatLists`.",
			fmt.Sprintf("If each attribute value is a 1-level list, replace with `builtins.concatLists %s`.", formatAsArg(a.file, arg)),
			nil)
		return
	}
	if _, cmArgs, ok := matchCall(arg, "concatMap"); ok && len(cmArgs) == 2 {
		a.emit("PERF023", app.Span,
			"`lib.flatten (concatMap ...)` recursively flattens an already-concatenated list in pure Nix.",
			"If `concatMap` already returns flat elements, remove `lib.flatten` (or use `builtins.concatLists` for one extra level).",
			nil)
		return
	}

	// Pattern 4: `lib.flatten [ [a b] [c d] ]` or `lib.flatten [ a (lib.optional c b) ... ]`
	if outerList, ok := nixparse.UnwrapParen(arg).(*nixparse.ListExpr); ok && len(outerList.Elems) >= 1 {
		if len(outerList.Elems) >= 2 {
			allFlatSublists := true
			for _, el := range outerList.Elems {
				sub, ok := nixparse.UnwrapParen(el).(*nixparse.ListExpr)
				if !ok || !isProvablyFlatList(sub) {
					allFlatSublists = false
					break
				}
			}
			if allFlatSublists {
				repl := a.maybeWrapExpr("builtins.concatLists " + formatAsArg(a.file, arg))
				a.emit("PERF023", app.Span,
					"`lib.flatten` on a 2-level list literal runs pure-Nix recursion instead of native `builtins.concatLists`.",
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Replace `lib.flatten` with `builtins.concatLists`",
						Safe:  true,
						Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
					})
				return
			}
		}
		hasOptional := false
		for _, el := range outerList.Elems {
			if _, oArgs, ok := matchCall(el, "optional"); ok && len(oArgs) == 2 {
				hasOptional = true
				break
			}
			if _, oArgs, ok := matchCall(el, "optionals"); ok && len(oArgs) == 2 {
				hasOptional = true
				break
			}
		}
		if hasOptional {
			a.emit("PERF023", app.Span,
				"`lib.flatten [ ... (lib.optional/optionals ...) ... ]` recursively walks every element in pure Nix just to splice optional items.",
				"Use `[ a b ] ++ lib.optional c d` (or `builtins.concatLists`) instead of recursive `lib.flatten`.",
				nil)
		}
	}
}

func isProvablyFlatList(l *nixparse.ListExpr) bool {
	return isProvablyFlatListWithStrings(l, "")
}

func isProvablyFlatListWithStrings(l *nixparse.ListExpr, stringParam string) bool {
	for _, el := range l.Elems {
		u := nixparse.UnwrapParen(el)
		switch x := u.(type) {
		case *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
			*nixparse.PathExpr, *nixparse.AttrSetExpr:
			continue
		case *nixparse.Ident:
			if stringParam != "" && x.Name == stringParam {
				continue
			}
			return false
		case *nixparse.AppExpr:
			if _, tsArgs, ok := matchCall(x, "toString"); ok && len(tsArgs) == 1 {
				continue
			}
			return false
		case *nixparse.BinaryExpr:
			if x.Op == nixparse.TokPlus || x.Op == nixparse.TokMinus || x.Op == nixparse.TokStar || x.Op == nixparse.TokSlash {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func isLeafMetadataWithNS(ns nixparse.Expr) bool {
	p, ok := nixparse.StaticCallPath(ns)
	if !ok {
		return false
	}
	switch shortFnName(p) {
	case "maintainers", "licenses", "platforms", "sourceTypes", "types", "teams", "meta":
		return true
	}
	return false
}

func (a *analyzer) isFixpointOrBuilderLambda(lam *nixparse.LambdaExpr) bool {
	if !lam.HasFormals {
		switch lam.Param {
		case "finalAttrs", "prevAttrs", "oldAttrs":
			return true
		}
	}
	p := a.enclosingNonParenParent()
	switch pn := p.(type) {
	case *nixparse.AppExpr:
		fn, _ := nixparse.FlattenApp(pn)
		if fnPath, ok := nixparse.StaticCallPath(fn); ok {
			sh := shortFnName(fnPath)
			if isMkDerivationFn(fnPath) || sh == "overrideAttrs" || sh == "override" || sh == "overrideDerivation" || sh == "extend" {
				return true
			}
		}
	case *nixparse.LambdaExpr:
		// Second parameter of a top-level overlay `final: prev:` or `overrideAttrs (finalAttrs: prevAttrs: ...)`.
		if a.innerLambdaDepth == 0 && !lam.HasFormals {
			switch lam.Param {
			case "prev", "super", "prevAttrs", "oldAttrs", "old":
				return true
			}
		}
	}
	return false
}

func (a *analyzer) isInsideSourceFilterAttrSet() bool {
	// Top of a.parents is the enclosing AttrSetExpr; inspect its enclosing non-paren parent.
	for i := len(a.parents) - 2; i >= 0; i-- {
		switch pn := a.parents[i].(type) {
		case *nixparse.ParenExpr:
			continue
		case *nixparse.AppExpr:
			fn, _ := nixparse.FlattenApp(pn)
			if fnPath, ok := nixparse.StaticCallPath(fn); ok {
				switch shortFnName(fnPath) {
				case "cleanSourceWith", "toSource", "filterSource", "sourceByRegex", "sourceByGlobs", "sourceFilesBySuffices":
					return true
				}
			}
			return false
		default:
			return false
		}
	}
	return false
}

func (a *analyzer) checkWith(w *nixparse.WithExpr) {
	if a.withDepth > 0 {
		if w.Body != nil && isLeafMetadataWithNS(w.Namespace) && !containsLambda(w.Body) {
			return
		}
		a.emit("PERF018", w.Span,
			"Nested `with` scope chains dynamic attribute lookups and pins multiple attrsets in closures.",
			"Replace nested `with` with explicit `let inherit (...) ...; in` bindings.",
			nil)
		return
	}
	if a.loopDepth > 0 {
		a.emit("PERF018", w.Span,
			"`with` inside a loop/traversal callback performs dynamic attribute lookups on every iteration.",
			"Use explicit attribute selection (`x.attr`) or `let inherit (...) ...; in` bindings.",
			nil)
		return
	}
	if w.Body == nil {
		return
	}
	body := nixparse.UnwrapParen(w.Body)
	// Allow idiomatic flat lists of package/identifier names: `with pkgs; [ git curl jq ... ]`.
	if listLit, ok := body.(*nixparse.ListExpr); ok && isSimpleIdentList(listLit) {
		return
	}
	startLn, endLn := a.file.SpanLines(w.Body.GetSpan())
	lineSpan := endLn - startLn + 1
	_, isLambda := body.(*nixparse.LambdaExpr)
	if isLambda || (lineSpan > 60 && containsLambda(body)) {
		a.emit("PERF018", w.Span,
			fmt.Sprintf("Wide `with` scope (%d lines) wrapping closures forces dynamic lookups (`nrLookups`) and retains the namespace in closure environments.", lineSpan),
			"Replace with explicit `let inherit (ns) ...; in` or qualified references.",
			nil)
	}
}

func isSimpleIdentList(l *nixparse.ListExpr) bool {
	for _, el := range l.Elems {
		switch nixparse.UnwrapParen(el).(type) {
		case *nixparse.Ident, *nixparse.SelectExpr:
			continue
		default:
			return false
		}
	}
	return true
}

func containsLambda(e nixparse.Expr) bool {
	found := false
	nixparse.Walk(e, func(n nixparse.Expr) bool {
		if found {
			return false
		}
		if _, ok := n.(*nixparse.LambdaExpr); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func (a *analyzer) checkAttrSet(as *nixparse.AttrSetExpr) {
	if !as.Rec || as.Legacy {
		return
	}
	// Check PERF019: unnecessary `rec` with no self-references.
	if len(as.Bindings) == 0 {
		a.emitUnnecessaryRec(as)
		return
	}
	// Conservative checks: skip if dynamic attr names exist or `with` exists inside bindings.
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 0 || nb.Path[0].IsDynamic {
				return
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					return
				}
			}
		}
	}
	if !recSetHasSelfRef(as) {
		a.emitUnnecessaryRec(as)
	}
}

func (a *analyzer) emitUnnecessaryRec(as *nixparse.AttrSetExpr) {
	// Delete `rec` and any single space between `rec` and `{`.
	end := as.RecSpan.End
	for end < len(a.file.Src) && (a.file.Src[end] == ' ' || a.file.Src[end] == '\t') {
		end++
	}
	a.emit("PERF019", as.RecSpan,
		"Unnecessary `rec` attribute set: no binding references a sibling attribute.",
		"Remove `rec` to avoid allocating a recursive environment frame.",
		&Fix{
			Title: "Remove unnecessary `rec` keyword",
			Safe:  true,
			Edits: []TextEdit{{Start: as.RecSpan.Start, End: end, Replacement: ""}},
		})
}

func recSetHasSelfRef(as *nixparse.AttrSetExpr) bool {
	defined := make(map[string]bool, len(as.Bindings))
	addBindingNames(as.Bindings, defined)
	if len(defined) == 0 {
		return false
	}
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					for v := range freeVars(seg.Dynamic) {
						if defined[v] {
							return true
						}
					}
				}
			}
			for v := range freeVars(nb.Value) {
				if defined[v] {
					return true
				}
			}
		case *nixparse.InheritBinding:
			if nb.From != nil {
				for v := range freeVars(nb.From) {
					if defined[v] {
						return true
					}
				}
			}
		}
	}
	return false
}

func (a *analyzer) checkString(s *nixparse.StringExpr) {
	// PERF123: `wrapProgram`/`makeWrapper` repeated `--prefix`/`--suffix` on the same env var
	a.checkWrapProgramRepeatedPrefix(s)
	// PERF080: `"${./.}/subpath"` or `"${./dir}/file"` copies entire parent directory into /nix/store.
	if a.checkParentDirPathInterpolation(s) {
		return
	}
	// PERF016: `"${./.}"` copies unfiltered repo root into store!
	for _, p := range s.Parts {
		if !p.IsExpr {
			continue
		}
		if pe, ok := nixparse.UnwrapParen(p.Expr).(*nixparse.PathExpr); ok {
			if lit, static := pe.StaticPath(); static && isRootSelfPath(lit) {
				a.emit("PERF016", p.Span,
					"Interpolating `${./.}` copies the entire unfiltered directory into the Nix store.",
					"Use `lib.cleanSource ./.`, `lib.fileset.toSource`, or a subdirectory path instead.",
					nil)
			}
		}
	}
}

func matchCall(e nixparse.Expr, shortName string) (string, []nixparse.Expr, bool) {
	fn, args := nixparse.FlattenApp(e)
	full, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return "", nil, false
	}
	if full == shortName || full == "builtins."+shortName || full == "lib."+shortName ||
		strings.HasSuffix(full, "."+shortName) && (strings.HasPrefix(full, "lib.") || strings.HasPrefix(full, "builtins.")) {
		return full, args, true
	}
	return "", nil, false
}

func isStaticPathExpr(e nixparse.Expr) bool {
	p, ok := nixparse.UnwrapParen(e).(*nixparse.PathExpr)
	if !ok {
		return false
	}
	_, static := p.StaticPath()
	return static
}

func isRootSelfPath(lit string) bool {
	return lit == "./." || lit == "./"
}

func isRootOrParentPath(lit string) bool {
	return lit == "./." || lit == "./" || lit == "../." || lit == "../" || lit == "../.."
}

func isMkDerivationFn(full string) bool {
	s := shortFnName(full)
	switch s {
	case "mkDerivation", "buildGoModule", "buildRustPackage", "buildPythonPackage", "buildPythonApplication":
		return true
	}
	return false
}

func findDerivationCall(e nixparse.Expr) string {
	found := ""
	nixparse.Walk(e, func(node nixparse.Expr) bool {
		if found != "" {
			return false
		}
		app, ok := node.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, _ := nixparse.FlattenApp(app)
		full, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return true
		}
		switch shortFnName(full) {
		case "runCommand", "runCommandLocal", "runCommandCC", "runCommandNoCC",
			"writeText", "writeTextFile", "writeScript", "writeShellScript", "writeShellScriptBin",
			"mkDerivation", "derivation", "derivationStrict",
			"fetchurl", "fetchFromGitHub", "fetchzip", "fetchgit",
			"symlinkJoin", "buildEnv", "substituteAll":
			found = full
			return false
		}
		return true
	})
	return found
}
