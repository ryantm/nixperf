package refactor

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// TransformKind identifies a deterministic structural refactoring transform.
type TransformKind string

const (
	// TransformHoistLib hoists repeated loop-invariant `lib.*` selects (fixes PERF112).
	TransformHoistLib TransformKind = "hoist-lib"
	// TransformHoistInvariant hoists loop-invariant expensive calls out of traversal callbacks (fixes PERF228).
	TransformHoistInvariant TransformKind = "hoist-invariant"
	// TransformConsolidateParse consolidates repeated identical JSON/TOML parse calls within one scope (fixes PERF229).
	TransformConsolidateParse TransformKind = "consolidate-parse"
)

// Change describes a single structural refactoring applied to a file.
type Change struct {
	RuleID      string        `json:"rule_id"`
	Kind        TransformKind `json:"kind"`
	Line        int           `json:"line"`
	Col         int           `json:"col"`
	Description string        `json:"description"`
	Hoisted     []string      `json:"hoisted,omitempty"`
}

type textEdit struct {
	Start       int
	End         int
	Replacement string
}

const maxRefactorPasses = 8

// RefactorSource applies all safe structural refactorings (PERF112, PERF228, PERF229)
// to a single Nix source buffer, verifying round-trip parse validity after every transform.
// It never modifies flake.lock or adds flake .follows directives.
func RefactorSource(path string, src []byte) ([]byte, []Change, error) {
	parsed := nixparse.ParseBytes(path, src)
	if parsed.Root == nil || len(parsed.Errors) > 0 {
		return src, nil, nil
	}

	curSrc := append([]byte(nil), src...)
	var allChanges []Change
	seen := map[string]bool{string(curSrc): true}

	// Pass 1: Loop-invariant expensive expression hoisting (PERF228) first so invariant
	// `lib.<expensive>` calls lift out wholesale without leaving dead `inherit (lib)` bindings.
	curSrc, allChanges = runTransformPasses(path, curSrc, seen, allChanges, applyOneHoistInvariant)

	// Pass 2: Capture-avoiding loop-invariant lib.* hoisting (PERF112) on remaining callback selects.
	curSrc, allChanges = runTransformPasses(path, curSrc, seen, allChanges, applyOneHoistLib)

	// Pass 3: Intra-file duplicate parse consolidation (PERF229).
	curSrc, allChanges = runTransformPasses(path, curSrc, seen, allChanges, applyOneConsolidateParse)

	return curSrc, allChanges, nil
}

type transformStepFn func(f *nixparse.File) ([]byte, *Change, bool)

func runTransformPasses(path string, curSrc []byte, seen map[string]bool, changes []Change, step transformStepFn) ([]byte, []Change) {
	for pass := 0; pass < maxRefactorPasses; pass++ {
		f := nixparse.ParseBytes(path, curSrc)
		if f.Root == nil || len(f.Errors) > 0 {
			break
		}
		nextSrc, ch, ok := step(f)
		if !ok || ch == nil {
			break
		}
		key := string(nextSrc)
		if seen[key] {
			break
		}
		// Mandatory round-trip parse verification!
		verify := nixparse.ParseBytes(path, nextSrc)
		if verify.Root == nil || len(verify.Errors) > 0 {
			break
		}
		seen[key] = true
		curSrc = nextSrc
		changes = append(changes, *ch)
	}
	return curSrc, changes
}

// applyEdits applies non-overlapping byte-range edits onto src.
func applyEdits(src []byte, edits []textEdit) ([]byte, bool) {
	if len(edits) == 0 {
		return src, false
	}
	sorted := append([]textEdit(nil), edits...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})
	lastEnd := -1
	for _, ed := range sorted {
		if ed.Start < 0 || ed.End > len(src) || ed.Start > ed.End {
			return nil, false
		}
		if ed.Start < lastEnd {
			return nil, false
		}
		lastEnd = ed.End
	}
	var b strings.Builder
	b.Grow(len(src) + 64)
	cursor := 0
	for _, ed := range sorted {
		b.Write(src[cursor:ed.Start])
		b.WriteString(ed.Replacement)
		cursor = ed.End
	}
	b.Write(src[cursor:])
	return []byte(b.String()), true
}

// =============================================================================
// Traversal & AST Parent / Scope Utilities
// =============================================================================

type parentInfo struct {
	parent nixparse.Expr
	field  string // e.g. "let-body", "lambda-body", "attr-value", "paren", "if-then", "if-else", "with-body", "assert-body", "interp", "other"
	// enclosingLet is the immediately enclosing LetExpr when expr is its direct Body (possibly through parens).
	enclosingLet *nixparse.LetExpr
}

// buildParentMap records the direct AST parent and syntactic context for every Expr node.
func buildParentMap(root nixparse.Expr) map[nixparse.Expr]parentInfo {
	m := make(map[nixparse.Expr]parentInfo)
	var visit func(e nixparse.Expr, pi parentInfo)
	visit = func(e nixparse.Expr, pi parentInfo) {
		if e == nil {
			return
		}
		m[e] = pi
		switch n := e.(type) {
		case *nixparse.ParenExpr:
			// Propagate enclosingLet through wrapping parens on a let body.
			visit(n.Expr, parentInfo{parent: n, field: "paren", enclosingLet: pi.enclosingLet})
		case *nixparse.LetExpr:
			for _, b := range n.Bindings {
				visitBinding(b, n, visit)
			}
			visit(n.Body, parentInfo{parent: n, field: "let-body", enclosingLet: n})
		case *nixparse.AttrSetExpr:
			for _, b := range n.Bindings {
				visitBinding(b, n, visit)
			}
		case *nixparse.LambdaExpr:
			for _, fm := range n.Formals {
				if fm.Default != nil {
					visit(fm.Default, parentInfo{parent: n, field: "other"})
				}
			}
			visit(n.Body, parentInfo{parent: n, field: "lambda-body"})
		case *nixparse.IfExpr:
			visit(n.Cond, parentInfo{parent: n, field: "other"})
			visit(n.Then, parentInfo{parent: n, field: "if-then"})
			visit(n.Else, parentInfo{parent: n, field: "if-else"})
		case *nixparse.WithExpr:
			visit(n.Namespace, parentInfo{parent: n, field: "other"})
			visit(n.Body, parentInfo{parent: n, field: "with-body"})
		case *nixparse.AssertExpr:
			visit(n.Cond, parentInfo{parent: n, field: "other"})
			visit(n.Body, parentInfo{parent: n, field: "assert-body"})
		case *nixparse.AppExpr:
			visit(n.Fn, parentInfo{parent: n, field: "other"})
			visit(n.Arg, parentInfo{parent: n, field: "other"})
		case *nixparse.SelectExpr:
			visit(n.Target, parentInfo{parent: n, field: "other"})
			for _, seg := range n.Path {
				if seg.IsDynamic {
					visit(seg.Dynamic, parentInfo{parent: n, field: "interp"})
				}
			}
			if n.Default != nil {
				visit(n.Default, parentInfo{parent: n, field: "other"})
			}
		case *nixparse.HasAttrExpr:
			visit(n.Target, parentInfo{parent: n, field: "other"})
			for _, seg := range n.Path {
				if seg.IsDynamic {
					visit(seg.Dynamic, parentInfo{parent: n, field: "interp"})
				}
			}
		case *nixparse.UnaryExpr:
			visit(n.Expr, parentInfo{parent: n, field: "other"})
		case *nixparse.BinaryExpr:
			visit(n.Left, parentInfo{parent: n, field: "other"})
			visit(n.Right, parentInfo{parent: n, field: "other"})
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				visit(el, parentInfo{parent: n, field: "other"})
			}
		case *nixparse.StringExpr:
			for _, p := range n.Parts {
				if p.IsExpr {
					visit(p.Expr, parentInfo{parent: n, field: "interp"})
				}
			}
		case *nixparse.PathExpr:
			for _, p := range n.Parts {
				if p.IsExpr {
					visit(p.Expr, parentInfo{parent: n, field: "interp"})
				}
			}
		}
	}
	visit(root, parentInfo{parent: nil, field: "root"})
	return m
}

func visitBinding(b nixparse.Binding, owner nixparse.Expr, visit func(nixparse.Expr, parentInfo)) {
	switch nb := b.(type) {
	case *nixparse.AttrBinding:
		for _, seg := range nb.Path {
			if seg.IsDynamic {
				visit(seg.Dynamic, parentInfo{parent: owner, field: "interp"})
			}
		}
		visit(nb.Value, parentInfo{parent: owner, field: "attr-value"})
	case *nixparse.InheritBinding:
		if nb.From != nil {
			visit(nb.From, parentInfo{parent: owner, field: "other"})
		}
		for _, seg := range nb.Attrs {
			if seg.IsDynamic {
				visit(seg.Dynamic, parentInfo{parent: owner, field: "interp"})
			}
		}
	}
}

