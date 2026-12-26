package absint

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

const (
	// maxRecUnfold bounds abstract unfolding of recursive calls for guaranteed termination.
	maxRecUnfold = 2
	// maxCallDepth bounds non-recursive and mutually recursive call chains.
	maxCallDepth = 20
	// maxEvalStepsPerUnit bounds total AST evaluation steps per analyzed function/root.
	maxEvalStepsPerUnit = 4000
	// maxFileEvalSteps bounds total AST evaluation steps across an entire file.
	maxFileEvalSteps = 60000
)

type findingKey struct {
	file string
	line int
	col  int
	kind string
}

type recCallSite struct {
	args []AbsVal
	span nixparse.Span
}

type recursionTrace struct {
	targetBody nixparse.Expr
	targetName string
	calls      []recCallSite
	forcedArgs map[string]bool
	unfolding  int // 1 or 2
	widenedRet AbsVal
}

type interpreter struct {
	file          *nixparse.File
	normFile      string
	fileDisplay   string
	repoSummaries map[string]*FileSummary
	repoFileKeys  map[string]bool
	findings      []Finding
	seenFindings  map[findingKey]bool
	functions     []FunctionSummary
	seenFunctions map[nixparse.Expr]bool
	activeCalls   map[nixparse.Expr]int
	evalBindings  map[nixparse.Expr]bool
	callDepth     int
	steps         int
	totalSteps    int
	maxSteps      int
	currentFn     string

	// Per-step dynamic tracking (saved/restored across nested loops/recursions).
	stepSeqForced    bool
	stepSeqForcedVar map[string]bool
	stepGrowOp       string
	stepCallChain    []string
	inLoopStep       bool
	recTrace         *recursionTrace

	// External summary propagation tracking (cross-file and KnownLibSummaries).
	fnExtCost    Poly
	fnExtChain   []string
	stepExtCost  Poly
	stepExtChain []string
}

func newInterpreter(f *nixparse.File, repoSummaries map[string]*FileSummary, normFile, fileDisplay string) *interpreter {
	var keys map[string]bool
	if len(repoSummaries) > 0 {
		keys = make(map[string]bool, len(repoSummaries))
		for k := range repoSummaries {
			keys[k] = true
		}
	}
	return &interpreter{
		file:          f,
		normFile:      normFile,
		fileDisplay:   fileDisplay,
		repoSummaries: repoSummaries,
		repoFileKeys:  keys,
		seenFindings:  make(map[findingKey]bool),
		seenFunctions: make(map[nixparse.Expr]bool),
		activeCalls:   make(map[nixparse.Expr]int),
		evalBindings:  make(map[nixparse.Expr]bool),
		maxSteps:      maxEvalStepsPerUnit,
		currentFn:     "<top-level>",
	}
}

// AnalyzeFile runs the symbolic cost, strictness, and NixOS static analyzer on a parsed Nix file.
func AnalyzeFile(f *nixparse.File) *FileCostReport {
	var norm, disp string
	if f != nil && f.Path != "" {
		norm = normalizeFileKey(f.Path)
		disp = displayPathFor(norm, "")
	} else {
		disp = "<expr>"
	}
	rep, _ := analyzeFileInternal(f, nil, norm, disp)
	return rep
}

func analyzeFileInternal(f *nixparse.File, repoSummaries map[string]*FileSummary, normPath, displayPath string) (*FileCostReport, *FileSummary) {
	rep := &FileCostReport{
		File:     "<expr>",
		BigO:     "O(1)",
		Findings: []Finding{},
	}
	if f == nil {
		rep.Polynomial = PolyConst(0).String()
		return rep, nil
	}
	if f.Path != "" {
		rep.File = f.Path
	}
	if displayPath == "" {
		if f.Path != "" {
			displayPath = displayPathFor(normalizeFileKey(f.Path), "")
		} else {
			displayPath = "<expr>"
		}
	}
	rep.ParseErrors = len(f.Errors)
	if f.Root == nil {
		rep.Polynomial = PolyConst(0).String()
		return rep, nil
	}

	interp := newInterpreter(f, repoSummaries, normPath, displayPath)
	rootEnv := NewEnv(nil)

	fileSum := &FileSummary{
		File:        normPath,
		DisplayPath: displayPath,
		Exports:     make(map[string]*FileExport),
	}

	// Phase 1: Evaluate the root expression itself.
	val, cost := interp.eval(f.Root, rootEnv)
	totalCost := cost

	// If the root expression evaluates to a closure (e.g. `{ lib }: ...` or `xs: ...`),
	// invoke it with symbolic arguments so its body and exported functions are analyzed.
	if val.Kind == KindClosure {
		isFormalsFactory := len(val.Formals) > 0 && len(val.Params) == 0
		rootArity := closureArity(val)
		if isFormalsFactory {
			fileSum.IsFactory = true
		}
		interp.steps = 0
		interp.fnExtCost = PolyZero()
		interp.fnExtChain = nil
		resVal, callCost := interp.invokeWithSymbolicArgs(val, "<top-level>", f.Root.GetSpan())
		totalCost = totalCost.Max(callCost)

		if resVal.Kind == KindAttrSet && attrSetHasClosures(resVal, 0) {
			fileSum.IsFactory = true
		} else {
			pos := interp.posOf(f.Root.GetSpan())
			arity := rootArity
			if isFormalsFactory {
				arity = 1
			}
			fileSum.RootFunc = &FunctionSummary{
				Name:           "<top-level>",
				File:           displayPath,
				Line:           pos.Line,
				Col:            pos.Col,
				BigO:           callCost.BigO(),
				Polynomial:     callCost.String(),
				Cost:           callCost,
				Arity:          arity,
				ParamSensitive: callCost.DominantDegree() >= 1,
				CallChain:      buildSummaryChain(displayPath, "<top-level>", interp.fnExtChain),
			}
		}
		val = resVal
	}

	// Phase 2: If the evaluated root is an attrset (like `nixpkgs/lib/lists.nix`),
	// analyze every exported function/closure in its captured lexical environment.
	if val.Kind == KindAttrSet {
		expMap, expCost := interp.analyzeExportAttrSet(val, "", 0)
		fileSum.Exports = expMap
		totalCost = totalCost.Max(expCost)
	}

	// Phase 3: Run NixOS evalModules static checks on NixOS module files.
	for _, nf := range analyzeNixOSModule(f) {
		key := findingKey{file: nf.File, line: nf.Line, col: nf.Col, kind: nf.Kind}
		if !interp.seenFindings[key] {
			interp.seenFindings[key] = true
			interp.findings = append(interp.findings, nf)
		}
	}

	// Sort findings deterministically by position and kind.
	sort.Slice(interp.findings, func(i, j int) bool {
		a, b := interp.findings[i], interp.findings[j]
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.FunctionName < b.FunctionName
	})

	rep.TotalCost = totalCost
	rep.BigO = totalCost.BigO()
	rep.Polynomial = totalCost.String()
	rep.Functions = interp.functions
	rep.Findings = interp.findings
	if rep.Findings == nil {
		rep.Findings = []Finding{}
	}
	return rep, fileSum
}

func (in *interpreter) analyzeExportAttrSet(val AbsVal, prefix string, depth int) (map[string]*FileExport, Poly) {
	if val.Kind != KindAttrSet || len(val.KnownKeys) == 0 || depth > 3 {
		return nil, PolyZero()
	}
	keys := make([]string, 0, len(val.KnownKeys))
	for k := range val.KnownKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	exports := make(map[string]*FileExport)
	maxCost := PolyZero()
	for _, k := range keys {
		v := val.KnownKeys[k]
		fullName := k
		if prefix != "" {
			fullName = prefix + "." + k
		}
		switch v.Kind {
		case KindClosure:
			in.steps = 0
			in.fnExtCost = PolyZero()
			in.fnExtChain = nil
			_, fnCost := in.invokeWithSymbolicArgs(v, fullName, v.DefSpan)
			maxCost = maxCost.Max(fnCost)
			pos := in.posOf(v.DefSpan)
			sum := &FunctionSummary{
				Name:           fullName,
				File:           in.fileDisplay,
				Line:           pos.Line,
				Col:            pos.Col,
				BigO:           fnCost.BigO(),
				Polynomial:     fnCost.String(),
				Cost:           fnCost,
				Arity:          closureArity(v),
				ParamSensitive: fnCost.DominantDegree() >= 1,
				CallChain:      buildSummaryChain(in.fileDisplay, fullName, in.fnExtChain),
			}
			exports[k] = &FileExport{Summary: sum}
		case KindAttrSet:
			if depth < 3 && attrSetHasClosures(v, depth+1) {
				children, subCost := in.analyzeExportAttrSet(v, fullName, depth+1)
				if len(children) > 0 {
					exports[k] = &FileExport{Children: children}
					maxCost = maxCost.Max(subCost)
				}
			}
		}
	}
	return exports, maxCost
}

func attrSetHasClosures(v AbsVal, depth int) bool {
	if v.Kind != KindAttrSet || depth > 3 {
		return false
	}
	for _, fv := range v.KnownKeys {
		if fv.Kind == KindClosure {
			return true
		}
		if fv.Kind == KindAttrSet && attrSetHasClosures(fv, depth+1) {
			return true
		}
	}
	return false
}

func closureArity(cl AbsVal) int {
	if cl.Summary != nil {
		rem := cl.Summary.Arity - len(cl.BoundArgs)
		if rem < 1 {
			return 1
		}
		return rem
	}
	if cl.Builtin != "" {
		rem := builtinArity(cl.Builtin) - len(cl.BoundArgs)
		if rem < 1 {
			return 1
		}
		return rem
	}
	if len(cl.Params) > 0 {
		return len(cl.Params)
	}
	return 1
}

func buildSummaryChain(fileDisplay, fnName string, calleeChain []string) []string {
	site := formatCallSite(fileDisplay, fnName)
	out := []string{site}
	for _, c := range calleeChain {
		if c != "" && c != site && out[len(out)-1] != c {
			out = append(out, c)
		}
	}
	return out
}

func (in *interpreter) invokeWithSymbolicArgs(cl AbsVal, name string, span nixparse.Span) (AbsVal, Poly) {
	if cl.Kind != KindClosure {
		return cl, PolyConst(1)
	}
	if cl.Body != nil && in.seenFunctions[cl.Body] {
		return AbsUnknown(), PolyConst(1)
	}
	if cl.Body != nil {
		in.seenFunctions[cl.Body] = true
	}

	prevFn := in.currentFn
	if name != "" {
		in.currentFn = name
	}
	defer func() { in.currentFn = prevFn }()

	// Build symbolic arguments for the closure's parameters.
	var args []AbsVal
	if cl.Builtin != "" {
		need := builtinArity(cl.Builtin) - len(cl.BoundArgs)
		if need < 1 {
			need = 1
		}
		args = make([]AbsVal, need)
		for i := range args {
			args[i] = AbsUnknown()
		}
	} else if len(cl.Formals) > 0 && len(cl.Params) == 0 {
		// `{ lib, pkgs, ... }:` — pass a symbolic attrset.
		args = []AbsVal{AbsAttrSet(PolyN(1), nil)}
	} else if len(cl.Params) > 0 {
		args = make([]AbsVal, len(cl.Params))
		for i, p := range cl.Params {
			u := AbsUnknown()
			u.Origin = p
			args[i] = u
		}
	} else {
		args = []AbsVal{AbsUnknown()}
	}

	resVal, cost := in.applyClosure(cl, args, span)

	// Unwrap returned eta-reduced closures (e.g. `intersectLists = e: filter (x: elem x e)`
	// returns a curried `filter` builtin closure waiting for `list`!).
	unwrapGuard := 0
	for resVal.Kind == KindClosure && unwrapGuard < 4 {
		unwrapGuard++
		if resVal.Builtin != "" {
			need := builtinArity(resVal.Builtin) - len(resVal.BoundArgs)
			if need <= 0 {
				break
			}
			extra := make([]AbsVal, need)
			for i := range extra {
				extra[i] = AbsUnknown()
			}
			nextVal, nextCost := in.applyClosure(resVal, extra, span)
			cost = cost.Add(nextCost)
			resVal = nextVal
		} else if resVal.Body != nil && !in.seenFunctions[resVal.Body] {
			// If a function returns a nested lambda (e.g. `toposort = before: let recurse = ...; in recurse`),
			// invoke it once with symbolic args.
			nextArgs := make([]AbsVal, maxInt(1, len(resVal.Params)))
			for i := range nextArgs {
				u := AbsUnknown()
				if i < len(resVal.Params) {
					u.Origin = resVal.Params[i]
				}
				nextArgs[i] = u
			}
			in.seenFunctions[resVal.Body] = true
			nextVal, nextCost := in.applyClosure(resVal, nextArgs, span)
			cost = cost.Add(nextCost)
			resVal = nextVal
		} else {
			break
		}
	}

	if name != "" && name != "<top-level>" {
		pos := in.posOf(span)
		in.functions = append(in.functions, FunctionSummary{
			Name:           name,
			File:           in.fileDisplay,
			Line:           pos.Line,
			Col:            pos.Col,
			BigO:           cost.BigO(),
			Polynomial:     cost.String(),
			Cost:           cost,
			Arity:          closureArity(cl),
			ParamSensitive: cost.DominantDegree() >= 1,
			CallChain:      buildSummaryChain(in.fileDisplay, name, in.fnExtChain),
		})
	}
	return resVal, cost
}

