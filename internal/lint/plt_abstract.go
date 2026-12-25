package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Abstract Interpretation Taint Lattice (Cousot & Cousot, POPL 1977)
// + Inter-Procedural Function Summaries (Sharir & Pnueli / IFDS).
type taintFlags uint8

const (
	taintNone       taintFlags = 0
	taintRepoRoot   taintFlags = 1 << 0 // unfiltered `./.`, `../.`, `self`
	taintDerivation taintFlags = 1 << 1 // derivation output (IFD hazard if read/imported)
)

type foldHelperSummary uint8

const (
	sumNone foldHelperSummary = iota
	sumQuadListConcat
	sumQuadAttrUpdate
	sumQuadStrConcat
	sumQuadRecUpdate
)

type absBinding struct {
	taint      taintFlags
	taintSrc   string            // human-readable origin expression (e.g. `./.` or `pkgs.runCommand`)
	foldSum    foldHelperSummary // non-zero if binding is a 2-arg/3-arg quadratic fold step helper
	foldSumOp  string
}

func (a *analyzer) lookupAbs(name string) (absBinding, bool) {
	for i := len(a.absScopes) - 1; i >= 0; i-- {
		if v, ok := a.absScopes[i][name]; ok {
			return v, true
		}
	}
	return absBinding{}, false
}

// evalAbstractExpr evaluates the abstract taint of an expression in the current abstract scope.
func (a *analyzer) evalAbstractExpr(e nixparse.Expr) (taintFlags, string) {
	if e == nil {
		return taintNone, ""
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		if n.Name == "self" {
			return taintRepoRoot, "self"
		}
		if v, ok := a.lookupAbs(n.Name); ok {
			return v.taint, v.taintSrc
		}
		return taintNone, ""

	case *nixparse.PathExpr:
		if lit, static := n.StaticPath(); static {
			if lit == "./." || lit == "." || lit == "../." || lit == ".." {
				return taintRepoRoot, lit
			}
		}
		return taintNone, ""

	case *nixparse.SelectExpr:
		if cp, ok := nixparse.StaticCallPath(n); ok {
			if cp == "inputs.self" || cp == "self.outPath" || cp == "inputs.self.outPath" {
				return taintRepoRoot, cp
			}
		}
		t, src := a.evalAbstractExpr(n.Target)
		if t&taintDerivation != 0 && len(n.Path) == 1 && !n.Path[0].IsDynamic {
			switch n.Path[0].Static {
			case "outPath", "out", "bin", "lib", "dev", "doc":
				return taintDerivation, src
			}
		}
		return taintNone, ""

	case *nixparse.StringExpr:
		var t taintFlags
		var src string
		for _, part := range n.Parts {
			if part.IsExpr {
				pt, psrc := a.evalAbstractExpr(part.Expr)
				if pt != taintNone {
					t |= pt
					if src == "" {
						src = psrc
					}
				}
			}
		}
		return t, src

	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokPlus {
			lt, lsrc := a.evalAbstractExpr(n.Left)
			rt, rsrc := a.evalAbstractExpr(n.Right)
			t := lt | rt
			if lsrc != "" {
				return t, lsrc
			}
			return t, rsrc
		}
		return taintNone, ""

	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		fnName, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return taintNone, ""
		}
		sh := shortFnName(fnName)
		// Sanitizers clear taintRepoRoot!
		switch sh {
		case "toSource", "cleanSource", "cleanSourceWith", "filterSource", "sourceByRegex", "sourceByGlobs", "sourceFilesBySuffices":
			return taintNone, ""
		case "path":
			if len(args) == 1 {
				if as, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr); ok {
					for _, b := range as.Bindings {
						if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic && ab.Path[0].Static == "filter" {
							return taintNone, ""
						}
					}
				}
			}
		case "mkDerivation", "runCommand", "runCommandLocal", "runCommandCC", "runCommandNoCC",
			"writeText", "writeTextFile", "writeShellScript", "writeShellScriptBin", "writeShellApplication",
			"symlinkJoin", "derivation", "derivationStrict":
			return taintDerivation, fnName
		case "toString":
			if len(args) == 1 {
				return a.evalAbstractExpr(args[0])
			}
		}
		return taintNone, ""
	}
	return taintNone, ""
}