func needsParensForLet(pi parentInfo) bool {
	switch pi.field {
	case "root", "paren", "let-body", "lambda-body", "attr-value", "if-then", "if-else", "with-body", "assert-body", "interp":
		return false
	default:
		return true
	}
}

// nixKeywords lists reserved words and core constants that must never be hoisted as bare idents.
var nixKeywords = map[string]bool{
	"assert":  true,
	"else":    true,
	"if":      true,
	"in":      true,
	"inherit": true,
	"let":     true,
	"or":      true,
	"rec":     true,
	"then":    true,
	"with":    true,
	"true":    true,
	"false":   true,
	"null":    true,
}

func isValidBareNixIdent(s string) bool {
	if len(s) == 0 || nixKeywords[s] {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '\'') {
				return false
			}
		}
	}
	return true
}

func addBindingNames(bindings []nixparse.Binding, set map[string]bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) > 0 && !nb.Path[0].IsDynamic && nb.Path[0].Static != "" {
				set[nb.Path[0].Static] = true
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static != "" {
					set[seg.Static] = true
				}
			}
		}
	}
}

func cloneStringSet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+4)
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

// freeVarsExcluding returns all free variables of e, skipping any sub-expression whose Span
// is in skipSpans (used to check whether a candidate hoisted name is referenced elsewhere).
func freeVarsExcluding(e nixparse.Expr, skipSpans map[nixparse.Span]bool) map[string]bool {
	out := make(map[string]bool)
	collectFreeVars(e, nil, skipSpans, out)
	return out
}

func collectFreeVars(e nixparse.Expr, bound map[string]bool, skipSpans map[nixparse.Span]bool, out map[string]bool) {
	if e == nil {
		return
	}
	if len(skipSpans) > 0 && skipSpans[e.GetSpan()] {
		return
	}
	switch n := e.(type) {
	case *nixparse.Ident:
		if !bound[n.Name] {
			out[n.Name] = true
		}
	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				collectFreeVars(p.Expr, bound, skipSpans, out)
			}
		}
	case *nixparse.PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				collectFreeVars(p.Expr, bound, skipSpans, out)
			}
		}
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			collectFreeVars(el, bound, skipSpans, out)
		}
	case *nixparse.AttrSetExpr:
		innerBound := bound
		if n.Rec || n.Legacy {
			innerBound = cloneStringSet(bound)
			addBindingNames(n.Bindings, innerBound)
		}
		collectBindingsFreeVars(n.Bindings, bound, innerBound, skipSpans, out)
	case *nixparse.LetExpr:
		innerBound := cloneStringSet(bound)
		addBindingNames(n.Bindings, innerBound)
		collectBindingsFreeVars(n.Bindings, bound, innerBound, skipSpans, out)
		collectFreeVars(n.Body, innerBound, skipSpans, out)
	case *nixparse.IfExpr:
		collectFreeVars(n.Cond, bound, skipSpans, out)
		collectFreeVars(n.Then, bound, skipSpans, out)
		collectFreeVars(n.Else, bound, skipSpans, out)
	case *nixparse.WithExpr:
		collectFreeVars(n.Namespace, bound, skipSpans, out)
		collectFreeVars(n.Body, bound, skipSpans, out)
	case *nixparse.AssertExpr:
		collectFreeVars(n.Cond, bound, skipSpans, out)
		collectFreeVars(n.Body, bound, skipSpans, out)
	case *nixparse.LambdaExpr:
		innerBound := cloneStringSet(bound)
		if n.Param != "" && n.Param != "_" {
			innerBound[n.Param] = true
		}
		for _, f := range n.Formals {
			if f.Name != "" && f.Name != "_" {
				innerBound[f.Name] = true
			}
		}
		for _, f := range n.Formals {
			if f.Default != nil {
				collectFreeVars(f.Default, innerBound, skipSpans, out)
			}
		}
		collectFreeVars(n.Body, innerBound, skipSpans, out)
	case *nixparse.AppExpr:
		collectFreeVars(n.Fn, bound, skipSpans, out)
		collectFreeVars(n.Arg, bound, skipSpans, out)
	case *nixparse.SelectExpr:
		collectFreeVars(n.Target, bound, skipSpans, out)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				collectFreeVars(seg.Dynamic, bound, skipSpans, out)
			}
		}
		if n.Default != nil {
			collectFreeVars(n.Default, bound, skipSpans, out)
		}
	case *nixparse.HasAttrExpr:
		collectFreeVars(n.Target, bound, skipSpans, out)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				collectFreeVars(seg.Dynamic, bound, skipSpans, out)
			}
		}
	case *nixparse.UnaryExpr:
		collectFreeVars(n.Expr, bound, skipSpans, out)
	case *nixparse.BinaryExpr:
		collectFreeVars(n.Left, bound, skipSpans, out)
		collectFreeVars(n.Right, bound, skipSpans, out)
	case *nixparse.ParenExpr:
		collectFreeVars(n.Expr, bound, skipSpans, out)
	}
}

func collectBindingsFreeVars(bindings []nixparse.Binding, outerBound, innerBound map[string]bool, skipSpans map[nixparse.Span]bool, out map[string]bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					collectFreeVars(seg.Dynamic, innerBound, skipSpans, out)
				}
			}
			collectFreeVars(nb.Value, innerBound, skipSpans, out)
		case *nixparse.InheritBinding:
			if nb.From != nil {
				collectFreeVars(nb.From, innerBound, skipSpans, out)
				for _, seg := range nb.Attrs {
					if seg.IsDynamic {
						collectFreeVars(seg.Dynamic, innerBound, skipSpans, out)
					}
				}
			} else {
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && seg.Static != "" {
						if !outerBound[seg.Static] {
							out[seg.Static] = true
						}
					}
				}
			}
		}
	}
}

// collectAllIdents returns every identifier name appearing anywhere in e (free or bound).
func collectAllIdents(e nixparse.Expr) map[string]bool {
	out := make(map[string]bool)
	nixparse.Walk(e, func(node nixparse.Expr) bool {
		switch n := node.(type) {
		case *nixparse.Ident:
			out[n.Name] = true
		case *nixparse.LambdaExpr:
			if n.Param != "" {
				out[n.Param] = true
			}
			for _, fm := range n.Formals {
				out[fm.Name] = true
			}
		case *nixparse.LetExpr:
			addBindingNames(n.Bindings, out)
		case *nixparse.AttrSetExpr:
			addBindingNames(n.Bindings, out)
		}
		return true
	})
	return out
}

func chooseFreshName(base string, avoid ...map[string]bool) string {
	isTaken := func(name string) bool {
		if nixKeywords[name] {
			return true
		}
		for _, m := range avoid {
			if m[name] {
				return true
			}
		}
		return false
	}
	if !isTaken(base) {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if !isTaken(cand) {
			return cand
		}
	}
}

func shortFnName(path string) string {
	if idx := strings.LastIndexByte(path, '.'); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

// loopCallInfo describes a traversal call (map, filter, concatMap, mapAttrs, genList, foldl', etc.).
type loopCallInfo struct {
	app           *nixparse.AppExpr
	fnName        string
	callback      *nixparse.LambdaExpr
	callbackDepth int // number of curried callback parameters (1 for map/filter/genList, 2 for mapAttrs/foldl')
}

// matchLoopCall checks if app is a full traversal call with a lambda callback.
func matchLoopCall(app *nixparse.AppExpr) (loopCallInfo, bool) {
	fn, args := nixparse.FlattenApp(app)
	fnName, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return loopCallInfo{}, false
	}
	sh := shortFnName(fnName)
	var cbIdx, minArgs, cbDepth int
	switch sh {
	case "map", "filter", "concatMap", "genList", "all", "any", "concatMapStrings":
		cbIdx, minArgs, cbDepth = 0, 2, 1
	case "mapAttrs", "mapAttrsToList", "filterAttrs":
		cbIdx, minArgs, cbDepth = 0, 2, 2
	case "foldl'":
		cbIdx, minArgs, cbDepth = 0, 3, 2
	case "concatMapStringsSep":
		cbIdx, minArgs, cbDepth = 1, 3, 1
	case "forEach":
		cbIdx, minArgs, cbDepth = 1, 2, 1
	default:
		return loopCallInfo{}, false
	}
	if len(args) != minArgs {
		return loopCallInfo{}, false
	}
	cb, ok := nixparse.UnwrapParen(args[cbIdx]).(*nixparse.LambdaExpr)
	if !ok {
		return loopCallInfo{}, false
	}
	return loopCallInfo{
		app:           app,
		fnName:        fnName,
		callback:      cb,
		callbackDepth: cbDepth,
	}, true
}