func (in *interpreter) posOf(s nixparse.Span) nixparse.Pos {
	if in.file == nil || in.file.Lines == nil {
		return nixparse.Pos{Line: 1, Col: 1}
	}
	return in.file.Lines.LineCol(s.Start)
}

func (in *interpreter) addFinding(span nixparse.Span, fnName, kind string, cost Poly, explanation, suggestion string) {
	in.addFindingWithChain(span, fnName, kind, cost, nil, explanation, suggestion)
}

func (in *interpreter) addFindingWithChain(span nixparse.Span, fnName, kind string, cost Poly, callChain []string, explanation, suggestion string) {
	pos := in.posOf(span)
	file := "<expr>"
	if in.file != nil && in.file.Path != "" {
		file = in.file.Path
	}
	if fnName == "" {
		fnName = in.currentFn
	}
	if fnName == "" {
		fnName = "<top-level>"
	}
	key := findingKey{file: file, line: pos.Line, col: pos.Col, kind: kind}
	if in.seenFindings[key] {
		return
	}
	in.seenFindings[key] = true
	var chainCopy []string
	if len(callChain) > 0 {
		chainCopy = append([]string(nil), callChain...)
	}
	in.findings = append(in.findings, Finding{
		File:         file,
		Line:         pos.Line,
		Col:          pos.Col,
		FunctionName: fnName,
		Kind:         kind,
		BigO:         cost.BigO(),
		Polynomial:   cost.String(),
		CallChain:    chainCopy,
		Explanation:  explanation,
		Suggestion:   suggestion,
	})
}

func (in *interpreter) tick() bool {
	in.steps++
	in.totalSteps++
	return in.steps <= in.maxSteps && in.totalSteps <= maxFileEvalSteps
}

// eval evaluates a Nix AST expression in the abstract domain, returning its
// abstract value and symbolic evaluation cost polynomial.
func (in *interpreter) eval(e nixparse.Expr, env *AbsEnv) (AbsVal, Poly) {
	if e == nil || !in.tick() {
		return AbsUnknown(), PolyConst(1)
	}
	u := nixparse.UnwrapParen(e)
	if u == nil {
		return AbsUnknown(), PolyConst(1)
	}

	switch n := u.(type) {
	case *nixparse.IntLit:
		if v, err := strconv.ParseInt(n.Raw, 10, 64); err == nil {
			return AbsIntConst(v), PolyConst(1)
		}
		return AbsInt(), PolyConst(1)

	case *nixparse.FloatLit:
		return AbsUnknown(), PolyConst(1)

	case *nixparse.SearchPath, *nixparse.URIExpr:
		return AbsString(PolyConst(1)), PolyConst(1)

	case *nixparse.PathExpr:
		cost := PolyConst(1)
		for _, p := range n.Parts {
			if p.IsExpr {
				_, c := in.eval(p.Expr, env)
				cost = cost.Add(c)
			}
		}
		return AbsString(PolyConst(1)), cost

	case *nixparse.StringExpr:
		return in.evalString(n, env)

	case *nixparse.Ident:
		return in.evalIdent(n, env)

	case *nixparse.ListExpr:
		return in.evalList(n, env)

	case *nixparse.AttrSetExpr:
		return in.evalAttrSet(n, env)

	case *nixparse.LetExpr:
		return in.evalLet(n, env)

	case *nixparse.WithExpr:
		return in.evalWith(n, env)

	case *nixparse.IfExpr:
		return in.evalIf(n, env)

	case *nixparse.AssertExpr:
		_, cCond := in.eval(n.Cond, env)
		vBody, cBody := in.eval(n.Body, env)
		return vBody, cCond.Add(cBody)

	case *nixparse.LambdaExpr:
		return in.makeClosure(n, env, "", n.Span), PolyConst(1)

	case *nixparse.UnaryExpr:
		v, c := in.eval(n.Expr, env)
		if n.Op == nixparse.TokNot {
			out := AbsBool()
			out.IsAcc = v.IsAcc
			return out, c.Add(PolyConst(1))
		}
		out := AbsInt()
		if v.Kind == KindInt && v.HasInt {
			out = AbsIntConst(-v.IntVal)
		}
		out.IsAcc = v.IsAcc
		out.AccDepth = v.AccDepth
		return out, c.Add(PolyConst(1))

	case *nixparse.BinaryExpr:
		return in.evalBinary(n, env)

	case *nixparse.SelectExpr:
		return in.evalSelect(n, env)

	case *nixparse.HasAttrExpr:
		_, cTarget := in.eval(n.Target, env)
		cost := cTarget.Add(PolyConst(1))
		for _, seg := range n.Path {
			if seg.IsDynamic {
				_, dc := in.eval(seg.Dynamic, env)
				cost = cost.Add(dc)
			}
		}
		return AbsBool(), cost

	case *nixparse.AppExpr:
		return in.evalApp(n, env)

	default:
		return AbsUnknown(), PolyConst(1)
	}
}

func (in *interpreter) evalString(n *nixparse.StringExpr, env *AbsEnv) (AbsVal, Poly) {
	if _, static := n.StaticString(); static {
		return AbsString(PolyConst(1)), PolyConst(1)
	}
	cost := PolyConst(1)
	totalSize := PolyZero()
	hasAcc := false
	accCopyCost := PolyZero()

	for _, p := range n.Parts {
		if !p.IsExpr {
			if len(p.Text) > 0 {
				totalSize = totalSize.Add(PolyConst(1))
			}
			continue
		}
		pv, pc := in.eval(p.Expr, env)
		cost = cost.Add(pc)
		pSize := PolyConst(1)
		if pv.Kind == KindString && !pv.Size.IsZero() {
			pSize = pv.Size
		}
		totalSize = totalSize.Add(pSize)
		if pv.IsAcc {
			hasAcc = true
			if pv.Kind == KindString || pv.Kind == KindUnknown {
				accCopyCost = accCopyCost.Add(pSize)
				if in.inLoopStep {
					in.stepGrowOp = "${}"
				}
			}
		} else if pv.Kind == KindString && pv.Size.DominantDegree() >= 1 {
			accCopyCost = accCopyCost.Add(pv.Size)
		}
	}
	if totalSize.IsZero() {
		totalSize = PolyConst(1)
	}
	cost = cost.Add(accCopyCost)
	out := AbsString(totalSize)
	out.IsAcc = hasAcc
	if hasAcc {
		out.AccGrowOp = "${}"
	}
	return out, cost
}

func (in *interpreter) evalIdent(n *nixparse.Ident, env *AbsEnv) (AbsVal, Poly) {
	switch n.Name {
	case "true", "false":
		return AbsBool(), PolyConst(1)
	case "null":
		return AbsUnknown(), PolyConst(1)
	}
	if v, ok := env.Lookup(n.Name); ok {
		return v, PolyConst(1)
	}
	// Resolve known global builtins / `with builtins`/`with lib` names as builtin closures.
	if isAlwaysGlobalBuiltin(n.Name) || (env.HasWithStd() && isKnownBuiltin(n.Name)) || isKnownBuiltin(n.Name) {
		return makeBuiltinClosure(n.Name), PolyConst(1)
	}
	if env.HasWithStd() {
		if sum, ok := lookupKnownLibByShortName(n.Name); ok {
			return makeSummaryClosure(sum), PolyConst(1)
		}
	}
	u := AbsUnknown()
	u.Origin = n.Name
	return u, PolyConst(1)
}

func (in *interpreter) evalList(n *nixparse.ListExpr, env *AbsEnv) (AbsVal, Poly) {
	cost := PolyConst(1)
	var elem AbsVal
	hasElem := false
	hasAcc := false
	maxAccDepth := PolyZero()

	for _, el := range n.Elems {
		ev, ec := in.eval(el, env)
		cost = cost.Add(ec)
		if !hasElem {
			elem = ev
			hasElem = true
		} else {
			elem = Join(elem, ev)
		}
		if ev.IsAcc {
			hasAcc = true
		}
		maxAccDepth = maxAccDepth.Max(ev.MaxNestedAccDepth())
	}
	if !hasElem {
		elem = AbsUnknown()
	}
	out := AbsList(PolyConst(int64(len(n.Elems))), &elem)
	if hasAcc {
		out.IsAcc = true
	}
	if !maxAccDepth.IsZero() {
		// Unforced elements inside a list literal carry thunk depth when not forced.
		out.AccDepth = maxAccDepth
	}
	return out, cost
}

func (in *interpreter) evalAttrSet(n *nixparse.AttrSetExpr, env *AbsEnv) (AbsVal, Poly) {
	bindEnv := env
	if n.Rec || n.Legacy {
		bindEnv = NewEnv(env)
	}
	knownKeys := make(map[string]AbsVal, len(n.Bindings))
	cost := PolyConst(1)

	// Pass 1 for rec attrsets: pre-bind closures so mutual/self recursion resolves.
	if n.Rec || n.Legacy {
		for _, b := range n.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				continue
			}
			name := ab.Path[0].Static
			if lam, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.LambdaExpr); ok {
				cl := in.makeClosure(lam, bindEnv, name, ab.Span)
				bindEnv.Bind(name, cl)
				knownKeys[name] = cl
			}
		}
	}

	// Pass 2: evaluate all bindings.
	hasAcc := false
	maxFieldAccDepth := PolyZero()
	for _, b := range n.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					_, dc := in.eval(seg.Dynamic, bindEnv)
					cost = cost.Add(dc)
				}
			}
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				name := nb.Path[0].Static
				if (n.Rec || n.Legacy) && isLambda(nb.Value) {
					// Already pre-bound as closure in Pass 1.
					continue
				}
				var val AbsVal
				var vc Poly
				if lam, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.LambdaExpr); ok {
					val = in.makeClosure(lam, bindEnv, name, nb.Span)
					vc = PolyConst(1)
				} else {
					if in.evalBindings[nb.Value] {
						val, vc = AbsUnknown(), PolyConst(1)
					} else {
						in.evalBindings[nb.Value] = true
						val, vc = in.eval(nb.Value, bindEnv)
						delete(in.evalBindings, nb.Value)
					}
					if val.Kind == KindClosure && val.SelfName == "" {
						val.SelfName = name
						val.DefSpan = nb.Span
					}
				}
				cost = cost.Add(vc)
				knownKeys[name] = val
				if n.Rec || n.Legacy {
					bindEnv.Bind(name, val)
				}
				if val.IsAcc {
					hasAcc = true
				}
				maxFieldAccDepth = maxFieldAccDepth.Max(val.MaxNestedAccDepth())
			} else {
				// Multi-segment or dynamic attr binding: evaluate RHS for cost & nested findings.
				val, vc := in.eval(nb.Value, bindEnv)
				cost = cost.Add(vc)
				if val.IsAcc {
					hasAcc = true
				}
				maxFieldAccDepth = maxFieldAccDepth.Max(val.MaxNestedAccDepth())
			}

		case *nixparse.InheritBinding:
			var fromVal AbsVal
			if nb.From != nil {
				var fc Poly
				fromVal, fc = in.eval(nb.From, bindEnv)
				cost = cost.Add(fc)
			}
			fromPath := ""
			if nb.From != nil {
				if p, ok := nixparse.StaticCallPath(nb.From); ok {
					fromPath = p
				}
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					_, dc := in.eval(seg.Dynamic, bindEnv)
					cost = cost.Add(dc)
					continue
				}
				name := seg.Static
				var val AbsVal
				if nb.From == nil {
					if v, ok := env.Lookup(name); ok {
						val = v
					} else if isKnownBuiltin(name) {
						val = makeBuiltinClosure(name)
					} else {
						val = AbsUnknown()
					}
				} else if fromVal.Kind == KindAttrSet {
					if v, ok := fromVal.KnownKeys[name]; ok {
						val = v
					} else if isStdNamespace(fromPath) && isKnownBuiltin(name) {
						val = makeBuiltinClosure(name)
					} else {
						val = AbsUnknown()
					}
				} else if isStdNamespace(fromPath) && isKnownBuiltin(name) {
					val = makeBuiltinClosure(name)
				} else if isStdNamespace(fromPath) {
					if sum, ok := lookupKnownLibByShortName(name); ok {
						val = makeSummaryClosure(sum)
					} else {
						val = AbsUnknown()
					}
				} else {
					val = AbsUnknown()
				}
				knownKeys[name] = val
				if n.Rec || n.Legacy {
					bindEnv.Bind(name, val)
				}
			}
		}
	}

	out := AbsAttrSet(PolyConst(int64(len(n.Bindings))), knownKeys)
	if hasAcc {
		out.IsAcc = true
	}
	if !maxFieldAccDepth.IsZero() {
		out.AccDepth = maxFieldAccDepth
	}
	return out, cost
}