// summarizeFoldHelper inspects a `let`-bound function to see if it is a quadratic fold step helper.
func summarizeFoldHelper(e nixparse.Expr) (foldHelperSummary, string) {
	accParam, _, body, ok := extractTwoArgLambda(e)
	if !ok || accParam == "" || accParam == "_" {
		return sumNone, ""
	}
	u := unwrapBodyForFoldSummary(body)
	if bin, ok := u.(*nixparse.BinaryExpr); ok {
		switch bin.Op {
		case nixparse.TokConcat:
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				return sumQuadListConcat, "++"
			}
		case nixparse.TokUpdate:
			if isIdentNamed(bin.Left, accParam) || isIdentNamed(bin.Right, accParam) {
				return sumQuadAttrUpdate, "//"
			}
		case nixparse.TokPlus:
			if (isIdentNamed(bin.Left, accParam) && isStringishExpr(bin.Right)) ||
				(isIdentNamed(bin.Right, accParam) && isStringishExpr(bin.Left)) {
				return sumQuadStrConcat, "+"
			}
		}
	}
	if app, ok := u.(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(app)
		if cp, ok := nixparse.StaticCallPath(fn); ok {
			sh := shortFnName(cp)
			if sh == "recursiveUpdate" && len(args) == 2 && (isIdentNamed(args[0], accParam) || isIdentNamed(args[1], accParam)) {
				return sumQuadRecUpdate, "recursiveUpdate"
			}
			if sh == "mergeAttrs" && len(args) == 2 && (isIdentNamed(args[0], accParam) || isIdentNamed(args[1], accParam)) {
				return sumQuadAttrUpdate, "mergeAttrs"
			}
			if sh == "concatLists" && len(args) == 1 {
				if lst, ok := nixparse.UnwrapParen(args[0]).(*nixparse.ListExpr); ok && len(lst.Elems) == 2 &&
					(isIdentNamed(lst.Elems[0], accParam) || isIdentNamed(lst.Elems[1], accParam)) {
					return sumQuadListConcat, "concatLists"
				}
			}
		}
	}
	return sumNone, ""
}

func unwrapBodyForFoldSummary(e nixparse.Expr) nixparse.Expr {
	for {
		u := nixparse.UnwrapParen(e)
		if le, ok := u.(*nixparse.LetExpr); ok {
			e = le.Body
			continue
		}
		return u
	}
}

func isStringishExpr(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if _, ok := u.(*nixparse.StringExpr); ok {
		return true
	}
	if app, ok := u.(*nixparse.AppExpr); ok {
		fn, _ := nixparse.FlattenApp(app)
		if cp, ok := nixparse.StaticCallPath(fn); ok {
			switch shortFnName(cp) {
			case "toString", "concatStringsSep", "optionalString", "boolToString":
				return true
			}
		}
	}
	return false
}

// buildAbsScope builds the abstract taint + interprocedural summary map for a `let` block.
func (a *analyzer) buildAbsScope(bindings []nixparse.Binding) map[string]absBinding {
	sc := make(map[string]absBinding, len(bindings))
	a.absScopes = append(a.absScopes, sc)
	// 2 passes to handle out-of-order Nix `let` bindings.
	for pass := 0; pass < 2; pass++ {
		for _, b := range bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				continue
			}
			name := ab.Path[0].Static
			taint, tsrc := a.evalAbstractExpr(ab.Value)
			fsum, fop := summarizeFoldHelper(ab.Value)
			if taint != taintNone || fsum != sumNone {
				sc[name] = absBinding{
					taint:     taint,
					taintSrc:  tsrc,
					foldSum:   fsum,
					foldSumOp: fop,
				}
			}
		}
	}
	return sc
}

// isDirectRepoRootLiteral returns true if e is directly `./.` / `../.` (already caught by PERF016).
func isDirectRepoRootLiteral(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if pe, ok := u.(*nixparse.PathExpr); ok {
		if lit, static := pe.StaticPath(); static && (lit == "./." || lit == "." || lit == "../." || lit == "..") {
			return true
		}
	}
	return false
}