// isOuterApp checks if app is the outermost AppExpr of a flattened call (not the Fn of a parent AppExpr).
func isOuterApp(app *nixparse.AppExpr, parents map[nixparse.Expr]parentInfo) bool {
	cur := nixparse.Expr(app)
	for {
		pi, ok := parents[cur]
		if !ok || pi.parent == nil {
			return true
		}
		if p, isParen := pi.parent.(*nixparse.ParenExpr); isParen {
			cur = p
			continue
		}
		if pApp, isApp := pi.parent.(*nixparse.AppExpr); isApp && pApp.Fn == cur {
			return false
		}
		return true
	}
}

func isNixIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isNixPathChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '+'
}

func isNixURISchemeChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.'
}

func isNixURIBodyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '%' || c == '/' || c == '?' || c == ':' || c == '@' || c == '&' || c == '=' ||
		c == '+' || c == '$' || c == ',' || c == '-' || c == '_' || c == '.' || c == '!' ||
		c == '~' || c == '*' || c == '\''
}

// isSafeBeforeIdent reports whether placing a bare Nix identifier (or keyword like `let`)
// starting at byte offset pos cannot merge with or alter the lexing of whatever precedes pos.
// Notably, `:` is excluded because `x:ident` / `x:let` lexes as a Nix URI literal, `/` is
// excluded because `a/ident` lexes as a Nix path, and identifier/number/operator characters
// like `-`, `+`, `.`, or letters/digits are excluded to prevent silent token merges.
func isSafeBeforeIdent(src []byte, pos int) bool {
	if pos <= 0 || pos > len(src) {
		return true
	}
	switch src[pos-1] {
	case ' ', '\t', '\n', '\r', '(', '[', '{', '=', ';', ',':
		return true
	default:
		return false
	}
}

// canContinueAsPathOrURI reports whether appending src[pos:] directly onto a bare Nix
// identifier could cause Nix's lexer to lex the combined sequence as a path literal
// (`[a-zA-Z0-9._+-]*(/[a-zA-Z0-9._+-]+|/${...})`) or URI literal
// (`[a-zA-Z][a-zA-Z0-9+.-]*:[URIBodyChar]+`).
func canContinueAsPathOrURI(src []byte, pos int) bool {
	i := pos
	for i < len(src) && isNixPathChar(src[i]) {
		i++
	}
	if i < len(src) && src[i] == '/' && i+1 < len(src) {
		if isNixPathChar(src[i+1]) || (src[i+1] == '$' && i+2 < len(src) && src[i+2] == '{') {
			return true
		}
	}
	j := pos
	for j < len(src) && isNixURISchemeChar(src[j]) {
		j++
	}
	if j < len(src) && src[j] == ':' && j+1 < len(src) && isNixURIBodyChar(src[j+1]) {
		return true
	}
	return false
}

// isSafeAfterIdent reports whether ending a bare Nix identifier at byte offset pos
// cannot merge with or alter the lexing of whatever immediately follows pos (e.g.
// identifier continuation `a-zA-Z0-9_'-`, `-1`/`->`, `”` indented strings, paths
// via `/` or `./` or `+a/b`, URIs via `:`, or adjacent list/application elements).
func isSafeAfterIdent(src []byte, pos int, expr nixparse.Expr, parents map[nixparse.Expr]parentInfo) bool {
	if pos < 0 || pos >= len(src) {
		return true
	}
	switch src[pos] {
	case ' ', '\t', '\n', '\r', ')', ']', '}', ';', ',', '#',
		'=', '!', '<', '>', '&', '|', '?', '*':
		return true
	case '.':
		// Allow `(expr).a` -> `ident.a` only when expr is the actual SelectExpr target
		// and the following bytes cannot form a Nix path (e.g. `./foo`, `.a/b`) or URI.
		if pi, ok := parents[expr]; ok {
			if sel, isSel := pi.parent.(*nixparse.SelectExpr); isSel && sel.Target == expr {
				return !canContinueAsPathOrURI(src, pos)
			}
		}
		return false
	default:
		return false
	}
}

// replacementSpanForIdent returns the span to replace when substituting an Expr with a single Ident.
// If the expr is wrapped in a single redundant ParenExpr and both boundaries are safe
// delimiters (cannot merge with preceding or following tokens into an identifier, path, or URI),
// the parens are stripped for clean output (e.g. `(builtins.fromJSON raw).a` -> `parsedData.a`).
func replacementSpanForIdent(f *nixparse.File, e nixparse.Expr, parents map[nixparse.Expr]parentInfo) nixparse.Span {
	sp := e.GetSpan()
	pi, ok := parents[e]
	if !ok {
		return sp
	}
	paren, isParen := pi.parent.(*nixparse.ParenExpr)
	if !isParen || paren.Expr != e {
		return sp
	}
	if !isSafeBeforeIdent(f.Src, paren.Span.Start) {
		return sp
	}
	if !isSafeAfterIdent(f.Src, paren.Span.End, paren, parents) {
		return sp
	}
	return paren.Span
}

// replacementEditForIdent builds a textEdit replacing e with a bare Nix identifier.
// It strips redundant outer parens when safe on both sides, preserves existing outer
// parens when stripping would merge adjacent tokens, and adds protective parens for
// unparenthesized expressions whose boundaries would otherwise merge with a bare ident
// (e.g. `builtins.fromJSON "10"-1` -> `(parsedData)-1`, `lib."toLower"x` -> `(toLower)x`,
// `f(lib).toLower` -> `f(toLower)`).
func replacementEditForIdent(f *nixparse.File, e nixparse.Expr, ident string, parents map[nixparse.Expr]parentInfo) textEdit {
	sp := e.GetSpan()
	repSpan := replacementSpanForIdent(f, e, parents)
	if repSpan != sp {
		return textEdit{
			Start:       repSpan.Start,
			End:         repSpan.End,
			Replacement: ident,
		}
	}
	if pi, ok := parents[e]; ok {
		if paren, isParen := pi.parent.(*nixparse.ParenExpr); isParen && paren.Expr == e {
			return textEdit{
				Start:       sp.Start,
				End:         sp.End,
				Replacement: ident,
			}
		}
	}
	// For unparenthesized expressions, if the span already began with a Nix ident start byte
	// (e.g. `!lib.foo`), replacing it with another bare ident cannot introduce a new left merge.
	needLeftParen := !isSafeBeforeIdent(f.Src, sp.Start) &&
		(sp.Start >= len(f.Src) || !isNixIdentStart(f.Src[sp.Start]))
	needRightParen := !isSafeAfterIdent(f.Src, sp.End, e, parents)
	rep := ident
	if needLeftParen || needRightParen {
		rep = "(" + ident + ")"
	}
	return textEdit{
		Start:       sp.Start,
		End:         sp.End,
		Replacement: rep,
	}
}

// letInsertionPoint computes the byte offset and prefix string to append bindings inside an existing LetExpr.
func letInsertionPoint(f *nixparse.File, letExpr *nixparse.LetExpr, bindingLines []string) textEdit {
	if len(letExpr.Bindings) == 0 {
		pos := letExpr.Span.Start + len("let")
		return textEdit{
			Start:       pos,
			End:         pos,
			Replacement: " " + strings.Join(bindingLines, " "),
		}
	}
	lastB := letExpr.Bindings[len(letExpr.Bindings)-1]
	insertPos := lastB.GetSpan().End

	letStartLine := f.Lines.LineCol(letExpr.Span.Start).Line
	bodyStartLine := f.Lines.LineCol(letExpr.Body.GetSpan().Start).Line
	multiLine := letStartLine != bodyStartLine

	if !multiLine {
		return textEdit{
			Start:       insertPos,
			End:         insertPos,
			Replacement: " " + strings.Join(bindingLines, " "),
		}
	}

	// Preserve trailing inline comment on the last binding's line.
	rest := f.Src[insertPos:]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '\n' {
			break
		}
		if rest[i] == '#' {
			// Advance insertPos to just before '\n' (or EOF).
			for i < len(rest) && rest[i] != '\n' {
				i++
			}
			insertPos += i
			break
		}
		if rest[i] != ' ' && rest[i] != '\t' && rest[i] != '\r' {
			break
		}
	}

	lastBLine := f.Lines.LineCol(lastB.GetSpan().Start).Line
	indent := leadingIndent(f.LineText(lastBLine))
	var sb strings.Builder
	for _, line := range bindingLines {
		sb.WriteByte('\n')
		sb.WriteString(indent)
		sb.WriteString(line)
	}
	return textEdit{
		Start:       insertPos,
		End:         insertPos,
		Replacement: sb.String(),
	}
}