func (in *interpreter) evalLet(n *nixparse.LetExpr, env *AbsEnv) (AbsVal, Poly) {
	letEnv := NewEnv(env)
	cost := PolyZero()

	// Pass 1: pre-bind all lambda bindings so recursive and forward-referenced helpers resolve.
	for _, b := range n.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		name := ab.Path[0].Static
		if lam, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.LambdaExpr); ok {
			cl := in.makeClosure(lam, letEnv, name, ab.Span)
			letEnv.Bind(name, cl)
		}
	}

	// Pass 2: evaluate non-lambda bindings and inherits in letEnv.
	for _, b := range n.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					_, dc := in.eval(seg.Dynamic, letEnv)
					cost = cost.Add(dc)
				}
			}
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				name := nb.Path[0].Static
				if isLambda(nb.Value) {
					continue
				}
				var val AbsVal
				var vc Poly
				if in.evalBindings[nb.Value] {
					val, vc = AbsUnknown(), PolyConst(1)
				} else {
					in.evalBindings[nb.Value] = true
					val, vc = in.eval(nb.Value, letEnv)
					delete(in.evalBindings, nb.Value)
				}
				if val.Kind == KindClosure && val.SelfName == "" {
					val.SelfName = name
					val.DefSpan = nb.Span
				}
				if val.Origin == "" {
					val.Origin = name
				}
				letEnv.Bind(name, val)
				cost = cost.Add(vc)
			} else {
				_, vc := in.eval(nb.Value, letEnv)
				cost = cost.Add(vc)
			}

		case *nixparse.InheritBinding:
			var fromVal AbsVal
			if nb.From != nil {
				var fc Poly
				fromVal, fc = in.eval(nb.From, letEnv)
				cost = cost.Add(fc)
			}
			fromPath := ""
			if nb.From != nil {
				if p, ok := nixparse.StaticCallPath(nb.From); ok {
					fromPath = p
				}
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					_, dc := in.eval(seg.Dynamic, letEnv)
					cost = cost.Add(dc)
					continue
				}
				name := seg.Static
				var val AbsVal
				if nb.From == nil {
					if v, ok := env.Lookup(name); ok {
						val = v
					} else if isKnownBuiltin(name) {
						val = makeBuiltinClosure(name)
					} else {
						val = AbsUnknown()
					}
				} else if fromVal.Kind == KindAttrSet {
					if v, ok := fromVal.KnownKeys[name]; ok {
						val = v
					} else if isStdNamespace(fromPath) && isKnownBuiltin(name) {
						val = makeBuiltinClosure(name)
					} else {
						val = AbsUnknown()
					}
				} else if isStdNamespace(fromPath) && isKnownBuiltin(name) {
					val = makeBuiltinClosure(name)
				} else if isStdNamespace(fromPath) {
					if sum, ok := lookupKnownLibByShortName(name); ok {
						val = makeSummaryClosure(sum)
					} else {
						val = AbsUnknown()
					}
				} else {
					val = AbsUnknown()
				}
				letEnv.Bind(name, val)
			}
		}
	}

	bodyVal, bodyCost := in.eval(n.Body, letEnv)
	return bodyVal, cost.Add(bodyCost)
}

func (in *interpreter) evalWith(n *nixparse.WithExpr, env *AbsEnv) (AbsVal, Poly) {
	nsVal, nsCost := in.eval(n.Namespace, env)
	isStd := false
	if cp, ok := nixparse.StaticCallPath(n.Namespace); ok && isStdNamespace(cp) {
		isStd = true
	}
	var keys map[string]AbsVal
	if nsVal.Kind == KindAttrSet {
		keys = nsVal.KnownKeys
	}
	childEnv := env.ExtendWith(keys, isStd)
	bodyVal, bodyCost := in.eval(n.Body, childEnv)
	return bodyVal, nsCost.Add(bodyCost)
}

func (in *interpreter) evalIf(n *nixparse.IfExpr, env *AbsEnv) (AbsVal, Poly) {
	// Record identifiers forced by the condition when tracing recursion strictness.
	if in.recTrace != nil {
		collectConditionIdents(n.Cond, in.recTrace.forcedArgs)
	}
	_, condCost := in.eval(n.Cond, env)
	thenVal, thenCost := in.eval(n.Then, env)
	elseVal, elseCost := in.eval(n.Else, env)
	return Join(thenVal, elseVal), condCost.Add(thenCost.Max(elseCost))
}

func (in *interpreter) evalSelect(n *nixparse.SelectExpr, env *AbsEnv) (AbsVal, Poly) {
	// Check if this select directly names a standard builtin / lib function like `builtins.foldl'`,
	// including `builtins.groupBy or (fallback)` where modern Nix provides the O(N) builtin.
	if cp, ok := staticSelectPath(n); ok {
		if bn, ok := resolveBuiltinPath(cp); ok {
			if n.Default == nil || strings.HasPrefix(cp, "builtins.") {
				return makeBuiltinClosure(bn), PolyConst(1)
			}
		}
		if n.Default == nil {
			if sum, ok := resolveKnownLibSummary(cp); ok {
				return makeSummaryClosure(sum), PolyConst(1)
			}
		}
	}

	targetVal, cost := in.eval(n.Target, env)
	cur := targetVal
	for _, seg := range n.Path {
		if seg.IsDynamic {
			_, dc := in.eval(seg.Dynamic, env)
			cost = cost.Add(dc)
			u := AbsUnknown()
			u.IsAcc = cur.IsAcc
			u.AccDepth = cur.AccDepth
			cur = u
			continue
		}
		if cur.Kind == KindAttrSet && cur.KnownKeys != nil {
			if fv, ok := cur.KnownKeys[seg.Static]; ok {
				if cur.IsAcc && !fv.IsAcc {
					fv.IsAcc = true
				}
				cur = fv
				continue
			}
		}
		u := AbsUnknown()
		u.IsAcc = cur.IsAcc
		u.AccDepth = cur.AccDepth
		u.Origin = cur.Origin
		cur = u
	}

	if n.Default != nil {
		defVal, defCost := in.eval(n.Default, env)
		cost = cost.Add(defCost)
		cur = Join(cur, defVal)
	}
	return cur, cost.Add(PolyConst(1))
}

func (in *interpreter) evalBinary(n *nixparse.BinaryExpr, env *AbsEnv) (AbsVal, Poly) {
	lv, lc := in.eval(n.Left, env)
	rv, rc := in.eval(n.Right, env)
	baseCost := lc.Add(rc)

	switch n.Op {
	case nixparse.TokConcat: // ++
		// Nix `a ++ b` copies both lists into a freshly allocated array of length |a| + |b|.
		lSize := listSizeOrOne(lv)
		rSize := listSizeOrOne(rv)
		copyCost := lSize.Add(rSize).Max(PolyConst(1))

		var elem AbsVal
		if lv.Kind == KindList && lv.Elem != nil && rv.Kind == KindList && rv.Elem != nil {
			elem = Join(*lv.Elem, *rv.Elem)
		} else if lv.Kind == KindList && lv.Elem != nil {
			elem = *lv.Elem
		} else if rv.Kind == KindList && rv.Elem != nil {
			elem = *rv.Elem
		} else {
			elem = AbsUnknown()
		}

		out := AbsList(lSize.Add(rSize), &elem)
		if lv.IsAcc || rv.IsAcc {
			out.IsAcc = true
			out.AccGrowOp = "++"
			if in.inLoopStep {
				in.stepGrowOp = "++"
			}
		}
		return out, baseCost.Add(copyCost)

	case nixparse.TokUpdate: // //
		// Nix `a // b` copies the entire attrset `a` and merges `b`: O(|a| + |b|).
		lSize := attrSizeOrOne(lv)
		rSize := attrSizeOrOne(rv)
		copyCost := lSize.Add(rSize).Max(PolyConst(1))

		merged := make(map[string]AbsVal, len(lv.KnownKeys)+len(rv.KnownKeys))
		for k, v := range lv.KnownKeys {
			merged[k] = v
		}
		for k, v := range rv.KnownKeys {
			merged[k] = v
		}

		out := AbsAttrSet(lSize.Add(rSize), merged)
		if lv.IsAcc || rv.IsAcc {
			out.IsAcc = true
			out.AccGrowOp = "//"
			if in.inLoopStep {
				in.stepGrowOp = "//"
			}
		}
		return out, baseCost.Add(copyCost)

	case nixparse.TokPlus: // + (string concat OR int addition)
		if lv.Kind == KindString || rv.Kind == KindString {
			lSize := stringSizeOrOne(lv)
			rSize := stringSizeOrOne(rv)
			copyCost := lSize.Add(rSize).Max(PolyConst(1))
			out := AbsString(lSize.Add(rSize))
			if lv.IsAcc || rv.IsAcc {
				out.IsAcc = true
				out.AccGrowOp = "+"
				if in.inLoopStep {
					in.stepGrowOp = "+"
				}
			}
			return out, baseCost.Add(copyCost)
		}
		out := AbsInt()
		if lv.Kind == KindInt && lv.HasInt && rv.Kind == KindInt && rv.HasInt {
			out = AbsIntConst(lv.IntVal + rv.IntVal)
		}
		if lv.IsAcc || rv.IsAcc {
			out.IsAcc = true
			out.AccDepth = lv.AccDepth.Max(rv.AccDepth).Add(PolyConst(1))
		}
		return out, baseCost.Add(PolyConst(1))

	case nixparse.TokMinus, nixparse.TokStar, nixparse.TokSlash:
		out := AbsInt()
		if lv.Kind == KindInt && lv.HasInt && rv.Kind == KindInt && rv.HasInt {
			switch n.Op {
			case nixparse.TokMinus:
				out = AbsIntConst(lv.IntVal - rv.IntVal)
			case nixparse.TokStar:
				out = AbsIntConst(lv.IntVal * rv.IntVal)
			case nixparse.TokSlash:
				if rv.IntVal != 0 {
					out = AbsIntConst(lv.IntVal / rv.IntVal)
				}
			}
		}
		if lv.IsAcc || rv.IsAcc {
			out.IsAcc = true
			out.AccDepth = lv.AccDepth.Max(rv.AccDepth).Add(PolyConst(1))
		}
		return out, baseCost.Add(PolyConst(1))

	default:
		// Comparisons and logical operators: ==, !=, <, <=, >, >=, &&, ||, ->
		return AbsBool(), baseCost.Add(PolyConst(1))
	}
}

func (in *interpreter) evalApp(n *nixparse.AppExpr, env *AbsEnv) (AbsVal, Poly) {
	fnExpr, argExprs := nixparse.FlattenApp(n)

	// Fast-path for `throw` / `abort`: diverging bottom branch.
	if cp, ok := nixparse.StaticCallPath(fnExpr); ok {
		if cp == "throw" || cp == "abort" || cp == "builtins.throw" || cp == "builtins.abort" {
			cost := PolyConst(1)
			for _, a := range argExprs {
				_, ac := in.eval(a, env)
				cost = cost.Add(ac)
			}
			return absBottom(), cost
		}
	}

	// Fast-path for `builtins.seq` / `seq` / `builtins.deepSeq` / `deepSeq` to preserve AST arg inspection.
	if cp, ok := nixparse.StaticCallPath(fnExpr); ok {
		if bn, isB := resolveBuiltinPath(cp); isB && (bn == "seq" || bn == "deepSeq") && len(argExprs) >= 2 {
			return in.evalSeq(argExprs, env)
		}
		// Inter-procedural cross-file resolution for `import`, `builtins.import`, `callPackage`, `callPackageWith`.
		if len(in.repoSummaries) > 0 {
			if val, cost, handled := in.tryEvalCrossFileImport(cp, argExprs, env, n.Span); handled {
				return val, cost
			}
		}
	}

	// Evaluate the function expression first.
	fnVal, fnCost := in.eval(fnExpr, env)

	// Also check if `fnExpr` names a builtin or KnownLibSummary directly when `fnVal` resolved to Unknown.
	if fnVal.Kind == KindUnknown {
		if cp, ok := nixparse.StaticCallPath(fnExpr); ok {
			if bn, ok := resolveBuiltinPath(cp); ok {
				fnVal = makeBuiltinClosure(bn)
			} else if sum, ok := resolveKnownLibSummary(cp); ok {
				fnVal = makeSummaryClosure(sum)
			}
		}
	}

	// Evaluate all argument expressions.
	argVals := make([]AbsVal, len(argExprs))
	argCost := PolyZero()
	for i, ae := range argExprs {
		av, ac := in.eval(ae, env)
		argVals[i] = av
		argCost = argCost.Add(ac)
	}
	totalPreCost := fnCost.Add(argCost)

	if fnVal.Kind == KindClosure {
		resVal, callCost := in.applyClosure(fnVal, argVals, n.Span)
		return resVal, totalPreCost.Add(callCost)
	}

	// Unknown function called on arguments: O(1) symbolic call cost.
	out := AbsUnknown()
	for _, av := range argVals {
		if av.IsAcc {
			out.IsAcc = true
			out.AccDepth = out.AccDepth.Max(av.AccDepth)
		}
	}
	return out, totalPreCost.Add(PolyConst(1))
}