// PERF236 (part 1): Indirect unfiltered repo-root taint flowing into `src = <var>;`.
func (a *analyzer) checkTaintedSrcBinding(nb *nixparse.AttrBinding) {
	if len(nb.Path) != 1 || nb.Path[0].IsDynamic || nb.Path[0].Static != "src" {
		return
	}
	// Skip direct `./.` literals (already handled by PERF016).
	if isDirectRepoRootLiteral(nb.Value) {
		return
	}
	// Only flag when tainted via a `let`-bound variable (not a bare `self` formal param without `let`? Wait: `src = self;` IS also a famous flake pitfall; check that it's a variable/string tainted by repo root!).
	u := nixparse.UnwrapParen(nb.Value)
	if _, isIdent := u.(*nixparse.Ident); !isIdent {
		if _, isStr := u.(*nixparse.StringExpr); !isStr {
			return
		}
	}
	taint, origin := a.evalAbstractExpr(nb.Value)
	if taint&taintRepoRoot == 0 {
		return
	}
	// Skip direct `self` if not bound in a let (to avoid noisy flake templates where `src = self;` is intentional or covered elsewhere)
	if id, ok := u.(*nixparse.Ident); ok && id.Name == "self" {
		if _, boundInLet := a.lookupAbs("self"); !boundInLet {
			return
		}
	}
	a.emit("PERF236", nb.Span,
		fmt.Sprintf("Unfiltered repository root (`%s`) flows indirectly through `%s` into `src`, copying the entire working tree into `/nix/store` on every unrelated edit.", origin, strings.TrimSpace(a.file.Slice(nb.Value.GetSpan()))),
		"Filter the source with `lib.fileset.toSource { root = ...; fileset = ...; }` or `lib.cleanSource` before assigning `src`.",
		nil)
}

// PERF236 (part 2): Indirect static IFD — derivation-tainted variable flowing into `readFile`/`import`/`readDir`/`pathExists`/`importJSON`/`importTOML`.
func (a *analyzer) checkTaintedIFDCall(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	sh := shortFnName(fnName)
	switch sh {
	case "readFile", "readDir", "pathExists", "import", "importJSON", "importTOML":
	default:
		return
	}
	if !(strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") || sh == "import" || sh == "readFile" || sh == "readDir" || sh == "pathExists") {
		return
	}
	// Only fire when argument references a `let`-bound derivation-tainted variable (not direct `runCommand` already caught by PERF017).
	u := nixparse.UnwrapParen(arg)
	if _, isApp := u.(*nixparse.AppExpr); isApp {
		return
	}
	taint, origin := a.evalAbstractExpr(arg)
	if taint&taintDerivation == 0 {
		return
	}
	a.emit("PERF236", app.Span,
		fmt.Sprintf("Hidden Import From Derivation (IFD): derivation output from `%s` flows through `%s` into `%s`, forcing a synchronous build during evaluation.", origin, strings.TrimSpace(a.file.Slice(arg.GetSpan())), fnName),
		"Avoid reading build outputs during evaluation; generate the data in pure Nix or move the consuming logic into a derivation build phase.",
		nil)
}

// PERF237: Inter-procedural quadratic fold via a `let`-bound helper function summary.
func (a *analyzer) checkInterproceduralQuadraticFold(app *nixparse.AppExpr, fnName string, stepFn nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	id, ok := nixparse.UnwrapParen(stepFn).(*nixparse.Ident)
	if !ok {
		return
	}
	ab, ok := a.lookupAbs(id.Name)
	if !ok || ab.foldSum == sumNone {
		return
	}
	var advice string
	switch ab.foldSum {
	case sumQuadListConcat:
		advice = "Replace the quadratic `++` fold with `builtins.concatLists` or `builtins.concatMap`."
	case sumQuadAttrUpdate:
		advice = "Replace the quadratic `//` fold with `lib.mergeAttrsList` (O(n log n)) or `builtins.listToAttrs`."
	case sumQuadStrConcat:
		advice = "Replace the quadratic string `+` fold with `builtins.concatStringsSep`."
	case sumQuadRecUpdate:
		advice = "Replace the quadratic `recursiveUpdate` fold with `lib.mkMerge`, `lib.zipAttrsWith`, or a balanced binary merge."
	}
	a.emit("PERF237", app.Span,
		fmt.Sprintf("Inter-procedural quadratic fold: `%s` invokes local helper `%s` which accumulates via O(n^2) `%s` on every element.", fnName, id.Name, ab.foldSumOp),
		advice, nil)
}