func leadingIndent(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

// buildWrapLetEdits constructs edits to wrap targetExpr in `let <bindings> in <targetExpr>`,
// or insert into enclosingLet if mergeLet != nil.
func buildWrapLetEdits(f *nixparse.File, targetExpr nixparse.Expr, mergeLet *nixparse.LetExpr, pi parentInfo, bindingLines []string, innerEdits []textEdit) []textEdit {
	if mergeLet != nil {
		edits := make([]textEdit, 0, len(innerEdits)+1)
		edits = append(edits, letInsertionPoint(f, mergeLet, bindingLines))
		edits = append(edits, innerEdits...)
		return edits
	}

	// Wrap targetExpr in a new `let ... in ...` expression.
	// Note: because we edit inner spans inside targetExpr AND wrap targetExpr's boundary,
	// we emit separate prefix and (optional) suffix zero-length edits at targetExpr.Span.Start and End!
	sp := targetExpr.GetSpan()
	startLine, endLine := f.SpanLines(sp)
	multiLine := startLine != endLine

	needParens := needsParensForLet(pi)
	needLeadSpace := !needParens && sp.Start > 0 && !isSafeBeforeIdent(f.Src, sp.Start)
	var prefix, suffix string
	if !multiLine {
		if needParens {
			prefix = "(let " + strings.Join(bindingLines, " ") + " in "
			suffix = ")"
		} else if needLeadSpace {
			prefix = " let " + strings.Join(bindingLines, " ") + " in "
		} else {
			prefix = "let " + strings.Join(bindingLines, " ") + " in "
		}
	} else {
		indent := leadingIndent(f.LineText(startLine))
		innerIndent := indent + "  "
		var pb strings.Builder
		if needParens {
			pb.WriteString("(")
		} else if needLeadSpace {
			pb.WriteByte(' ')
		}
		pb.WriteString("let\n")
		for _, line := range bindingLines {
			pb.WriteString(innerIndent)
			pb.WriteString(line)
			pb.WriteByte('\n')
		}
		pb.WriteString(indent)
		pb.WriteString("in ")
		prefix = pb.String()
		if needParens {
			suffix = ")"
		}
	}

	edits := make([]textEdit, 0, len(innerEdits)+2)
	edits = append(edits, textEdit{Start: sp.Start, End: sp.Start, Replacement: prefix})
	edits = append(edits, innerEdits...)
	if suffix != "" {
		edits = append(edits, textEdit{Start: sp.End, End: sp.End, Replacement: suffix})
	}
	return edits
}

// =============================================================================
// Transform 1: Capture-Avoiding Loop-Invariant `lib.*` Hoisting (PERF112)
// =============================================================================

type libSelectSite struct {
	sel    *nixparse.SelectExpr
	prefix string // "lib" or "lib.<mod>"
	leaf   string // "<fn>"
}

func applyOneHoistLib(f *nixparse.File) ([]byte, *Change, bool) {
	parents := buildParentMap(f.Root)

	var resultSrc []byte
	var resultChange *Change
	var found bool

	// Walk with lexical enclosing-let and enclosing-bound tracking.
	var walk func(e nixparse.Expr, enclosingBound map[string]bool, enclosingLetBound map[string]bool)
	walk = func(e nixparse.Expr, enclosingBound map[string]bool, enclosingLetBound map[string]bool) {
		if e == nil || found {
			return
		}
		switch n := e.(type) {
		case *nixparse.LetExpr:
			nextBound := cloneStringSet(enclosingBound)
			nextLetBound := cloneStringSet(enclosingLetBound)
			addBindingNames(n.Bindings, nextBound)
			addBindingNames(n.Bindings, nextLetBound)
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					walk(child, nextBound, nextLetBound)
				})
			}
			walk(n.Body, nextBound, nextLetBound)
			return
		case *nixparse.AttrSetExpr:
			nextBound := enclosingBound
			if n.Rec || n.Legacy {
				nextBound = cloneStringSet(enclosingBound)
				addBindingNames(n.Bindings, nextBound)
			}
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					walk(child, nextBound, enclosingLetBound)
				})
			}
			return
		case *nixparse.LambdaExpr:
			nextBound := cloneStringSet(enclosingBound)
			if n.Param != "" && n.Param != "_" {
				nextBound[n.Param] = true
			}
			for _, fm := range n.Formals {
				if fm.Name != "" && fm.Name != "_" {
					nextBound[fm.Name] = true
				}
			}
			for _, fm := range n.Formals {
				if fm.Default != nil {
					walk(fm.Default, nextBound, enclosingLetBound)
				}
			}
			walk(n.Body, nextBound, enclosingLetBound)
			return
		case *nixparse.AppExpr:
			if isOuterApp(n, parents) {
				if loop, ok := matchLoopCall(n); ok {
					if src, ch, ok := tryHoistLibInLoop(f, loop, parents, enclosingBound, enclosingLetBound); ok {
						resultSrc = src
						resultChange = ch
						found = true
						return
					}
				}
			}
			walk(n.Fn, enclosingBound, enclosingLetBound)
			walk(n.Arg, enclosingBound, enclosingLetBound)
			return
		}
		walkDirectChildren(e, func(child nixparse.Expr) {
			walk(child, enclosingBound, enclosingLetBound)
		})
	}

	walk(f.Root, map[string]bool{}, map[string]bool{})
	return resultSrc, resultChange, found
}