func (in *interpreter) evalSeq(argExprs []nixparse.Expr, env *AbsEnv) (AbsVal, Poly) {
	// Mark all identifiers inside the forced expression as forced.
	if in.stepSeqForcedVar == nil {
		in.stepSeqForcedVar = make(map[string]bool)
	}
	collectConditionIdents(argExprs[0], in.stepSeqForcedVar)
	if in.recTrace != nil {
		collectConditionIdents(argExprs[0], in.recTrace.forcedArgs)
	}
	in.stepSeqForced = true

	aVal, aCost := in.eval(argExprs[0], env)
	_ = aVal

	// In `let x = acc + 1; in builtins.seq x { sum = x; }`, strip AccDepth from forced var in env!
	forcedEnv := env
	if id, ok := nixparse.UnwrapParen(argExprs[0]).(*nixparse.Ident); ok {
		if v, found := env.Lookup(id.Name); found {
			v.AccDepth = PolyZero()
			v.ThunkDepth = PolyZero()
			forcedEnv = env.Extend(id.Name, v)
		}
	}

	bVal, bCost := in.eval(argExprs[1], forcedEnv)
	bVal.AccDepth = PolyZero()
	bVal.ThunkDepth = PolyZero()
	cost := aCost.Add(bCost).Add(PolyConst(1))

	if len(argExprs) > 2 && bVal.Kind == KindClosure {
		extra := make([]AbsVal, len(argExprs)-2)
		for i, ae := range argExprs[2:] {
			ev, ec := in.eval(ae, forcedEnv)
			extra[i] = ev
			cost = cost.Add(ec)
		}
		rv, rc := in.applyClosure(bVal, extra, argExprs[1].GetSpan())
		return rv, cost.Add(rc)
	}
	return bVal, cost
}

// applyClosure applies an abstract closure (user lambda or builtin) to args.
func (in *interpreter) applyClosure(cl AbsVal, args []AbsVal, callSpan nixparse.Span) (AbsVal, Poly) {
	if cl.Kind != KindClosure || !in.tick() {
		return AbsUnknown(), PolyConst(1)
	}

	// Imported module factory closure (`{ lib, ... }: ...`): unwraps to exported summary/attrset.
	if cl.ModuleFactory != nil {
		resVal := fileSummaryToAbsVal(cl.ModuleFactory, true)
		if len(args) > 1 && resVal.Kind == KindClosure {
			nextVal, nextCost := in.applyClosure(resVal, args[1:], callSpan)
			return nextVal, nextCost
		}
		return resVal, PolyConst(1)
	}

	// Imported cross-file function summary or KnownLibSummaries closure.
	if cl.Summary != nil {
		allArgs := make([]AbsVal, 0, len(cl.BoundArgs)+len(args))
		allArgs = append(allArgs, cl.BoundArgs...)
		allArgs = append(allArgs, args...)
		arity := cl.Summary.Arity
		if arity <= 0 {
			arity = 1
		}
		if len(allArgs) < arity {
			partial := cl
			partial.BoundArgs = allArgs
			return partial, PolyConst(1)
		}
		usedArgs := allArgs[:arity]
		callCost := cl.Summary.Cost
		if callCost.IsZero() {
			callCost = PolyConst(1)
		}
		if cl.Summary.ParamSensitive && allArgsAreSmallConstants(usedArgs) {
			callCost = PolyConst(1)
		}
		if callCost.DominantDegree() >= 1 {
			chain := cl.Summary.CallChain
			if len(chain) == 0 {
				chain = []string{formatCallSite(cl.Summary.File, cl.Summary.Name)}
			}
			in.recordExternalSummaryCall(callCost, chain)
		}
		if len(allArgs) > arity {
			// Over-applied summary call; treat remaining args as O(1).
			return AbsUnknown(), callCost
		}
		return AbsUnknown(), callCost
	}

	// Builtin closure (possibly partially applied).
	if cl.Builtin != "" {
		allArgs := make([]AbsVal, 0, len(cl.BoundArgs)+len(args))
		allArgs = append(allArgs, cl.BoundArgs...)
		allArgs = append(allArgs, args...)
		arity := builtinArity(cl.Builtin)
		if len(allArgs) < arity {
			// Still partially applied: return updated curried builtin closure!
			partial := cl
			partial.BoundArgs = allArgs
			return partial, PolyConst(1)
		}
		resVal, cost := in.evalBuiltin(cl.Builtin, allArgs[:arity], callSpan)
		if len(allArgs) > arity && resVal.Kind == KindClosure {
			nextVal, nextCost := in.applyClosure(resVal, allArgs[arity:], callSpan)
			return nextVal, cost.Add(nextCost)
		}
		return resVal, cost
	}

	if cl.Body == nil {
		return AbsUnknown(), PolyConst(1)
	}

	// Check if we are currently tracing a self-recursive unfolding of this exact closure.
	if in.recTrace != nil && in.recTrace.targetBody == cl.Body {
		// Record the recursive call arguments and stop immediately at the unfolding boundary!
		captured := make([]AbsVal, len(args))
		copy(captured, args)
		in.recTrace.calls = append(in.recTrace.calls, recCallSite{args: captured, span: callSpan})
		if in.recTrace.unfolding >= 2 && in.recTrace.widenedRet.Kind != KindUnknown {
			return in.recTrace.widenedRet, PolyConst(1)
		}
		return AbsUnknown(), PolyConst(1)
	}

	// Handle partial application for multi-param curried user closures.
	if len(cl.Params) > 0 && len(args) < len(cl.Params) {
		boundEnv := NewEnv(cl.Env)
		for i, av := range args {
			boundEnv.Bind(cl.Params[i], av)
		}
		rem := make([]string, len(cl.Params)-len(args))
		copy(rem, cl.Params[len(args):])
		partial := AbsClosure(rem, cl.Body, boundEnv)
		partial.Formals = cl.Formals
		partial.SelfName = cl.SelfName
		partial.DefSpan = cl.DefSpan
		return partial, PolyConst(1)
	}

	// Detect self-recursive user closure and run bounded 2-unfolding widening analysis!
	if cl.SelfName != "" && in.activeCalls[cl.Body] == 0 && bodyCallsSelf(cl.Body, cl.SelfName) {
		return in.analyzeRecursiveCall(cl, args, callSpan)
	}

	// Termination guard: bound recursion unfolding depth and total call depth.
	if in.activeCalls[cl.Body] >= maxRecUnfold || in.callDepth >= maxCallDepth {
		return AbsUnknown(), PolyConst(1)
	}

	// Track multi-hop helper names when evaluating inside a fold/loop step.
	if in.inLoopStep && cl.SelfName != "" {
		in.stepCallChain = append(in.stepCallChain, cl.SelfName)
	}

	in.activeCalls[cl.Body]++
	in.callDepth++
	defer func() {
		in.activeCalls[cl.Body]--
		in.callDepth--
	}()

	callEnv := NewEnv(cl.Env)
	consumed := 0
	if len(cl.Formals) > 0 && len(cl.Params) == 0 {
		// `{ a, b, ... }:` formal pattern.
		var argSet AbsVal
		if len(args) > 0 {
			argSet = args[0]
			consumed = 1
		}
		for _, fname := range cl.Formals {
			if argSet.Kind == KindAttrSet && argSet.KnownKeys != nil {
				if fv, ok := argSet.KnownKeys[fname]; ok {
					callEnv.Bind(fname, fv)
					continue
				}
			}
			u := AbsUnknown()
			u.Origin = fname
			callEnv.Bind(fname, u)
		}
	} else {
		for i, pname := range cl.Params {
			if i < len(args) {
				av := args[i]
				if av.Origin == "" {
					av.Origin = pname
				}
				callEnv.Bind(pname, av)
				consumed = i + 1
			}
		}
		// If the lambda also had `{ a, b }@args:`, bind the formals from the first argument.
		if len(cl.Formals) > 0 && len(args) > 0 {
			argSet := args[0]
			for _, fname := range cl.Formals {
				if argSet.Kind == KindAttrSet && argSet.KnownKeys != nil {
					if fv, ok := argSet.KnownKeys[fname]; ok {
						callEnv.Bind(fname, fv)
						continue
					}
				}
				u := AbsUnknown()
				u.Origin = fname
				callEnv.Bind(fname, u)
			}
		}
	}

	resVal, cost := in.eval(cl.Body, callEnv)

	// Over-application: apply remaining arguments to returned closure.
	if consumed < len(args) && resVal.Kind == KindClosure {
		nextVal, nextCost := in.applyClosure(resVal, args[consumed:], callSpan)
		return nextVal, cost.Add(nextCost)
	}
	return resVal, cost
}