func tryHoistLibInLoop(
	f *nixparse.File,
	loop loopCallInfo,
	parents map[nixparse.Expr]parentInfo,
	enclosingBound map[string]bool,
	enclosingLetBound map[string]bool,
) ([]byte, *Change, bool) {
	// If the callback lambda itself shadows `lib`, we cannot hoist outer `lib.*`.
	if lambdaBindsName(loop.callback, loop.callbackDepth, "lib") {
		return nil, nil, false
	}

	// Collect all safe lib.<fn> and lib.<mod>.<fn> selects inside the callback body,
	// tracking callback-internal shadowing and `with` nesting.
	var sites []libSelectSite
	shadowedInCallback := make(map[string]bool)

	var collect func(e nixparse.Expr, localBound map[string]bool, withDepth int)
	collect = func(e nixparse.Expr, localBound map[string]bool, withDepth int) {
		if e == nil {
			return
		}
		switch n := e.(type) {
		case *nixparse.SelectExpr:
			if n.Default == nil && !localBound["lib"] && withDepth == 0 {
				if id, ok := nixparse.UnwrapParen(n.Target).(*nixparse.Ident); ok && id.Name == "lib" {
					if len(n.Path) == 1 && !n.Path[0].IsDynamic {
						leaf := n.Path[0].Static
						if isValidBareNixIdent(leaf) && leaf != "lib" && !localBound[leaf] {
							sites = append(sites, libSelectSite{sel: n, prefix: "lib", leaf: leaf})
							return
						}
					} else if len(n.Path) == 2 && !n.Path[0].IsDynamic && !n.Path[1].IsDynamic {
						mod := n.Path[0].Static
						leaf := n.Path[1].Static
						if isValidBareNixIdent(mod) && isValidBareNixIdent(leaf) && leaf != "lib" && !localBound[leaf] {
							sites = append(sites, libSelectSite{sel: n, prefix: "lib." + mod, leaf: leaf})
							return
						}
					}
				}
			}
			collect(n.Target, localBound, withDepth)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					collect(seg.Dynamic, localBound, withDepth)
				}
			}
			if n.Default != nil {
				collect(n.Default, localBound, withDepth)
			}
		case *nixparse.LambdaExpr:
			nextBound := cloneStringSet(localBound)
			if n.Param != "" && n.Param != "_" {
				nextBound[n.Param] = true
				shadowedInCallback[n.Param] = true
			}
			for _, fm := range n.Formals {
				if fm.Name != "" && fm.Name != "_" {
					nextBound[fm.Name] = true
					shadowedInCallback[fm.Name] = true
				}
			}
			for _, fm := range n.Formals {
				if fm.Default != nil {
					collect(fm.Default, nextBound, withDepth)
				}
			}
			collect(n.Body, nextBound, withDepth)
		case *nixparse.LetExpr:
			nextBound := cloneStringSet(localBound)
			addBindingNames(n.Bindings, nextBound)
			addBindingNames(n.Bindings, shadowedInCallback)
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					collect(child, nextBound, withDepth)
				})
			}
			collect(n.Body, nextBound, withDepth)
		case *nixparse.AttrSetExpr:
			nextBound := localBound
			if n.Rec || n.Legacy {
				nextBound = cloneStringSet(localBound)
				addBindingNames(n.Bindings, nextBound)
				addBindingNames(n.Bindings, shadowedInCallback)
			}
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					collect(child, nextBound, withDepth)
				})
			}
		case *nixparse.WithExpr:
			collect(n.Namespace, localBound, withDepth)
			collect(n.Body, localBound, withDepth+1)
		default:
			walkDirectChildren(e, func(child nixparse.Expr) {
				collect(child, localBound, withDepth)
			})
		}
	}

	collect(loop.callback, map[string]bool{}, 0)
	if len(sites) < 2 {
		return nil, nil, false
	}

	// Detect leaf-name collisions across distinct prefixes (e.g. lib.foo vs lib.strings.foo).
	leafToPrefix := make(map[string]string)
	collidingLeaves := make(map[string]bool)
	for _, s := range sites {
		if prev, ok := leafToPrefix[s.leaf]; ok && prev != s.prefix {
			collidingLeaves[s.leaf] = true
		} else {
			leafToPrefix[s.leaf] = s.prefix
		}
	}

	// Compute all spans being considered so we can check free variable capture in loop.app.
	skipSpans := make(map[nixparse.Span]bool, len(sites))
	for _, s := range sites {
		skipSpans[s.sel.Span] = true
	}
	loopFreeOutside := freeVarsExcluding(loop.app, skipSpans)

	// Filter sites for strict capture avoidance:
	// - leaf must NOT collide across prefixes
	// - leaf must NOT be shadowed anywhere inside the callback
	// - leaf must NOT be shadowed in any enclosing `let` (or enclosing binding)
	// - leaf must NOT appear free anywhere in loop.app outside the rewritten selects
	var eligible []libSelectSite
	for _, s := range sites {
		if collidingLeaves[s.leaf] {
			continue
		}
		if shadowedInCallback[s.leaf] {
			continue
		}
		if enclosingLetBound[s.leaf] || enclosingBound[s.leaf] {
			continue
		}
		if loopFreeOutside[s.leaf] {
			continue
		}
		eligible = append(eligible, s)
	}
	if len(eligible) < 2 {
		return nil, nil, false
	}

	// Re-verify capture with ONLY the actually-eligible spans skipped (in case a rejected site
	// referenced another leaf name or vice versa).
	finalSkip := make(map[nixparse.Span]bool, len(eligible))
	for _, s := range eligible {
		finalSkip[s.sel.Span] = true
	}
	finalFreeOutside := freeVarsExcluding(loop.app, finalSkip)
	var finalSites []libSelectSite
	for _, s := range eligible {
		if finalFreeOutside[s.leaf] {
			continue
		}
		finalSites = append(finalSites, s)
	}
	if len(finalSites) < 2 {
		return nil, nil, false
	}

	// Group hoisted names by prefix (`lib`, `lib.strings`, ...).
	byPrefix := make(map[string]map[string]bool)
	for _, s := range finalSites {
		if byPrefix[s.prefix] == nil {
			byPrefix[s.prefix] = make(map[string]bool)
		}
		byPrefix[s.prefix][s.leaf] = true
	}
	prefixes := make([]string, 0, len(byPrefix))
	for p := range byPrefix {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)

	var bindingLines []string
	var hoistedList []string
	hoistedLeafSet := make(map[string]bool)
	for _, p := range prefixes {
		leaves := make([]string, 0, len(byPrefix[p]))
		for l := range byPrefix[p] {
			leaves = append(leaves, l)
			hoistedLeafSet[l] = true
		}
		sort.Strings(leaves)
		bindingLines = append(bindingLines, fmt.Sprintf("inherit (%s) %s;", p, strings.Join(leaves, " ")))
		for _, l := range leaves {
			hoistedList = append(hoistedList, p+"."+l)
		}
	}

	// Decide whether we can cleanly merge into an immediately enclosing LetExpr.
	pi := parents[loop.app]
	var mergeLet *nixparse.LetExpr
	if pi.enclosingLet != nil && canMergeIntoLet(pi.enclosingLet, hoistedLeafSet, finalSkip) {
		mergeLet = pi.enclosingLet
	}

	// Build inner edits rewriting each `lib.<fn>` / `lib.<mod>.<fn>` to `<fn>`.
	innerEdits := make([]textEdit, 0, len(finalSites))
	for _, s := range finalSites {
		innerEdits = append(innerEdits, replacementEditForIdent(f, s.sel, s.leaf, parents))
	}

	edits := buildWrapLetEdits(f, loop.app, mergeLet, pi, bindingLines, innerEdits)
	nextSrc, ok := applyEdits(f.Src, edits)
	if !ok {
		return nil, nil, false
	}
	pos := f.Lines.LineCol(loop.app.Span.Start)
	return nextSrc, &Change{
		RuleID:      "PERF112",
		Kind:        TransformHoistLib,
		Line:        pos.Line,
		Col:         pos.Col,
		Description: fmt.Sprintf("Hoisted %d repeated `lib.*` lookup(s) (%s) out of `%s` callback.", len(finalSites), strings.Join(hoistedList, ", "), loop.fnName),
		Hoisted:     hoistedList,
	}, true
}

func lambdaBindsName(lam *nixparse.LambdaExpr, depth int, name string) bool {
	cur := lam
	for i := 0; i < depth && cur != nil; i++ {
		if cur.Param == name {
			return true
		}
		for _, fm := range cur.Formals {
			if fm.Name == name {
				return true
			}
		}
		next, ok := nixparse.UnwrapParen(cur.Body).(*nixparse.LambdaExpr)
		if !ok {
			break
		}
		cur = next
	}
	return false
}

// canMergeIntoLet verifies that adding newNames into letExpr's bindings cannot collide
// with existing bindings or capture any free reference in letExpr's bindings or body.
func canMergeIntoLet(letExpr *nixparse.LetExpr, newNames map[string]bool, skipSpans map[nixparse.Span]bool) bool {
	existing := make(map[string]bool)
	addBindingNames(letExpr.Bindings, existing)
	for name := range newNames {
		if existing[name] {
			return false
		}
	}
	// Check free vars of the entire letExpr (outside skipSpans) so we never capture
	// a free identifier in a sibling binding or elsewhere in the body (including inside `with`).
	freeInLet := freeVarsExcluding(letExpr, skipSpans)
	for name := range newNames {
		if freeInLet[name] {
			return false
		}
	}
	return true
}

// =============================================================================
// Transform 2: Loop-Invariant Expensive Expression Hoisting (PERF228)
// =============================================================================

type activeLoopFrame struct {
	loop      loopCallInfo
	bound     map[string]bool // callback params + inner bindings accumulated down to current node
	withDepth int             // number of `with` blocks entered inside this loop
}

// expensiveCallArity returns expected argument count for loop-invariant expensive calls.
func expensiveCallArity(fnName string) (int, bool) {
	sh := shortFnName(fnName)
	var arity int
	switch sh {
	case "splitString", "split", "sort", "filterAttrs", "mapAttrs":
		arity = 2
	case "unique", "flatten", "fromJSON", "fromTOML", "listToAttrs":
		arity = 1
	default:
		return 0, false
	}
	// Accept canonical builtins./lib. prefix or unambiguous bare names.
	if strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") {
		return arity, true
	}
	switch sh {
	case "splitString", "filterAttrs", "mapAttrs", "listToAttrs", "fromJSON", "fromTOML", "unique", "flatten", "sort", "split":
		return arity, true
	}
	return 0, false
}

func isTrivialEmptyArg(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.ListExpr:
		return len(n.Elems) == 0
	case *nixparse.AttrSetExpr:
		return len(n.Bindings) == 0
	case *nixparse.StringExpr:
		if s, ok := n.StaticString(); ok && s == "" {
			return true
		}
	}
	return false
}

func applyOneHoistInvariant(f *nixparse.File) ([]byte, *Change, bool) {
	parents := buildParentMap(f.Root)

	type invCandidate struct {
		targetLoop loopCallInfo
		call       *nixparse.AppExpr
		fnName     string
		canonKey   string
	}

	var candidates []invCandidate

	var walk func(e nixparse.Expr, frames []*activeLoopFrame)
	walk = func(e nixparse.Expr, frames []*activeLoopFrame) {
		if e == nil {
			return
		}
		switch n := e.(type) {
		case *nixparse.AppExpr:
			if isOuterApp(n, parents) {
				// First check if this call itself is a loop-invariant expensive call inside an active loop.
				if len(frames) > 0 {
					fn, args := nixparse.FlattenApp(n)
					if fnName, ok := nixparse.StaticCallPath(fn); ok {
						if arity, ok := expensiveCallArity(fnName); ok && len(args) == arity {
							// Skip trivial empty list/attrset/string args (except fromJSON/fromTOML).
							sh := shortFnName(fnName)
							trivial := sh != "fromJSON" && sh != "fromTOML" && isTrivialEmptyArg(args[len(args)-1])
							if !trivial {
								// Check free variables of the ENTIRE call (both fn and all args).
								callFVs := freeVarsExcluding(n, nil)
								// Find the outermost loop frame over which this call is invariant.
								hoistIdx := -1
								for i := len(frames) - 1; i >= 0; i-- {
									fr := frames[i]
									if fr.withDepth > 0 {
										break
									}
									depends := false
									for fv := range callFVs {
										if fr.bound[fv] {
											depends = true
											break
										}
									}
									if depends {
										break
									}
									hoistIdx = i
								}
								if hoistIdx >= 0 {
									candidates = append(candidates, invCandidate{
										targetLoop: frames[hoistIdx].loop,
										call:       n,
										fnName:     fnName,
										canonKey:   exprCanonicalKey(n),
									})
									// Do not descend into an already-hoisted outermost invariant call.
									return
								}
							}
						}
					}
				}

				// Check if this AppExpr is itself a traversal loop call.
				if loop, ok := matchLoopCall(n); ok {
					// Walk non-callback arguments in the current frames.
					fn, args := nixparse.FlattenApp(n)
					walk(fn, frames)
					for _, arg := range args {
						if nixparse.UnwrapParen(arg) == loop.callback {
							continue
						}
						walk(arg, frames)
					}
					// Push a new loop frame for the callback body.
					fr := &activeLoopFrame{
						loop:  loop,
						bound: make(map[string]bool),
					}
					cur := loop.callback
					var cbBody nixparse.Expr
					for d := 0; d < loop.callbackDepth && cur != nil; d++ {
						if cur.Param != "" && cur.Param != "_" {
							fr.bound[cur.Param] = true
						}
						for _, fm := range cur.Formals {
							if fm.Name != "" && fm.Name != "_" {
								fr.bound[fm.Name] = true
							}
						}
						// Walk formal defaults with current callback params in frame.
						nextFrames := append(append([]*activeLoopFrame(nil), frames...), fr)
						for _, fm := range cur.Formals {
							if fm.Default != nil {
								walk(fm.Default, nextFrames)
							}
						}
						cbBody = cur.Body
						nextLam, ok := nixparse.UnwrapParen(cur.Body).(*nixparse.LambdaExpr)
						if !ok {
							break
						}
						cur = nextLam
					}
					nextFrames := append(append([]*activeLoopFrame(nil), frames...), fr)
					walk(cbBody, nextFrames)
					return
				}
			}
			walk(n.Fn, frames)
			walk(n.Arg, frames)
			return

		case *nixparse.LetExpr:
			nextFrames := cloneFramesWithBindings(frames, n.Bindings)
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					walk(child, nextFrames)
				})
			}
			walk(n.Body, nextFrames)
			return

		case *nixparse.AttrSetExpr:
			nextFrames := frames
			if n.Rec || n.Legacy {
				nextFrames = cloneFramesWithBindings(frames, n.Bindings)
			}
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					walk(child, nextFrames)
				})
			}
			return

		case *nixparse.LambdaExpr:
			nextFrames := cloneFramesWithLambda(frames, n)
			for _, fm := range n.Formals {
				if fm.Default != nil {
					walk(fm.Default, nextFrames)
				}
			}
			walk(n.Body, nextFrames)
			return

		case *nixparse.WithExpr:
			walk(n.Namespace, frames)
			nextFrames := cloneFramesWithWith(frames)
			walk(n.Body, nextFrames)
			return
		}

		walkDirectChildren(e, func(child nixparse.Expr) {
			walk(child, frames)
		})
	}

	walk(f.Root, nil)
	if len(candidates) == 0 {
		return nil, nil, false
	}

	// Pick the first target loop and group all invariant calls targeting that same loop.
	targetLoop := candidates[0].targetLoop
	var group []invCandidate
	for _, c := range candidates {
		if c.targetLoop.app == targetLoop.app {
			group = append(group, c)
		}
	}

	// Deduplicate identical invariant expressions within this loop into one shared binding.
	pi := parents[targetLoop.app]
	avoidLoop := collectAllIdents(targetLoop.app)
	var avoidLet map[string]bool
	var mergeLet *nixparse.LetExpr
	if pi.enclosingLet != nil {
		avoidLet = collectAllIdents(pi.enclosingLet)
	}

	keyToVar := make(map[string]string)
	var bindingLines []string
	var hoistedDescs []string
	newNames := make(map[string]bool)
	usedFresh := make(map[string]bool)
	var innerEdits []textEdit
	skipSpans := make(map[nixparse.Span]bool)

	for _, c := range group {
		varName, exists := keyToVar[c.canonKey]
		if !exists {
			varName = chooseFreshName("__hoisted", avoidLoop, avoidLet, usedFresh)
			usedFresh[varName] = true
			newNames[varName] = true
			keyToVar[c.canonKey] = varName
			exprSrc := strings.TrimSpace(f.Slice(c.call.Span))
			bindingLines = append(bindingLines, fmt.Sprintf("%s = %s;", varName, exprSrc))
			hoistedDescs = append(hoistedDescs, fmt.Sprintf("%s = %s", varName, c.fnName))
		}
		skipSpans[c.call.Span] = true
		innerEdits = append(innerEdits, replacementEditForIdent(f, c.call, varName, parents))
	}

	if pi.enclosingLet != nil && canMergeIntoLet(pi.enclosingLet, newNames, skipSpans) {
		mergeLet = pi.enclosingLet
	}

	edits := buildWrapLetEdits(f, targetLoop.app, mergeLet, pi, bindingLines, innerEdits)
	nextSrc, ok := applyEdits(f.Src, edits)
	if !ok {
		return nil, nil, false
	}
	pos := f.Lines.LineCol(targetLoop.app.Span.Start)
	return nextSrc, &Change{
		RuleID:      "PERF228",
		Kind:        TransformHoistInvariant,
		Line:        pos.Line,
		Col:         pos.Col,
		Description: fmt.Sprintf("Hoisted %d loop-invariant call(s) out of `%s` callback (%s).", len(group), targetLoop.fnName, strings.Join(hoistedDescs, ", ")),
		Hoisted:     hoistedDescs,
	}, true
}

func cloneFramesWithBindings(frames []*activeLoopFrame, bindings []nixparse.Binding) []*activeLoopFrame {
	if len(frames) == 0 {
		return frames
	}
	out := make([]*activeLoopFrame, len(frames))
	for i, fr := range frames {
		nb := cloneStringSet(fr.bound)
		addBindingNames(bindings, nb)
		out[i] = &activeLoopFrame{loop: fr.loop, bound: nb, withDepth: fr.withDepth}
	}
	return out
}

func cloneFramesWithLambda(frames []*activeLoopFrame, lam *nixparse.LambdaExpr) []*activeLoopFrame {
	if len(frames) == 0 {
		return frames
	}
	out := make([]*activeLoopFrame, len(frames))
	for i, fr := range frames {
		nb := cloneStringSet(fr.bound)
		if lam.Param != "" && lam.Param != "_" {
			nb[lam.Param] = true
		}
		for _, fm := range lam.Formals {
			if fm.Name != "" && fm.Name != "_" {
				nb[fm.Name] = true
			}
		}
		out[i] = &activeLoopFrame{loop: fr.loop, bound: nb, withDepth: fr.withDepth}
	}
	return out
}