// analyzeRecursiveCall analyzes a self-recursive closure using bounded 2-unfolding
// abstract interpretation with widening.
func (in *interpreter) analyzeRecursiveCall(cl AbsVal, initArgs []AbsVal, callSpan nixparse.Span) (AbsVal, Poly) {
	reportSpan := cl.DefSpan
	if reportSpan.Start == 0 && reportSpan.End == 0 {
		reportSpan = callSpan
	}
	fnLabel := cl.SelfName
	if in.currentFn != "" && in.currentFn != "<top-level>" && in.currentFn != cl.SelfName {
		fnLabel = in.currentFn + "." + cl.SelfName
	}

	// Step 0: Check for double-branching exponential recursion O(2^N).
	branchCalls, isDC := countSamePathSelfCalls(cl.Body, cl.SelfName)
	if branchCalls >= 2 && !isDC {
		expCost := PolyExp()
		in.addFinding(
			reportSpan,
			fnLabel,
			KindExponentialRecursion,
			expCost,
			fmt.Sprintf("Self-recursive function `%s` makes %d recursive calls along the same execution path without halving its input, causing exponential O(2^N) evaluation time.", cl.SelfName, branchCalls),
			"Eliminate repeated subproblem recomputation via an iterative accumulator (`builtins.foldl'` or tail recursion carrying previous state) or memoization.",
		)
		return AbsUnknown(), expCost
	}

	// Save enclosing loop/recursion tracking state.
	prevRecTrace := in.recTrace
	prevInLoop := in.inLoopStep
	prevGrowOp := in.stepGrowOp
	prevSeqForced := in.stepSeqForced
	prevSeqVars := in.stepSeqForcedVar
	prevExtCost := in.stepExtCost
	prevExtChain := in.stepExtChain
	prevStepChain := in.stepCallChain
	defer func() {
		in.recTrace = prevRecTrace
		in.inLoopStep = prevInLoop
		in.stepGrowOp = prevGrowOp
		in.stepSeqForced = prevSeqForced
		in.stepSeqForcedVar = prevSeqVars
		in.stepExtCost = prevExtCost
		in.stepExtChain = prevExtChain
		in.stepCallChain = prevStepChain
	}()

	in.activeCalls[cl.Body]++
	in.callDepth++
	defer func() {
		in.activeCalls[cl.Body]--
		in.callDepth--
	}()

	nParams := len(cl.Params)
	if nParams == 0 {
		nParams = len(initArgs)
	}
	args1 := make([]AbsVal, nParams)
	for i := 0; i < nParams; i++ {
		if i < len(initArgs) {
			args1[i] = initArgs[i]
		} else {
			args1[i] = AbsUnknown()
		}
		if i < len(cl.Params) {
			args1[i].Origin = cl.Params[i]
		}
		args1[i].IsAcc = true
	}

	// --- Unfolding 1 ---
	trace1 := &recursionTrace{
		targetBody: cl.Body,
		targetName: cl.SelfName,
		forcedArgs: make(map[string]bool),
		unfolding:  1,
	}
	in.recTrace = trace1
	in.inLoopStep = true
	in.stepGrowOp = ""
	in.stepSeqForced = false
	in.stepSeqForcedVar = make(map[string]bool)
	in.stepExtCost = PolyZero()
	in.stepExtChain = nil
	in.stepCallChain = nil

	env1 := bindClosureParams(cl, args1)
	ret1, cost1 := in.eval(cl.Body, env1)

	if len(trace1.calls) == 0 {
		// Recursive call was unreachable or only in a nested closure.
		return ret1, cost1
	}

	// Join recursive call arguments from Unfolding 1 across call sites.
	recArgs1 := joinCallSiteArgs(trace1.calls, nParams)
	growOp1 := in.stepGrowOp

	// Prepare widened arguments for Unfolding 2.
	args2 := make([]AbsVal, nParams)
	growingParam := make([]bool, nParams)
	paramGrowOp := ""

	for i := 0; i < nParams; i++ {
		a0 := args1[i]
		a1 := recArgs1[i]
		grew := false

		if a1.AccGrowOp != "" {
			grew = true
			if paramGrowOp == "" {
				paramGrowOp = a1.AccGrowOp
			}
		} else if isContainerKind(a1.Kind) && a1.Kind == a0.Kind && a0.Size.StrictlyGreater(a1.Size) {
			grew = true
		}

		if grew {
			growingParam[i] = true
			widened := a1
			widened.Size = a1.Size.Max(PolyN(1))
			widened.IsAcc = true
			args2[i] = widened
		} else {
			next := a1
			if next.Kind == KindUnknown && a0.Kind != KindUnknown {
				next = a0
			}
			next.IsAcc = true
			if i < len(cl.Params) {
				next.Origin = cl.Params[i]
			}
			args2[i] = next
		}
	}

	// Widen return value for non-tail concatenation like `[head xs] ++ go (tail xs)`.
	widenedRet := AbsUnknown()
	if isContainerKind(ret1.Kind) {
		widenedRet = ret1
		widenedRet.Size = ret1.Size.Max(PolyN(1))
		widenedRet.IsAcc = true
	}

	// --- Unfolding 2 (widened) ---
	trace2 := &recursionTrace{
		targetBody: cl.Body,
		targetName: cl.SelfName,
		forcedArgs: make(map[string]bool),
		unfolding:  2,
		widenedRet: widenedRet,
	}
	in.recTrace = trace2
	in.stepGrowOp = ""
	in.stepSeqForced = false
	in.stepSeqForcedVar = make(map[string]bool)
	recExtCost1 := in.stepExtCost
	recExtChain1 := in.stepExtChain
	in.stepExtCost = PolyZero()
	in.stepExtChain = nil

	env2 := bindClosureParams(cl, args2)
	ret2, cost2 := in.eval(cl.Body, env2)

	recExtCost := in.stepExtCost
	recExtChain := in.stepExtChain
	if recExtCost.DominantDegree() < recExtCost1.DominantDegree() || (len(recExtChain) == 0 && len(recExtChain1) > 0) {
		recExtCost = recExtCost1
		recExtChain = recExtChain1
	}

	recArgs2 := joinCallSiteArgs(trace2.calls, nParams)
	growOp2 := in.stepGrowOp
	if paramGrowOp == "" {
		if growOp2 != "" {
			paramGrowOp = growOp2
		} else {
			paramGrowOp = growOp1
		}
	}

	// Total symbolic cost across O(N) recursion depth: N * cost2.
	stepCost := cost2.Max(PolyConst(1))
	totalCost := PolyN(1).Mul(stepCost)

	// Classify findings from the 2-unfolding fixed point.
	hasGrowingAcc := false
	for _, g := range growingParam {
		if g {
			hasGrowingAcc = true
			break
		}
	}

	// Case 1: Cross-file / KnownLib superlinear call inside O(N) recursion.
	if len(recExtChain) > 0 && recExtCost.DominantDegree() >= 1 {
		propCost := PolyN(1).Mul(recExtCost)
		fullChain := in.buildCallerChain(fnLabel, in.stepCallChain, recExtChain)
		calleeName := recExtChain[len(recExtChain)-1]
		in.addFindingWithChain(
			reportSpan,
			fnLabel,
			KindCrossFileSuperlinear,
			propCost,
			fullChain,
			fmt.Sprintf("Self-recursive function `%s` invokes `%s` (%s) across O(N) recursive steps, propagating to %s complexity (chain: `%s`).",
				cl.SelfName, calleeName, recExtCost.BigO(), propCost.BigO(), strings.Join(fullChain, " -> ")),
			"Hoist the superlinear call out of the recursive loop, pre-index with `builtins.listToAttrs` / `builtins.groupBy`, or replace the callee with an O(N) algorithm.",
		)
		if prevInLoop && prevExtCost.DominantDegree() < propCost.DominantDegree() {
			prevExtCost = propCost
			prevExtChain = fullChain
		}
		in.recordFnExternalSummaryCall(propCost, fullChain)
	} else if totalCost.DominantDegree() >= 2 && (hasGrowingAcc || growOp2 != "") {
		// Case 2: Quadratic accumulation in recursion (tail `go (acc ++ [x])` or non-tail `[h] ++ go t`).
		opDesc := paramGrowOp
		if opDesc == "" {
			opDesc = "++"
		}
		in.addFinding(
			reportSpan,
			fnLabel,
			KindRecursiveQuadratic,
			totalCost,
			fmt.Sprintf("Self-recursive function `%s` repeatedly copies a growing accumulator/result via `%s` at each recursive step (step cost %s across O(N) depth -> %s).",
				cl.SelfName, opDesc, stepCost.BigO(), totalCost.BigO()),
			suggestionForGrowOp(opDesc),
		)
	} else if totalCost.DominantDegree() >= 2 {
		// Case 3: O(N) work (e.g. `elem`, `filter`, `map`) inside an O(N) recursive loop.
		in.addFinding(
			reportSpan,
			fnLabel,
			KindNestedLinearScan,
			totalCost,
			fmt.Sprintf("Self-recursive function `%s` performs %s work inside an O(N) recursive traversal, yielding %s total complexity.",
				cl.SelfName, stepCost.BigO(), totalCost.BigO()),
			"Pre-index lookup structures into an attribute set (`builtins.listToAttrs` + `?`) or hoist repeated scans outside the recursion.",
		)
	} else {
		// Case 3: Unforced recursive accumulator thunk tower!
		for i := 0; i < nParams; i++ {
			if i >= len(cl.Params) {
				continue
			}
			pname := cl.Params[i]
			if trace1.forcedArgs[pname] || trace2.forcedArgs[pname] || in.stepSeqForcedVar[pname] || in.stepSeqForced {
				continue
			}
			d1 := recArgs1[i].MaxNestedAccDepth()
			d2 := recArgs2[i].MaxNestedAccDepth()
			if d1.C0 >= 1 && d1.StrictlyGreater(d2) {
				thunkPoly := PolyN(1)
				in.addFinding(
					reportSpan,
					fnLabel,
					KindThunkTower,
					thunkPoly,
					fmt.Sprintf("Recursive parameter `%s` in `%s` is updated lazily across O(N) recursive calls without `builtins.seq` or strict branching, building an O(N) WHNF thunk tower.",
						pname, cl.SelfName),
					fmt.Sprintf("Force `%s` on every recursive step with `builtins.seq %s (...)` or replace the recursion with `builtins.foldl'`.", pname, pname),
				)
				break
			}
		}
	}

	// Return widened result value with total symbolic cost.
	res := ret2
	if isContainerKind(res.Kind) {
		res.Size = res.Size.Max(PolyN(1))
	}
	return res, totalCost
}

func bindClosureParams(cl AbsVal, args []AbsVal) *AbsEnv {
	env := NewEnv(cl.Env)
	for i, pname := range cl.Params {
		if i < len(args) {
			env.Bind(pname, args[i])
		} else {
			u := AbsUnknown()
			u.Origin = pname
			env.Bind(pname, u)
		}
	}
	return env
}

func joinCallSiteArgs(calls []recCallSite, nParams int) []AbsVal {
	out := make([]AbsVal, nParams)
	has := make([]bool, nParams)
	for _, c := range calls {
		for i := 0; i < nParams && i < len(c.args); i++ {
			if !has[i] {
				out[i] = c.args[i]
				has[i] = true
			} else {
				out[i] = Join(out[i], c.args[i])
			}
		}
	}
	for i := 0; i < nParams; i++ {
		if !has[i] {
			out[i] = AbsUnknown()
		}
	}
	return out
}

// evalLoopCallback executes a loop combinator callback while tracking cross-file /
// KnownLibSummaries invocations, multiplying their cost by iterSize, and emitting
// `cross_file_superlinear` when external cost propagates into a superlinear loop.
func (in *interpreter) evalLoopCallback(opName string, iterSize Poly, fn AbsVal, cbArgs []AbsVal, callSpan nixparse.Span) (AbsVal, Poly, bool) {
	prevInLoop := in.inLoopStep
	prevExtCost := in.stepExtCost
	prevExtChain := in.stepExtChain
	prevStepChain := in.stepCallChain

	in.inLoopStep = true
	in.stepExtCost = PolyZero()
	in.stepExtChain = nil
	in.stepCallChain = nil

	retVal, bodyCost := in.applyCallback(fn, cbArgs, callSpan)
	extCost := in.stepExtCost
	extChain := in.stepExtChain
	localHops := in.stepCallChain

	in.inLoopStep = prevInLoop
	in.stepExtCost = prevExtCost
	in.stepExtChain = prevExtChain
	in.stepCallChain = prevStepChain

	emittedCrossFile := false
	if len(extChain) > 0 && iterSize.DominantDegree() >= 1 && extCost.DominantDegree() >= 1 {
		propCost := iterSize.Mul(extCost)
		fullChain := in.buildCallerChain(in.currentFn, localHops, extChain)
		calleeName := extChain[len(extChain)-1]
		in.addFindingWithChain(
			callSpan,
			in.currentFn,
			KindCrossFileSuperlinear,
			propCost,
			fullChain,
			fmt.Sprintf("`%s` iterates over an %s collection and calls `%s` (%s), propagating to %s complexity (chain: `%s`).",
				opName, iterSize.BigO(), calleeName, extCost.BigO(), propCost.BigO(), strings.Join(fullChain, " -> ")),
			"Hoist the superlinear helper outside `"+opName+"`, pre-index lookup sets with `builtins.listToAttrs` / `builtins.groupBy`, or optimize the callee.",
		)
		emittedCrossFile = true
		if prevInLoop && (in.stepExtCost.DominantDegree() < propCost.DominantDegree() || len(in.stepExtChain) == 0) {
			in.stepExtCost = propCost
			in.stepExtChain = fullChain
		}
		in.recordFnExternalSummaryCall(propCost, fullChain)
	}
	return retVal, bodyCost, emittedCrossFile
}