func cloneFramesWithWith(frames []*activeLoopFrame) []*activeLoopFrame {
	if len(frames) == 0 {
		return frames
	}
	out := make([]*activeLoopFrame, len(frames))
	for i, fr := range frames {
		out[i] = &activeLoopFrame{loop: fr.loop, bound: fr.bound, withDepth: fr.withDepth + 1}
	}
	return out
}

// =============================================================================
// Transform 3: Intra-File Duplicate Parse Consolidation (PERF229)
// =============================================================================

func isParseCallName(fnName string) bool {
	sh := shortFnName(fnName)
	switch sh {
	case "fromJSON", "fromTOML", "importJSON", "importTOML":
		return strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") ||
			fnName == "fromJSON" || fnName == "fromTOML" || fnName == "importJSON" || fnName == "importTOML"
	default:
		return false
	}
}

type parseCallSite struct {
	app       *nixparse.AppExpr
	fnName    string
	canonKey  string
	freeVars  map[string]bool
	withDepth int
}

func applyOneConsolidateParse(f *nixparse.File) ([]byte, *Change, bool) {
	parents := buildParentMap(f.Root)

	// Walk scopes bottom-up (innermost AttrSetExpr / LetExpr first) so we hoist to the tightest valid scope.
	var scopes []nixparse.Expr
	var collectScopes func(e nixparse.Expr)
	collectScopes = func(e nixparse.Expr) {
		if e == nil {
			return
		}
		walkDirectChildren(e, collectScopes)
		switch n := e.(type) {
		case *nixparse.AttrSetExpr:
			if !n.Legacy {
				scopes = append(scopes, n)
			}
		case *nixparse.LetExpr:
			scopes = append(scopes, n)
		}
	}
	collectScopes(f.Root)

	for _, scope := range scopes {
		if src, ch, ok := tryConsolidateParseInScope(f, scope, parents); ok {
			return src, ch, true
		}
	}
	return nil, nil, false
}

func tryConsolidateParseInScope(f *nixparse.File, scope nixparse.Expr, parents map[nixparse.Expr]parentInfo) ([]byte, *Change, bool) {
	// Collect parse calls inside `scope` whose free vars are NOT shadowed by any inner
	// binding between `scope` and the call site, and NOT inside an inner `with`.
	var sites []parseCallSite
	recSelfBound := make(map[string]bool)

	var scan func(e nixparse.Expr, innerBound map[string]bool, withDepth int)
	scan = func(e nixparse.Expr, innerBound map[string]bool, withDepth int) {
		if e == nil {
			return
		}
		switch n := e.(type) {
		case *nixparse.AppExpr:
			if isOuterApp(n, parents) {
				fn, args := nixparse.FlattenApp(n)
				if fnName, ok := nixparse.StaticCallPath(fn); ok && len(args) == 1 && isParseCallName(fnName) {
					if withDepth == 0 {
						fvs := freeVarsExcluding(n, nil)
						shadowed := false
						for fv := range fvs {
							if innerBound[fv] || recSelfBound[fv] {
								shadowed = true
								break
							}
						}
						if !shadowed {
							sites = append(sites, parseCallSite{
								app:       n,
								fnName:    fnName,
								canonKey:  exprCanonicalKey(n),
								freeVars:  fvs,
								withDepth: withDepth,
							})
							return
						}
					}
				}
			}
			scan(n.Fn, innerBound, withDepth)
			scan(n.Arg, innerBound, withDepth)
			return

		case *nixparse.LambdaExpr:
			nextBound := cloneStringSet(innerBound)
			if n.Param != "" && n.Param != "_" {
				nextBound[n.Param] = true
			}
			for _, fm := range n.Formals {
				if fm.Name != "" && fm.Name != "_" {
					nextBound[fm.Name] = true
				}
			}
			for _, fm := range n.Formals {
				if fm.Default != nil {
					scan(fm.Default, nextBound, withDepth)
				}
			}
			scan(n.Body, nextBound, withDepth)
			return

		case *nixparse.LetExpr:
			nextBound := cloneStringSet(innerBound)
			addBindingNames(n.Bindings, nextBound)
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					scan(child, nextBound, withDepth)
				})
			}
			scan(n.Body, nextBound, withDepth)
			return

		case *nixparse.AttrSetExpr:
			nextBound := innerBound
			if n.Rec || n.Legacy {
				nextBound = cloneStringSet(innerBound)
				addBindingNames(n.Bindings, nextBound)
			}
			for _, b := range n.Bindings {
				walkBindingExprs(b, func(child nixparse.Expr) {
					scan(child, nextBound, withDepth)
				})
			}
			return

		case *nixparse.WithExpr:
			scan(n.Namespace, innerBound, withDepth)
			scan(n.Body, innerBound, withDepth+1)
			return
		}
		walkDirectChildren(e, func(child nixparse.Expr) {
			scan(child, innerBound, withDepth)
		})
	}

	switch sc := scope.(type) {
	case *nixparse.AttrSetExpr:
		if sc.Rec {
			// A `rec` attrset's own bindings are NOT in scope outside the `rec` attrset!
			addBindingNames(sc.Bindings, recSelfBound)
		}
		for _, b := range sc.Bindings {
			walkBindingExprs(b, func(child nixparse.Expr) {
				scan(child, map[string]bool{}, 0)
			})
		}
	case *nixparse.LetExpr:
		// Inside a LetExpr, bindings of the LetExpr itself ARE in scope for the new binding we add to it!
		for _, b := range sc.Bindings {
			walkBindingExprs(b, func(child nixparse.Expr) {
				scan(child, map[string]bool{}, 0)
			})
		}
		scan(sc.Body, map[string]bool{}, 0)
	}

	if len(sites) < 2 {
		return nil, nil, false
	}

	// Group identical parse calls by canonical key, preserving source order.
	var keyOrder []string
	grouped := make(map[string][]parseCallSite)
	for _, s := range sites {
		if _, ok := grouped[s.canonKey]; !ok {
			keyOrder = append(keyOrder, s.canonKey)
		}
		grouped[s.canonKey] = append(grouped[s.canonKey], s)
	}

	var dupKeys []string
	for _, k := range keyOrder {
		if len(grouped[k]) >= 2 {
			dupKeys = append(dupKeys, k)
		}
	}
	if len(dupKeys) == 0 {
		return nil, nil, false
	}

	// Determine whether we insert into an existing LetExpr (either `scope` itself or `pi.enclosingLet`).
	pi := parents[scope]
	var mergeLet *nixparse.LetExpr
	var avoidSets []map[string]bool
	avoidSets = append(avoidSets, collectAllIdents(scope))

	if le, isLet := scope.(*nixparse.LetExpr); isLet {
		mergeLet = le
	} else if pi.enclosingLet != nil {
		avoidSets = append(avoidSets, collectAllIdents(pi.enclosingLet))
	}

	usedFresh := make(map[string]bool)
	newNames := make(map[string]bool)
	skipSpans := make(map[nixparse.Span]bool)
	var bindingLines []string
	var hoistedDescs []string
	var innerEdits []textEdit
	totalSites := 0

	for _, k := range dupKeys {
		group := grouped[k]
		varName := chooseFreshName("parsedData", append(avoidSets, usedFresh)...)
		usedFresh[varName] = true
		newNames[varName] = true
		exprSrc := strings.TrimSpace(f.Slice(group[0].app.Span))
		bindingLines = append(bindingLines, fmt.Sprintf("%s = %s;", varName, exprSrc))
		hoistedDescs = append(hoistedDescs, fmt.Sprintf("%s = %s (%d sites)", varName, group[0].fnName, len(group)))
		totalSites += len(group)
		for _, s := range group {
			skipSpans[s.app.Span] = true
			innerEdits = append(innerEdits, replacementEditForIdent(f, s.app, varName, parents))
		}
	}

	if mergeLet == nil && pi.enclosingLet != nil && canMergeIntoLet(pi.enclosingLet, newNames, skipSpans) {
		mergeLet = pi.enclosingLet
	}
	if mergeLet != nil && !canMergeIntoLet(mergeLet, newNames, skipSpans) {
		return nil, nil, false
	}

	edits := buildWrapLetEdits(f, scope, mergeLet, pi, bindingLines, innerEdits)
	nextSrc, ok := applyEdits(f.Src, edits)
	if !ok {
		return nil, nil, false
	}
	pos := f.Lines.LineCol(scope.GetSpan().Start)
	return nextSrc, &Change{
		RuleID:      "PERF229",
		Kind:        TransformConsolidateParse,
		Line:        pos.Line,
		Col:         pos.Col,
		Description: fmt.Sprintf("Consolidated %d repeated parse call(s) into %d shared binding(s) (%s).", totalSites, len(dupKeys), strings.Join(hoistedDescs, ", ")),
		Hoisted:     hoistedDescs,
	}, true
}