// evalBuiltin implements abstract transfer functions for Nix builtins and nixpkgs/lib combinators.
func (in *interpreter) evalBuiltin(name string, args []AbsVal, callSpan nixparse.Span) (AbsVal, Poly) {
	switch name {
	case "map":
		f, xs := args[0], ensureList(args[1])
		elem := listElem(xs)
		retVal, bodyCost, crossEmitted := in.evalLoopCallback("map", xs.Size, f, []AbsVal{elem}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if crossEmitted {
			// Cross-file / KnownLib superlinear finding already emitted with full call chain.
		} else if xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() >= 2 {
			// Inner callback already reported its own quadratic/exp finding.
		} else if xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() >= 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`map` iterates over an %s list and executes an %s callback per element, resulting in %s complexity.",
					xs.Size.BigO(), bodyCost.BigO(), totalCost.BigO()),
				"Pre-compute an attribute set index (`builtins.listToAttrs` / `genAttrs`) outside `map` and replace linear scans (`elem`, `filter`, `any`) with O(1) `?` attribute lookup.",
			)
		}
		return AbsList(xs.Size, &retVal), totalCost

	case "forEach":
		// lib.forEach xs f == map f xs
		return in.evalBuiltin("map", []AbsVal{args[1], args[0]}, callSpan)

	case "filter":
		p, xs := args[0], ensureList(args[1])
		elem := listElem(xs)
		_, bodyCost, crossEmitted := in.evalLoopCallback("filter", xs.Size, p, []AbsVal{elem}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`filter` iterates over an %s list with an %s predicate per element, resulting in %s complexity.",
					xs.Size.BigO(), bodyCost.BigO(), totalCost.BigO()),
				"Index the secondary collection into an attribute set outside `filter` so membership checks are O(1) via `?` instead of O(N) `elem` scans.",
			)
		}
		return AbsList(xs.Size, xs.Elem), totalCost

	case "concatMap":
		f, xs := args[0], ensureList(args[1])
		elem := listElem(xs)
		retVal, bodyCost, crossEmitted := in.evalLoopCallback("concatMap", xs.Size, f, []AbsVal{elem}, callSpan)
		retSize := PolyConst(1)
		retElem := AbsUnknown()
		if retVal.Kind == KindList {
			retSize = retVal.Size.Max(PolyConst(1))
			if retVal.Elem != nil {
				retElem = *retVal.Elem
			}
		}
		perElemCost := bodyCost.Max(retSize).Max(PolyConst(1))
		totalCost := xs.Size.Mul(perElemCost)
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`concatMap` runs an %s callback across an %s list, resulting in %s complexity.",
					bodyCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
				"Avoid O(N) lookups or scans inside `concatMap`; pre-index lookup sets with `builtins.listToAttrs`.",
			)
		}
		return AbsList(xs.Size.Mul(retSize), &retElem), totalCost

	case "any", "all":
		p, xs := args[0], ensureList(args[1])
		elem := listElem(xs)
		_, bodyCost, crossEmitted := in.evalLoopCallback(name, xs.Size, p, []AbsVal{elem}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`%s` evaluates an %s predicate across an %s list, resulting in %s complexity.",
					name, bodyCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
				"Convert the inner lookup list to an attribute set once before running `"+name+"`.",
			)
		}
		return AbsBool(), totalCost

	case "elem":
		xs := ensureList(args[1])
		return AbsBool(), xs.Size.Max(PolyConst(1))

	case "length":
		xs := args[0]
		if xs.Kind == KindList && xs.Size.DominantDegree() == 0 {
			return AbsIntConst(xs.Size.C0), PolyConst(1)
		}
		return AbsInt(), PolyConst(1)

	case "attrNames":
		s := ensureAttrSet(args[0])
		el := AbsString(PolyConst(1))
		return AbsList(s.Size, &el), s.Size.Max(PolyConst(1))

	case "attrValues":
		s := ensureAttrSet(args[0])
		valElem := joinAttrValues(s)
		return AbsList(s.Size, &valElem), s.Size.Max(PolyConst(1))

	case "mapAttrs":
		f, s := args[0], ensureAttrSet(args[1])
		valElem := joinAttrValues(s)
		retVal, bodyCost, crossEmitted := in.evalLoopCallback("mapAttrs", s.Size, f, []AbsVal{AbsString(PolyConst(1)), valElem}, callSpan)
		totalCost := s.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && s.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`mapAttrs` evaluates an %s callback for each attribute of an %s attrset, resulting in %s complexity.",
					bodyCost.BigO(), s.Size.BigO(), totalCost.BigO()),
				"Hoist O(N) list scans or attrset conversions outside `mapAttrs` and index once.",
			)
		}
		outKeys := make(map[string]AbsVal, len(s.KnownKeys))
		for k := range s.KnownKeys {
			outKeys[k] = retVal
		}
		return AbsAttrSet(s.Size, outKeys), totalCost

	case "filterAttrs":
		p, s := args[0], ensureAttrSet(args[1])
		valElem := joinAttrValues(s)
		_, bodyCost, crossEmitted := in.evalLoopCallback("filterAttrs", s.Size, p, []AbsVal{AbsString(PolyConst(1)), valElem}, callSpan)
		totalCost := s.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && s.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`filterAttrs` evaluates an %s predicate for each attribute of an %s attrset, resulting in %s complexity.",
					bodyCost.BigO(), s.Size.BigO(), totalCost.BigO()),
				"Index lookup targets into an attribute set outside `filterAttrs` to achieve O(1) per-attribute checks.",
			)
		}
		return AbsAttrSet(s.Size, s.KnownKeys), totalCost

	case "listToAttrs":
		xs := ensureList(args[0])
		return AbsAttrSet(xs.Size, nil), xs.Size.Max(PolyConst(1))

	case "genList":
		f, nVal := args[0], args[1]
		nSize := PolyN(1)
		if nVal.Kind == KindInt && nVal.HasInt && nVal.IntVal >= 0 {
			nSize = PolyConst(nVal.IntVal)
		}
		retVal, bodyCost, crossEmitted := in.evalLoopCallback("genList", nSize, f, []AbsVal{AbsInt()}, callSpan)
		totalCost := nSize.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && nSize.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`genList` invokes an %s generator across %s elements, resulting in %s complexity.",
					bodyCost.BigO(), nSize.BigO(), totalCost.BigO()),
				"Avoid O(N) scans inside `genList`; precompute lookup tables outside the generator.",
			)
		}
		return AbsList(nSize, &retVal), totalCost

	case "genAttrs":
		xs, f := ensureList(args[0]), args[1]
		retVal, bodyCost, crossEmitted := in.evalLoopCallback("genAttrs", xs.Size, f, []AbsVal{listElem(xs)}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`genAttrs` invokes an %s callback across an %s name list, resulting in %s complexity.",
					bodyCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
				"Avoid O(N) scans inside `genAttrs`; pre-index lookup data outside the callback.",
			)
		}
		_ = retVal
		return AbsAttrSet(xs.Size, nil), totalCost

	case "foldl'", "foldl", "foldr":
		return in.evalFold(name, args[0], args[1], args[2], callSpan)

	case "concatLists":
		xss := ensureList(args[0])
		elem := AbsUnknown()
		if xss.Elem != nil && xss.Elem.Kind == KindList && xss.Elem.Elem != nil {
			elem = *xss.Elem.Elem
		}
		return AbsList(xss.Size, &elem), xss.Size.Max(PolyConst(1))

	case "concatStringsSep":
		xs := ensureList(args[1])
		return AbsString(xs.Size), xs.Size.Max(PolyConst(1))

	case "concatMapStrings", "concatMapStringsSep":
		var f, xs AbsVal
		if name == "concatMapStrings" {
			f, xs = args[0], ensureList(args[1])
		} else {
			f, xs = args[1], ensureList(args[2])
		}
		_, bodyCost, _ := in.evalLoopCallback(name, xs.Size, f, []AbsVal{listElem(xs)}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		return AbsString(xs.Size), totalCost

	case "head":
		xs := ensureList(args[0])
		return listElem(xs), PolyConst(1)

	case "tail":
		xs := ensureList(args[0])
		return AbsList(xs.Size, xs.Elem), PolyConst(1)

	case "elemAt":
		xs := ensureList(args[0])
		return listElem(xs), PolyConst(1)

	case "imap0", "imap1":
		f, xs := args[0], ensureList(args[1])
		retVal, bodyCost, crossEmitted := in.evalLoopCallback(name, xs.Size, f, []AbsVal{AbsInt(), listElem(xs)}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`%s` evaluates an %s callback over an %s list, resulting in %s complexity.",
					name, bodyCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
				"Pre-index lookup collections outside `"+name+"` to avoid O(N^2) nested scans.",
			)
		}
		return AbsList(xs.Size, &retVal), totalCost

	case "seq", "deepSeq":
		in.stepSeqForced = true
		out := args[1]
		out.AccDepth = PolyZero()
		out.ThunkDepth = PolyZero()
		return out, PolyConst(1)

	case "toString":
		return AbsString(PolyConst(1)), PolyConst(1)

	case "stringLength":
		return AbsInt(), PolyConst(1)

	case "isList", "isAttrs", "isString", "isInt", "isBool", "isFunction", "isNull", "hasAttr":
		return AbsBool(), PolyConst(1)

	case "getAttr":
		return AbsUnknown(), PolyConst(1)

	case "removeAttrs", "intersectAttrs":
		s := ensureAttrSet(args[0])
		return AbsAttrSet(s.Size, nil), s.Size.Max(PolyConst(1))

	case "sort":
		xs := ensureList(args[1])
		return AbsList(xs.Size, xs.Elem), xs.Size.Max(PolyConst(1))

	case "mergeAttrsList":
		xs := ensureList(args[0])
		return AbsAttrSet(xs.Size, nil), xs.Size.Max(PolyConst(1))

	case "groupBy":
		f, xs := args[0], ensureList(args[1])
		_, bodyCost, crossEmitted := in.evalLoopCallback("groupBy", xs.Size, f, []AbsVal{listElem(xs)}, callSpan)
		totalCost := xs.Size.Mul(bodyCost.Max(PolyConst(1)))
		if totalCost.IsZero() {
			totalCost = PolyConst(1)
		}
		if !crossEmitted && xs.Size.DominantDegree() >= 1 && bodyCost.DominantDegree() == 1 {
			in.addFinding(
				callSpan,
				in.currentFn,
				KindNestedLinearScan,
				totalCost,
				fmt.Sprintf("`groupBy` evaluates an %s key function across an %s list, resulting in %s complexity.",
					bodyCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
				"Avoid O(N) lookups inside the `groupBy` key function.",
			)
		}
		el := AbsList(PolyConst(1), xs.Elem)
		return AbsAttrSet(xs.Size, map[string]AbsVal{"*": el}), totalCost

	case "split", "splitString":
		// Splitting a single element string produces a bounded list proportional to the string's own size.
		sSize := PolyConst(1)
		if args[1].Kind == KindString && !args[1].Size.IsZero() {
			sSize = args[1].Size
		}
		el := AbsString(PolyConst(1))
		return AbsList(sSize, &el), sSize.Max(PolyConst(1))

	default:
		return AbsUnknown(), PolyConst(1)
	}
}

// evalFold evaluates foldl', foldl, and foldr using 2-step abstract unfolding + widening
// so accumulator growth (++, //, string +) and WHNF thunk towers are tracked accurately
// through arbitrary multi-hop let-bound helper functions.
func (in *interpreter) evalFold(kind string, op, initVal, xsArg AbsVal, callSpan nixparse.Span) (AbsVal, Poly) {
	xs := ensureList(xsArg)
	elem := listElem(xs)

	// Constant small list literal (size <= 1): no asymptotic iteration.
	if xs.Size.DominantDegree() == 0 && xs.Size.C0 <= 1 {
		if xs.Size.C0 == 0 {
			return initVal, PolyConst(1)
		}
		callArgs := foldStepArgs(kind, initVal, elem)
		return in.applyCallback(op, callArgs, callSpan)
	}

	// Save enclosing loop-step tracking state.
	prevInLoop := in.inLoopStep
	prevGrowOp := in.stepGrowOp
	prevSeqForced := in.stepSeqForced
	prevSeqVars := in.stepSeqForcedVar
	prevChain := in.stepCallChain
	prevExtCost := in.stepExtCost
	prevExtChain := in.stepExtChain
	defer func() {
		in.inLoopStep = prevInLoop
		in.stepGrowOp = prevGrowOp
		in.stepSeqForced = prevSeqForced
		in.stepSeqForcedVar = prevSeqVars
		in.stepCallChain = prevChain
		in.stepExtCost = prevExtCost
		in.stepExtChain = prevExtChain
	}()

	// Mark initial accumulator.
	acc0 := initVal
	acc0.IsAcc = true
	if acc0.Origin == "" {
		acc0.Origin = "acc"
	}
	if acc0.Kind == KindAttrSet && acc0.KnownKeys != nil {
		cloned := make(map[string]AbsVal, len(acc0.KnownKeys))
		for k, v := range acc0.KnownKeys {
			v.IsAcc = true
			cloned[k] = v
		}
		acc0.KnownKeys = cloned
	}

	// --- Iteration 1 ---
	in.inLoopStep = true
	in.stepGrowOp = ""
	in.stepSeqForced = false
	in.stepSeqForcedVar = make(map[string]bool)
	in.stepCallChain = nil
	in.stepExtCost = PolyZero()
	in.stepExtChain = nil

	acc1, cost1 := in.applyCallback(op, foldStepArgs(kind, acc0, elem), callSpan)
	growOp1 := in.stepGrowOp
	if growOp1 == "" {
		growOp1 = acc1.AccGrowOp
	}
	seq1 := in.stepSeqForced
	chain1 := append([]string(nil), in.stepCallChain...)
	extCost1 := in.stepExtCost
	extChain1 := in.stepExtChain

	// Determine whether the accumulator grew in size via a copying container op.
	accGrew := growOp1 != ""
	if !accGrew && isContainerKind(acc1.Kind) && acc1.Kind == acc0.Kind && acc0.Size.StrictlyGreater(acc1.Size) {
		accGrew = true
		switch acc1.Kind {
		case KindList:
			growOp1 = "++"
		case KindAttrSet:
			growOp1 = "//"
		case KindString:
			growOp1 = "+"
		}
	}

	// Widen accumulator for Iteration 2.
	accW := acc1
	accW.IsAcc = true
	if accGrew && isContainerKind(accW.Kind) {
		accW.Size = accW.Size.Max(PolyN(1))
	} else if accW.Kind == KindUnknown && acc0.Kind != KindUnknown {
		accW = acc0
	}
	if kind == "foldl" && !seq1 {
		// Lazy foldl wraps the entire accumulator in an unforced WHNF thunk every step.
		accW.ThunkDepth = accW.ThunkDepth.Add(PolyConst(1))
		accW.AccDepth = accW.AccDepth.Add(PolyConst(1))
	}

	// --- Iteration 2 (widened steady-state step) ---
	in.stepGrowOp = ""
	in.stepSeqForced = false
	in.stepSeqForcedVar = make(map[string]bool)
	in.stepCallChain = nil
	in.stepExtCost = PolyZero()
	in.stepExtChain = nil

	acc2, cost2 := in.applyCallback(op, foldStepArgs(kind, accW, elem), callSpan)
	growOp2 := in.stepGrowOp
	if growOp2 == "" {
		growOp2 = acc2.AccGrowOp
	}
	if growOp2 == "" {
		growOp2 = growOp1
	}
	seq2 := in.stepSeqForced
	if len(in.stepCallChain) > len(chain1) {
		chain1 = append([]string(nil), in.stepCallChain...)
	}
	foldExtCost := in.stepExtCost
	foldExtChain := in.stepExtChain
	if foldExtCost.DominantDegree() < extCost1.DominantDegree() || (len(foldExtChain) == 0 && len(extChain1) > 0) {
		foldExtCost = extCost1
		foldExtChain = extChain1
	}

	stepCost := cost1.Max(cost2).Max(PolyConst(1))
	totalCost := xs.Size.Mul(stepCost)
	if totalCost.IsZero() {
		totalCost = PolyConst(1)
	}

	// Classify fold findings.
	if xs.Size.DominantDegree() >= 1 && len(foldExtChain) > 0 && foldExtCost.DominantDegree() >= 1 {
		propCost := xs.Size.Mul(foldExtCost)
		fullChain := in.buildCallerChain(in.currentFn, chain1, foldExtChain)
		calleeName := foldExtChain[len(foldExtChain)-1]
		in.addFindingWithChain(
			callSpan,
			in.currentFn,
			KindCrossFileSuperlinear,
			propCost,
			fullChain,
			fmt.Sprintf("`%s` invokes `%s` (%s) on each element of an %s list, propagating to %s complexity (chain: `%s`).",
				kind, calleeName, foldExtCost.BigO(), xs.Size.BigO(), propCost.BigO(), strings.Join(fullChain, " -> ")),
			"Hoist the superlinear call outside `"+kind+"`, pre-index lookup sets with `builtins.listToAttrs`, or optimize the callee.",
		)
		if prevInLoop && (prevExtCost.DominantDegree() < propCost.DominantDegree() || len(prevExtChain) == 0) {
			prevExtCost = propCost
			prevExtChain = fullChain
		}
		in.recordFnExternalSummaryCall(propCost, fullChain)
	} else if xs.Size.DominantDegree() >= 1 && totalCost.DominantDegree() >= 2 && (accGrew || growOp2 != "") {
		opLabel := growOp2
		if opLabel == "" {
			opLabel = "++"
		}
		chainNote := ""
		if len(chain1) > 0 {
			chainNote = fmt.Sprintf(" (via helper chain `%s`)", strings.Join(dedupSlice(chain1), " -> "))
		}
		in.addFinding(
			callSpan,
			in.currentFn,
			KindQuadraticFold,
			totalCost,
			fmt.Sprintf("`%s` repeatedly copies a growing accumulator with `%s`%s (per-step cost %s across %s elements -> %s).",
				kind, opLabel, chainNote, stepCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
			suggestionForGrowOp(opLabel),
		)
	} else if xs.Size.DominantDegree() >= 1 && totalCost.DominantDegree() >= 2 {
		in.addFinding(
			callSpan,
			in.currentFn,
			KindNestedLinearScan,
			totalCost,
			fmt.Sprintf("`%s` executes an %s operation on every element of an %s list, resulting in %s complexity.",
				kind, stepCost.BigO(), xs.Size.BigO(), totalCost.BigO()),
			"Hoist O(N) lookups (`elem`, `filter`, `attrNames`) out of the fold step by building an attribute set index first.",
		)
	} else if xs.Size.DominantDegree() >= 1 && !seq1 && !seq2 {
		// Check WHNF thunk tower hazard:
		// 1) Lazy `foldl` (without prime) accumulating a value without `builtins.seq`.
		// 2) Strict `foldl'` with a container accumulator (attrset/list) whose inner fields
		//    accumulate unforced thunk chains without `builtins.seq` / `builtins.deepSeq`.
		d1 := acc1.MaxNestedAccDepth()
		d2 := acc2.MaxNestedAccDepth()
		isContainerAcc := acc0.Kind == KindAttrSet || acc0.Kind == KindList || acc1.Kind == KindAttrSet || acc1.Kind == KindList

		if kind == "foldl" && (d1.C0 >= 1 || acc1.IsAcc) && op.Kind == KindClosure {
			thunkPoly := xs.Size
			in.addFinding(
				callSpan,
				in.currentFn,
				KindThunkTower,
				thunkPoly,
				fmt.Sprintf("Lazy `foldl` builds an unforced WHNF thunk chain of depth %s across the input list, risking stack overflow and high memory retention.",
					thunkPoly.BigO()),
				"Switch from lazy `foldl` to strict `builtins.foldl'` (and use `builtins.seq` on updated fields if the accumulator is a container).",
			)
		} else if kind == "foldl'" && isContainerAcc && d1.C0 >= 1 && d1.StrictlyGreater(d2) {
			thunkPoly := xs.Size
			in.addFinding(
				callSpan,
				in.currentFn,
				KindThunkTower,
				thunkPoly,
				fmt.Sprintf("`builtins.foldl'` only forces the outer container accumulator to WHNF; inner fields accumulate an unforced thunk chain of depth %s without `builtins.seq`.",
					thunkPoly.BigO()),
				"Force updated accumulator fields on each step with `builtins.seq` (e.g. `let next = acc.x + x; in builtins.seq next { x = next; }`).",
			)
		}
	}

	// Compute final widened result value of the fold.
	out := acc2
	if accGrew && isContainerKind(out.Kind) {
		out.Size = out.Size.Max(xs.Size)
	}
	if kind == "foldl" && !seq2 {
		out.ThunkDepth = out.ThunkDepth.Max(xs.Size)
	}
	return out, totalCost
}

func (in *interpreter) tryEvalCrossFileImport(cp string, argExprs []nixparse.Expr, env *AbsEnv, callSpan nixparse.Span) (AbsVal, Poly, bool) {
	var pathIdx int
	var unwrapFactory bool
	var applyStart int
	switch {
	case (cp == "import" || cp == "builtins.import") && len(argExprs) >= 1:
		pathIdx = 0
		unwrapFactory = false
		applyStart = 1
	case (cp == "callPackage" || strings.HasSuffix(cp, ".callPackage")) && len(argExprs) >= 1:
		pathIdx = 0
		unwrapFactory = true
		applyStart = 2 // arg 1 is overrides `{ ... }`, args 2+ apply to returned value
	case (cp == "callPackageWith" || strings.HasSuffix(cp, ".callPackageWith")) && len(argExprs) >= 2:
		pathIdx = 1
		unwrapFactory = true
		applyStart = 3
	default:
		return AbsUnknown(), PolyConst(1), false
	}

	rel, ok := extractStaticRelPath(argExprs[pathIdx])
	if !ok {
		return AbsUnknown(), PolyConst(1), false
	}
	target, ok := resolveImportTarget(in.normFile, rel, in.repoFileKeys, false)
	if !ok {
		return AbsUnknown(), PolyConst(1), false
	}
	fs := in.repoSummaries[target]
	if fs == nil {
		return AbsUnknown(), PolyConst(1), false
	}

	cost := PolyConst(1)
	// Evaluate non-path arguments for side findings and accurate local costs.
	evalArgs := make([]AbsVal, len(argExprs))
	for i, ae := range argExprs {
		if i == pathIdx {
			continue
		}
		av, ac := in.eval(ae, env)
		evalArgs[i] = av
		cost = cost.Add(ac)
	}

	val := fileSummaryToAbsVal(fs, unwrapFactory)
	if applyStart < len(argExprs) && val.Kind == KindClosure {
		resVal, callCost := in.applyClosure(val, evalArgs[applyStart:], callSpan)
		return resVal, cost.Add(callCost), true
	}
	return val, cost, true
}

func (in *interpreter) recordExternalSummaryCall(cost Poly, chain []string) {
	if len(chain) == 0 || cost.DominantDegree() < 1 {
		return
	}
	in.recordFnExternalSummaryCall(cost, chain)
	if in.inLoopStep {
		if in.stepExtCost.DominantDegree() < cost.DominantDegree() ||
			(in.stepExtCost.DominantDegree() == cost.DominantDegree() && in.stepExtCost.StrictlyGreater(cost)) ||
			len(in.stepExtChain) == 0 {
			in.stepExtCost = cost
			in.stepExtChain = append([]string(nil), chain...)
		}
	}
}

func (in *interpreter) recordFnExternalSummaryCall(cost Poly, chain []string) {
	if len(chain) == 0 || cost.DominantDegree() < 1 {
		return
	}
	if in.fnExtCost.DominantDegree() < cost.DominantDegree() ||
		(in.fnExtCost.DominantDegree() == cost.DominantDegree() && in.fnExtCost.StrictlyGreater(cost)) ||
		len(in.fnExtChain) == 0 {
		in.fnExtCost = cost
		in.fnExtChain = append([]string(nil), chain...)
	}
}

func (in *interpreter) buildCallerChain(callerFn string, localHops []string, extChain []string) []string {
	callerSite := formatCallSite(in.fileDisplay, callerFn)
	out := []string{callerSite}
	for _, h := range dedupSlice(localHops) {
		if h == "" || h == callerFn {
			continue
		}
		hopSite := formatCallSite(in.fileDisplay, h)
		if out[len(out)-1] != hopSite {
			out = append(out, hopSite)
		}
	}
	for _, c := range extChain {
		if c != "" && out[len(out)-1] != c {
			out = append(out, c)
		}
	}
	return out
}

// allArgsAreSmallConstants reports whether every argument is a known constant-size
// literal (not a symbolic unknown, symbolic integer, or O(N+) container).
func allArgsAreSmallConstants(args []AbsVal) bool {
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		switch a.Kind {
		case KindUnknown, KindClosure, KindThunk:
			return false
		case KindInt:
			if !a.HasInt {
				return false
			}
		case KindList, KindAttrSet, KindString:
			if a.Size.DominantDegree() >= 1 {
				return false
			}
		case KindBool:
			// constant scalar
		default:
			return false
		}
	}
	return true
}

func foldStepArgs(kind string, acc, elem AbsVal) []AbsVal {
	if kind == "foldr" {
		// Nix foldr passes (elem, acc).
		return []AbsVal{elem, acc}
	}
	// Nix foldl and foldl' pass (acc, elem).
	return []AbsVal{acc, elem}
}

func (in *interpreter) applyCallback(fn AbsVal, args []AbsVal, callSpan nixparse.Span) (AbsVal, Poly) {
	if fn.Kind == KindClosure {
		return in.applyClosure(fn, args, callSpan)
	}
	// Unknown callback parameter (e.g. `pred` in `count = pred: foldl' ...`): O(1) symbolic cost.
	return AbsUnknown(), PolyConst(1)
}

func (in *interpreter) makeClosure(lam *nixparse.LambdaExpr, env *AbsEnv, selfName string, defSpan nixparse.Span) AbsVal {
	var params []string
	var formals []string
	cur := lam
	for {
		if cur.HasFormals {
			if len(params) == 0 {
				if cur.Param != "" {
					params = append(params, cur.Param)
				}
				for _, f := range cur.Formals {
					formals = append(formals, f.Name)
				}
				body := cur.Body
				cl := AbsClosure(params, body, env)
				cl.Formals = formals
				cl.SelfName = selfName
				cl.DefSpan = defSpan
				return cl
			}
			// Stop flattening before an inner formal pattern lambda.
			break
		}
		if cur.Param != "" {
			params = append(params, cur.Param)
		}
		next, ok := nixparse.UnwrapParen(cur.Body).(*nixparse.LambdaExpr)
		if !ok || next.HasFormals {
			cl := AbsClosure(params, cur.Body, env)
			cl.SelfName = selfName
			cl.DefSpan = defSpan
			return cl
		}
		cur = next
	}
	cl := AbsClosure(params, cur, env)
	cl.SelfName = selfName
	cl.DefSpan = defSpan
	return cl
}

// --- Static helper predicates for recursion & builtin resolution ---

func isLambda(e nixparse.Expr) bool {
	_, ok := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	return ok
}

func isContainerKind(k AbsKind) bool {
	return k == KindList || k == KindAttrSet || k == KindString
}

func ensureList(v AbsVal) AbsVal {
	if v.Kind == KindList {
		return v
	}
	u := AbsUnknown()
	out := AbsList(PolyN(1), &u)
	out.IsAcc = v.IsAcc
	out.Origin = v.Origin
	return out
}

func ensureAttrSet(v AbsVal) AbsVal {
	if v.Kind == KindAttrSet {
		return v
	}
	out := AbsAttrSet(PolyN(1), nil)
	out.IsAcc = v.IsAcc
	out.Origin = v.Origin
	return out
}

func listElem(xs AbsVal) AbsVal {
	if xs.Kind == KindList && xs.Elem != nil {
		return *xs.Elem
	}
	return AbsUnknown()
}

func listSizeOrOne(v AbsVal) Poly {
	if v.Kind == KindList {
		return v.Size
	}
	if v.IsAcc {
		return PolyN(1)
	}
	return PolyConst(1)
}