// =============================================================================
// AST Helpers: Direct Children & Structural Canonical Key
// =============================================================================

func walkDirectChildren(e nixparse.Expr, fn func(nixparse.Expr)) {
	switch n := e.(type) {
	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				fn(p.Expr)
			}
		}
	case *nixparse.PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				fn(p.Expr)
			}
		}
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			fn(el)
		}
	case *nixparse.AttrSetExpr:
		for _, b := range n.Bindings {
			walkBindingExprs(b, fn)
		}
	case *nixparse.LetExpr:
		for _, b := range n.Bindings {
			walkBindingExprs(b, fn)
		}
		fn(n.Body)
	case *nixparse.IfExpr:
		fn(n.Cond)
		fn(n.Then)
		fn(n.Else)
	case *nixparse.WithExpr:
		fn(n.Namespace)
		fn(n.Body)
	case *nixparse.AssertExpr:
		fn(n.Cond)
		fn(n.Body)
	case *nixparse.LambdaExpr:
		for _, fm := range n.Formals {
			if fm.Default != nil {
				fn(fm.Default)
			}
		}
		fn(n.Body)
	case *nixparse.AppExpr:
		fn(n.Fn)
		fn(n.Arg)
	case *nixparse.SelectExpr:
		fn(n.Target)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				fn(seg.Dynamic)
			}
		}
		if n.Default != nil {
			fn(n.Default)
		}
	case *nixparse.HasAttrExpr:
		fn(n.Target)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				fn(seg.Dynamic)
			}
		}
	case *nixparse.UnaryExpr:
		fn(n.Expr)
	case *nixparse.BinaryExpr:
		fn(n.Left)
		fn(n.Right)
	case *nixparse.ParenExpr:
		fn(n.Expr)
	}
}

func walkBindingExprs(b nixparse.Binding, fn func(nixparse.Expr)) {
	switch nb := b.(type) {
	case *nixparse.AttrBinding:
		for _, seg := range nb.Path {
			if seg.IsDynamic {
				fn(seg.Dynamic)
			}
		}
		fn(nb.Value)
	case *nixparse.InheritBinding:
		if nb.From != nil {
			fn(nb.From)
		}
		for _, seg := range nb.Attrs {
			if seg.IsDynamic {
				fn(seg.Dynamic)
			}
		}
	}
}

// exprCanonicalKey produces a whitespace- and paren-independent structural key for e.
func exprCanonicalKey(e nixparse.Expr) string {
	var b strings.Builder
	writeCanon(&b, e)
	return b.String()
}

func writeCanon(b *strings.Builder, e nixparse.Expr) {
	if e == nil {
		b.WriteString("<nil>")
		return
	}
	e = nixparse.UnwrapParen(e)
	switch n := e.(type) {
	case *nixparse.Ident:
		b.WriteString("id:")
		b.WriteString(n.Name)
	case *nixparse.IntLit:
		b.WriteString("int:")
		b.WriteString(n.Raw)
	case *nixparse.FloatLit:
		b.WriteString("flt:")
		b.WriteString(n.Raw)
	case *nixparse.SearchPath:
		b.WriteString("sp:")
		b.WriteString(n.Raw)
	case *nixparse.URIExpr:
		b.WriteString("uri:")
		b.WriteString(n.Raw)
	case *nixparse.StringExpr:
		b.WriteString("str(")
		for _, p := range n.Parts {
			if p.IsExpr {
				b.WriteString("${")
				writeCanon(b, p.Expr)
				b.WriteByte('}')
			} else {
				fmt.Fprintf(b, "%q", p.Text)
			}
		}
		b.WriteByte(')')
	case *nixparse.PathExpr:
		b.WriteString("path(")
		for _, p := range n.Parts {
			if p.IsExpr {
				b.WriteString("${")
				writeCanon(b, p.Expr)
				b.WriteByte('}')
			} else {
				b.WriteString(p.Text)
			}
		}
		b.WriteByte(')')
	case *nixparse.ListExpr:
		b.WriteByte('[')
		for i, el := range n.Elems {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanon(b, el)
		}
		b.WriteByte(']')
	case *nixparse.SelectExpr:
		b.WriteString("sel(")
		writeCanon(b, n.Target)
		for _, seg := range n.Path {
			b.WriteByte('.')
			if seg.IsDynamic {
				b.WriteString("${")
				writeCanon(b, seg.Dynamic)
				b.WriteByte('}')
			} else {
				b.WriteString(seg.Static)
			}
		}
		if n.Default != nil {
			b.WriteString(" or ")
			writeCanon(b, n.Default)
		}
		b.WriteByte(')')
	case *nixparse.HasAttrExpr:
		b.WriteString("has(")
		writeCanon(b, n.Target)
		for _, seg := range n.Path {
			b.WriteByte('.')
			if seg.IsDynamic {
				b.WriteString("${")
				writeCanon(b, seg.Dynamic)
				b.WriteByte('}')
			} else {
				b.WriteString(seg.Static)
			}
		}
		b.WriteByte(')')
	case *nixparse.AppExpr:
		b.WriteString("app(")
		writeCanon(b, n.Fn)
		b.WriteByte(' ')
		writeCanon(b, n.Arg)
		b.WriteByte(')')
	case *nixparse.UnaryExpr:
		fmt.Fprintf(b, "un(%d,", n.Op)
		writeCanon(b, n.Expr)
		b.WriteByte(')')
	case *nixparse.BinaryExpr:
		fmt.Fprintf(b, "bin(%d,", n.Op)
		writeCanon(b, n.Left)
		b.WriteByte(',')
		writeCanon(b, n.Right)
		b.WriteByte(')')
	case *nixparse.IfExpr:
		b.WriteString("if(")
		writeCanon(b, n.Cond)
		b.WriteByte(',')
		writeCanon(b, n.Then)
		b.WriteByte(',')
		writeCanon(b, n.Else)
		b.WriteByte(')')
	case *nixparse.LambdaExpr:
		b.WriteString("lam(")
		b.WriteString(n.Param)
		for _, fm := range n.Formals {
			b.WriteByte(',')
			b.WriteString(fm.Name)
			if fm.Default != nil {
				b.WriteByte('?')
				writeCanon(b, fm.Default)
			}
		}
		b.WriteByte(':')
		writeCanon(b, n.Body)
		b.WriteByte(')')
	case *nixparse.LetExpr:
		b.WriteString("let(")
		writeCanonBindings(b, n.Bindings)
		b.WriteString(" in ")
		writeCanon(b, n.Body)
		b.WriteByte(')')
	case *nixparse.AttrSetExpr:
		if n.Rec {
			b.WriteString("rec{")
		} else {
			b.WriteByte('{')
		}
		writeCanonBindings(b, n.Bindings)
		b.WriteByte('}')
	case *nixparse.WithExpr:
		b.WriteString("with(")
		writeCanon(b, n.Namespace)
		b.WriteByte(';')
		writeCanon(b, n.Body)
		b.WriteByte(')')
	case *nixparse.AssertExpr:
		b.WriteString("assert(")
		writeCanon(b, n.Cond)
		b.WriteByte(';')
		writeCanon(b, n.Body)
		b.WriteByte(')')
	}
}

func writeCanonBindings(b *strings.Builder, bindings []nixparse.Binding) {
	for i, bd := range bindings {
		if i > 0 {
			b.WriteByte(';')
		}
		switch nb := bd.(type) {
		case *nixparse.AttrBinding:
			for j, seg := range nb.Path {
				if j > 0 {
					b.WriteByte('.')
				}
				if seg.IsDynamic {
					b.WriteString("${")
					writeCanon(b, seg.Dynamic)
					b.WriteByte('}')
				} else {
					b.WriteString(seg.Static)
				}
			}
			b.WriteByte('=')
			writeCanon(b, nb.Value)
		case *nixparse.InheritBinding:
			b.WriteString("inherit")
			if nb.From != nil {
				b.WriteByte('(')
				writeCanon(b, nb.From)
				b.WriteByte(')')
			}
			for _, seg := range nb.Attrs {
				b.WriteByte(' ')
				if seg.IsDynamic {
					b.WriteString("${")
					writeCanon(b, seg.Dynamic)
					b.WriteByte('}')
				} else {
					b.WriteString(seg.Static)
				}
			}
		}
	}
}