func attrSizeOrOne(v AbsVal) Poly {
	if v.Kind == KindAttrSet {
		return v.Size
	}
	if v.IsAcc {
		return PolyN(1)
	}
	return PolyConst(1)
}

func stringSizeOrOne(v AbsVal) Poly {
	if v.Kind == KindString {
		return v.Size
	}
	if v.IsAcc {
		return PolyN(1)
	}
	return PolyConst(1)
}

func joinAttrValues(s AbsVal) AbsVal {
	if s.Kind != KindAttrSet || len(s.KnownKeys) == 0 {
		return AbsUnknown()
	}
	var out AbsVal
	first := true
	for _, v := range s.KnownKeys {
		if first {
			out = v
			first = false
		} else {
			out = Join(out, v)
		}
	}
	return out
}

func collectConditionIdents(e nixparse.Expr, out map[string]bool) {
	if e == nil {
		return
	}
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if id, ok := cur.(*nixparse.Ident); ok {
			out[id.Name] = true
		}
		return true
	})
}

func bodyCallsSelf(body nixparse.Expr, selfName string) bool {
	if body == nil || selfName == "" {
		return false
	}
	found := false
	walkWithShadow(body, selfName, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		if app, ok := cur.(*nixparse.AppExpr); ok {
			fn, _ := nixparse.FlattenApp(app)
			if id, ok := nixparse.UnwrapParen(fn).(*nixparse.Ident); ok && id.Name == selfName {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// walkWithShadow traverses e while respecting shadowing of name in inner lambdas and let bindings.
func walkWithShadow(e nixparse.Expr, name string, fn func(nixparse.Expr) bool) {
	if e == nil || !fn(e) {
		return
	}
	switch n := e.(type) {
	case *nixparse.LambdaExpr:
		if n.Param == name {
			return
		}
		for _, f := range n.Formals {
			if f.Default != nil {
				walkWithShadow(f.Default, name, fn)
			}
			if f.Name == name {
				return
			}
		}
		walkWithShadow(n.Body, name, fn)
	case *nixparse.LetExpr:
		shadowed := false
		for _, b := range n.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && ab.Path[0].Static == name {
				shadowed = true
			}
		}
		if shadowed {
			return
		}
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				walkWithShadow(nb.Value, name, fn)
			case *nixparse.InheritBinding:
				if nb.From != nil {
					walkWithShadow(nb.From, name, fn)
				}
			}
		}
		walkWithShadow(n.Body, name, fn)
	case *nixparse.IfExpr:
		walkWithShadow(n.Cond, name, fn)
		walkWithShadow(n.Then, name, fn)
		walkWithShadow(n.Else, name, fn)
	case *nixparse.AssertExpr:
		walkWithShadow(n.Cond, name, fn)
		walkWithShadow(n.Body, name, fn)
	case *nixparse.WithExpr:
		walkWithShadow(n.Namespace, name, fn)
		walkWithShadow(n.Body, name, fn)
	case *nixparse.AppExpr:
		walkWithShadow(n.Fn, name, fn)
		walkWithShadow(n.Arg, name, fn)
	case *nixparse.BinaryExpr:
		walkWithShadow(n.Left, name, fn)
		walkWithShadow(n.Right, name, fn)
	case *nixparse.UnaryExpr:
		walkWithShadow(n.Expr, name, fn)
	case *nixparse.ParenExpr:
		walkWithShadow(n.Expr, name, fn)
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			walkWithShadow(el, name, fn)
		}
	case *nixparse.AttrSetExpr:
		for _, b := range n.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok {
				walkWithShadow(ab.Value, name, fn)
			} else if ib, ok := b.(*nixparse.InheritBinding); ok && ib.From != nil {
				walkWithShadow(ib.From, name, fn)
			}
		}
	case *nixparse.SelectExpr:
		walkWithShadow(n.Target, name, fn)
		if n.Default != nil {
			walkWithShadow(n.Default, name, fn)
		}
	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				walkWithShadow(p.Expr, name, fn)
			}
		}
	}
}

// countSamePathSelfCalls counts the maximum number of calls to selfName that
// execute on a single control-flow path (max across if/else branches, sum across
// strict binary/application/list operands), and detects divide-and-conquer halving.
func countSamePathSelfCalls(e nixparse.Expr, selfName string) (int, bool) {
	return countSelfCallsRec(e, selfName, nil, nil)
}

func countSelfCallsRec(e nixparse.Expr, selfName string, letCounts map[string]int, usedLet map[string]bool) (int, bool) {
	if e == nil {
		return 0, false
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		if c, ok := letCounts[n.Name]; ok && c > 0 {
			if usedLet != nil && usedLet[n.Name] {
				return 0, false
			}
			if usedLet != nil {
				usedLet[n.Name] = true
			}
			return c, false
		}
		return 0, false

	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		total := 0
		dc := false
		if id, ok := nixparse.UnwrapParen(fn).(*nixparse.Ident); ok && id.Name == selfName {
			total = 1
			for _, a := range args {
				if looksLikeDivideAndConquerArg(a) {
					dc = true
				}
			}
		} else {
			fc, fdc := countSelfCallsRec(fn, selfName, letCounts, usedLet)
			total += fc
			dc = dc || fdc
		}
		for _, a := range args {
			ac, adc := countSelfCallsRec(a, selfName, letCounts, usedLet)
			total += ac
			dc = dc || adc
		}
		return total, dc

	case *nixparse.IfExpr:
		cc, cdc := countSelfCallsRec(n.Cond, selfName, letCounts, usedLet)
		usedThen := cloneBoolMap(usedLet)
		usedElse := cloneBoolMap(usedLet)
		tc, tdc := countSelfCallsRec(n.Then, selfName, letCounts, usedThen)
		ec, edc := countSelfCallsRec(n.Else, selfName, letCounts, usedElse)
		if tc >= ec {
			return cc + tc, cdc || tdc
		}
		return cc + ec, cdc || edc

	case *nixparse.BinaryExpr:
		lc, ldc := countSelfCallsRec(n.Left, selfName, letCounts, usedLet)
		rc, rdc := countSelfCallsRec(n.Right, selfName, letCounts, usedLet)
		return lc + rc, ldc || rdc

	case *nixparse.UnaryExpr:
		return countSelfCallsRec(n.Expr, selfName, letCounts, usedLet)

	case *nixparse.AssertExpr:
		cc, cdc := countSelfCallsRec(n.Cond, selfName, letCounts, usedLet)
		bc, bdc := countSelfCallsRec(n.Body, selfName, letCounts, usedLet)
		return cc + bc, cdc || bdc

	case *nixparse.WithExpr:
		return countSelfCallsRec(n.Body, selfName, letCounts, usedLet)

	case *nixparse.LetExpr:
		// Shadowing check.
		for _, b := range n.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && ab.Path[0].Static == selfName {
				return 0, false
			}
		}
		childCounts := make(map[string]int, len(letCounts)+len(n.Bindings))
		for k, v := range letCounts {
			childCounts[k] = v
		}
		dcAny := false
		for _, b := range n.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
				bc, bdc := countSelfCallsRec(ab.Value, selfName, childCounts, nil)
				childCounts[ab.Path[0].Static] = bc
				dcAny = dcAny || bdc
			}
		}
		used := cloneBoolMap(usedLet)
		if used == nil {
			used = make(map[string]bool)
		}
		bc, bdc := countSelfCallsRec(n.Body, selfName, childCounts, used)
		return bc, dcAny || bdc

	case *nixparse.ListExpr:
		total := 0
		dc := false
		for _, el := range n.Elems {
			ec, edc := countSelfCallsRec(el, selfName, letCounts, usedLet)
			total += ec
			dc = dc || edc
		}
		return total, dc

	case *nixparse.AttrSetExpr:
		total := 0
		dc := false
		for _, b := range n.Bindings {
			if ab, ok := b.(*nixparse.AttrBinding); ok {
				vc, vdc := countSelfCallsRec(ab.Value, selfName, letCounts, usedLet)
				total += vc
				dc = dc || vdc
			}
		}
		return total, dc

	case *nixparse.SelectExpr:
		tc, tdc := countSelfCallsRec(n.Target, selfName, letCounts, usedLet)
		if n.Default != nil {
			dc2, ddc := countSelfCallsRec(n.Default, selfName, letCounts, usedLet)
			if dc2 > tc {
				return dc2, tdc || ddc
			}
		}
		return tc, tdc

	case *nixparse.StringExpr:
		total := 0
		dc := false
		for _, p := range n.Parts {
			if p.IsExpr {
				pc, pdc := countSelfCallsRec(p.Expr, selfName, letCounts, usedLet)
				total += pc
				dc = dc || pdc
			}
		}
		return total, dc

	case *nixparse.LambdaExpr:
		// Calls inside an uninvoked inner lambda don't directly execute on this path.
		return 0, false
	}
	return 0, false
}

func looksLikeDivideAndConquerArg(e nixparse.Expr) bool {
	found := false
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		switch n := cur.(type) {
		case *nixparse.BinaryExpr:
			if n.Op == nixparse.TokSlash {
				found = true
				return false
			}
		case *nixparse.Ident:
			switch n.Name {
			case "div", "half", "mid", "middle", "splitAt", "sublist", "take", "drop", "partition":
				found = true
				return false
			}
		case *nixparse.AppExpr:
			fn, _ := nixparse.FlattenApp(n)
			if cp, ok := nixparse.StaticCallPath(fn); ok {
				short := shortBuiltinName(cp)
				switch short {
				case "div", "splitAt", "sublist", "take", "drop", "partition":
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	if m == nil {
		return nil
	}
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func suggestionForGrowOp(op string) string {
	switch op {
	case "++":
		return "Replace incremental `acc ++ [x]` list concatenation with `builtins.concatMap`, `map`, or `builtins.genList` to achieve O(N) time."
	case "//":
		return "Replace incremental `acc // { ... }` attrset updates with `builtins.listToAttrs`, `lib.genAttrs`, or `lib.mergeAttrsList` to achieve O(N) time."
	case "+", "${}":
		return "Replace incremental string concatenation (`acc + x` / `\"${acc}...\"`) with `builtins.concatStringsSep` or `lib.concatMapStringsSep` to achieve O(N) time."
	default:
		return "Replace incremental accumulator copying with a single-pass O(N) builtin (`map`, `concatMap`, `listToAttrs`, or `concatStringsSep`)."
	}
}

func dedupSlice(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// --- Builtin registry ---

func makeBuiltinClosure(name string) AbsVal {
	return AbsVal{
		Kind:    KindClosure,
		Builtin: name,
	}
}

func isStdNamespace(path string) bool {
	switch path {
	case "builtins", "lib", "pkgs.lib", "lib.lists", "lib.attrsets", "lib.strings", "l":
		return true
	}
	return strings.HasSuffix(path, ".lib") || strings.HasSuffix(path, ".builtins")
}

func shortBuiltinName(path string) string {
	if idx := strings.LastIndexByte(path, '.'); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

func resolveBuiltinPath(path string) (string, bool) {
	if isKnownBuiltin(path) {
		return path, true
	}
	idx := strings.LastIndexByte(path, '.')
	if idx < 0 {
		return "", false
	}
	prefix := path[:idx]
	short := path[idx+1:]
	if isStdNamespace(prefix) && isKnownBuiltin(short) {
		return short, true
	}
	return "", false
}

// staticSelectPath returns the dotted path of a SelectExpr even when an `or default` fallback is present.
func staticSelectPath(n *nixparse.SelectExpr) (string, bool) {
	base, ok := nixparse.StaticCallPath(n.Target)
	if !ok {
		return "", false
	}
	for _, seg := range n.Path {
		if seg.IsDynamic {
			return "", false
		}
		base += "." + seg.Static
	}
	return base, true
}

func isAlwaysGlobalBuiltin(name string) bool {
	switch name {
	case "map", "builtins", "toString", "throw", "abort":
		return true
	}
	return false
}

func isKnownBuiltin(name string) bool {
	return builtinArity(name) > 0
}

func builtinArity(name string) int {
	switch name {
	case "length", "attrNames", "attrValues", "listToAttrs", "concatLists",
		"head", "tail", "toString", "stringLength", "mergeAttrsList",
		"isList", "isAttrs", "isString", "isInt", "isBool", "isFunction", "isNull":
		return 1
	case "map", "forEach", "filter", "concatMap", "any", "all", "elem",
		"mapAttrs", "filterAttrs", "genList", "genAttrs", "groupBy",
		"concatStringsSep", "concatMapStrings", "elemAt", "imap0", "imap1",
		"seq", "deepSeq", "hasAttr", "getAttr", "removeAttrs", "intersectAttrs", "sort",
		"split", "splitString":
		return 2
	case "foldl'", "foldl", "foldr", "concatMapStringsSep":
		return 3
	default:
		return 0
	}
}
