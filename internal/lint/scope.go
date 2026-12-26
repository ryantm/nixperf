package lint

import (
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type scopeKind uint8

const (
	scopeGlobal scopeKind = iota
	scopeFormal           // pattern formals `{ lib, pkgs, ... }:`
	scopeLambda           // single-parameter lambda `x: ...`
	scopeLet              // `let ... in ...`
	scopeRec              // `rec { ... }` or legacy `let { ... }`
	scopeWith             // `with ns; ...`
)

type scopeFrame struct {
	id          int
	kind        scopeKind
	bindings    map[string]bool
	stdBindings map[string]bool // let/rec bindings aliasing standard nixpkgs `lib` or `builtins`
	isTopLambda bool            // true for file-root single-param lambda (e.g. `lib: ...`)
	withNS      string          // StaticCallPath of WithExpr.Namespace if static
	withLit     bool            // true when WithExpr.Namespace is an AttrSetExpr literal
}

func isStandardLibOrBuiltinsNS(ns string) bool {
	if ns == "" {
		return false
	}
	switch ns {
	case "builtins", "lib", "pkgs.lib",
		"lists", "strings", "attrsets", "trivial", "types",
		"filesystem", "fileset", "versions", "generators", "modules", "fixedPoints", "debug":
		return true
	}
	return strings.HasPrefix(ns, "lib.") || strings.HasPrefix(ns, "pkgs.lib.") || strings.HasSuffix(ns, ".lib")
}

func isLibSubmoduleRoot(name string) bool {
	switch name {
	case "lists", "strings", "attrsets", "trivial", "types",
		"filesystem", "fileset", "versions", "generators", "modules", "fixedPoints", "debug":
		return true
	}
	return false
}

func isNixGlobalBuiltin(name string) bool {
	switch name {
	case "abort", "baseNameOf", "builtins", "derivation", "derivationStrict",
		"dirOf", "false", "fetchGit", "fetchMercurial", "fetchTarball", "fetchTree",
		"fromTOML", "import", "isNull", "map", "null", "placeholder", "removeAttrs",
		"scopedImport", "throw", "toString", "true":
		return true
	}
	return false
}

func isCallPackageFormalBuilder(name string) bool {
	switch name {
	case "mkDerivation", "buildGoModule", "buildRustPackage", "buildPythonPackage", "buildPythonApplication",
		"runCommand", "runCommandLocal", "fetchFromGitHub", "fetchFromGitLab", "fetchgit", "fetchGit",
		"buildImage", "cleanSourceWith", "writeText", "writeTextFile", "writeShellScript", "writeShellScriptBin",
		"stdenv", "stdenvNoCC", "pkgs", "dockerTools":
		return true
	}
	return false
}

func isStdLibSourcePath(p string) bool {
	switch p {
	case "pkgs", "nixpkgs", "self", "super", "final", "prev", "inputs.nixpkgs":
		return true
	}
	return strings.HasSuffix(p, ".pkgs") || strings.HasSuffix(p, ".nixpkgs")
}

// classifyStandardBindings identifies let/rec bindings that merely alias standard
// Nixpkgs `lib` or `builtins` members (e.g., `lib = pkgs.lib;`, `inherit (pkgs) lib;`,
// `inherit (lib) forEach;`, `forEach = lib.forEach;`) so they are not treated as shadowing.
func (a *analyzer) classifyStandardBindings(bindings []nixparse.Binding) map[string]bool {
	var std map[string]bool
	mark := func(k string) {
		if std == nil {
			std = make(map[string]bool)
		}
		std[k] = true
	}
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.InheritBinding:
			if nb.From != nil {
				if fromPath, ok := nixparse.StaticCallPath(nb.From); ok {
					if isStandardLibOrBuiltinsNS(fromPath) {
						// Only treat as standard if the root (`lib` or `builtins`) isn't itself shadowed.
						if !a.isCallShadowed(fromPath + ".__probe") {
							for _, seg := range nb.Attrs {
								if !seg.IsDynamic && seg.Static != "" {
									mark(seg.Static)
								}
							}
						}
					} else if isStdLibSourcePath(fromPath) {
						for _, seg := range nb.Attrs {
							if !seg.IsDynamic && seg.Static == "lib" {
								mark("lib")
							}
						}
					}
				}
			} else {
				// Bare `inherit x;` inherits `x` from outer scope without changing its meaning.
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && seg.Static != "" {
						if seg.Static == "lib" {
							if !a.isCallShadowed("lib.__probe") {
								mark("lib")
							}
						} else if !a.isCallShadowed(seg.Static) {
							mark(seg.Static)
						}
					}
				}
			}
		case *nixparse.AttrBinding:
			if len(nb.Path) != 1 || nb.Path[0].IsDynamic || nb.Path[0].Static == "" {
				continue
			}
			name := nb.Path[0].Static
			if rhsPath, ok := nixparse.StaticCallPath(nb.Value); ok {
				if name == "lib" {
					if rhsPath == "pkgs.lib" || rhsPath == "nixpkgs.lib" || rhsPath == "inputs.nixpkgs.lib" ||
						strings.HasSuffix(rhsPath, ".lib") {
						mark("lib")
					}
				} else if rhsPath == "builtins."+name && !a.isCallShadowed("builtins."+name) {
					mark(name)
				} else if (rhsPath == "lib."+name || rhsPath == "pkgs.lib."+name ||
					(strings.HasPrefix(rhsPath, "lib.") && shortFnName(rhsPath) == name)) &&
					!a.isCallShadowed(rhsPath) {
					mark(name)
				}
			} else if name == "lib" {
				// `let lib = import <nixpkgs/lib>;` or `let lib = import ./lib;`
				if app, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.AppExpr); ok {
					fn, args := nixparse.FlattenApp(app)
					if fnPath, ok := nixparse.StaticCallPath(fn); ok && (fnPath == "import" || fnPath == "builtins.import") && len(args) == 1 {
						if sp, ok := nixparse.UnwrapParen(args[0]).(*nixparse.SearchPath); ok && sp.Raw == "<nixpkgs/lib>" {
							mark("lib")
						}
					}
				}
			}
		}
	}
	return std
}

func (a *analyzer) pushScopeFrame(kind scopeKind, bindings, stdBindings map[string]bool, isTopLambda bool, withNS string, withLit bool) {
	a.nextScopeID++
	a.scopeFrames = append(a.scopeFrames, scopeFrame{
		id:          a.nextScopeID,
		kind:        kind,
		bindings:    bindings,
		stdBindings: stdBindings,
		isTopLambda: isTopLambda,
		withNS:      withNS,
		withLit:     withLit,
	})
}

func (a *analyzer) popScopeFrame() {
	if len(a.scopeFrames) > 0 {
		a.scopeFrames = a.scopeFrames[:len(a.scopeFrames)-1]
	}
}

// bindingScopeID returns the unique scopeFrame ID of the innermost lexical binding for name,
// or 0 if name is free/global.
func (a *analyzer) bindingScopeID(name string) int {
	for i := len(a.scopeFrames) - 1; i >= 0; i-- {
		f := a.scopeFrames[i]
		if f.kind == scopeWith {
			continue
		}
		if f.bindings[name] {
			return f.id
		}
	}
	return 0
}

// isCallShadowed reports whether a static call path (e.g. `map`, `filter`, `elem`, `forEach`,
// `replicate`, `lib.singleton`, `builtins.map`) is shadowed by an enclosing `let`, `rec`,
// lambda parameter, non-standard formal, or `with` scope.
// Standard `{ lib, ... }:` formal parameters and standard aliases (`let lib = pkgs.lib;`,
// `inherit (lib) forEach;`, `with lib;`) are NOT treated as shadowing.
func (a *analyzer) isCallShadowed(fnName string) bool {
	if fnName == "" {
		return false
	}
	if dot := strings.IndexByte(fnName, '.'); dot >= 0 {
		root := fnName[:dot]
		switch {
		case root == "builtins":
			for i := len(a.scopeFrames) - 1; i >= 0; i-- {
				f := a.scopeFrames[i]
				switch f.kind {
				case scopeLet, scopeRec:
					if f.bindings["builtins"] {
						return !f.stdBindings["builtins"]
					}
				case scopeLambda, scopeFormal:
					if f.bindings["builtins"] {
						return true
					}
				}
			}
			return false

		case root == "lib":
			for i := len(a.scopeFrames) - 1; i >= 0; i-- {
				f := a.scopeFrames[i]
				switch f.kind {
				case scopeLet, scopeRec:
					if f.bindings["lib"] {
						return !f.stdBindings["lib"]
					}
				case scopeFormal:
					if f.bindings["lib"] {
						return false
					}
				case scopeLambda:
					if f.bindings["lib"] {
						return !f.isTopLambda
					}
				case scopeWith:
					if f.withLit && f.bindings["lib"] {
						return true
					}
				}
			}
			return false

		case isLibSubmoduleRoot(root):
			for i := len(a.scopeFrames) - 1; i >= 0; i-- {
				f := a.scopeFrames[i]
				switch f.kind {
				case scopeLet, scopeRec:
					if f.bindings[root] {
						return !f.stdBindings[root]
					}
				case scopeFormal, scopeLambda:
					if f.bindings[root] {
						return true
					}
				case scopeWith:
					if f.withLit && f.bindings[root] {
						return true
					}
				}
			}
			return false

		default:
			return false
		}
	}

	// Bare / unqualified call name.
	name := fnName
	if isCallPackageFormalBuilder(name) {
		return false
	}
	isGlobal := isNixGlobalBuiltin(name)
	for i := len(a.scopeFrames) - 1; i >= 0; i-- {
		f := a.scopeFrames[i]
		switch f.kind {
		case scopeLet, scopeRec:
			if f.bindings[name] {
				return !f.stdBindings[name]
			}
		case scopeFormal, scopeLambda:
			if f.bindings[name] {
				return true
			}
		case scopeWith:
			if !isGlobal {
				if f.withLit && f.bindings[name] {
					return true
				}
				if isStandardLibOrBuiltinsNS(f.withNS) {
					return false
				}
			}
		}
	}
	return false
}

// matchCall matches a call expression to shortName and rejects calls whose callee is shadowed.
func (a *analyzer) matchCall(e nixparse.Expr, shortName string) (string, []nixparse.Expr, bool) {
	full, args, ok := matchCall(e, shortName)
	if !ok || a.isCallShadowed(full) {
		return "", nil, false
	}
	return full, args, true
}

// freeVars returns the set of free identifier names referenced by expr.
func freeVars(e nixparse.Expr) map[string]bool {
	out := make(map[string]bool)
	collectFreeVars(e, nil, out)
	return out
}

func collectFreeVars(e nixparse.Expr, bound map[string]bool, out map[string]bool) {
	if e == nil {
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
				collectFreeVars(p.Expr, bound, out)
			}
		}
	case *nixparse.PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				collectFreeVars(p.Expr, bound, out)
			}
		}
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			collectFreeVars(el, bound, out)
		}
	case *nixparse.AttrSetExpr:
		innerBound := bound
		if n.Rec || n.Legacy {
			innerBound = cloneSet(bound)
			addBindingNames(n.Bindings, innerBound)
		}
		collectBindingsFreeVars(n.Bindings, bound, innerBound, out)
	case *nixparse.LetExpr:
		innerBound := cloneSet(bound)
		addBindingNames(n.Bindings, innerBound)
		collectBindingsFreeVars(n.Bindings, bound, innerBound, out)
		collectFreeVars(n.Body, innerBound, out)
	case *nixparse.IfExpr:
		collectFreeVars(n.Cond, bound, out)
		collectFreeVars(n.Then, bound, out)
		collectFreeVars(n.Else, bound, out)
	case *nixparse.WithExpr:
		collectFreeVars(n.Namespace, bound, out)
		collectFreeVars(n.Body, bound, out)
	case *nixparse.AssertExpr:
		collectFreeVars(n.Cond, bound, out)
		collectFreeVars(n.Body, bound, out)
	case *nixparse.LambdaExpr:
		innerBound := cloneSet(bound)
		if n.Param != "" {
			innerBound[n.Param] = true
		}
		for _, f := range n.Formals {
			innerBound[f.Name] = true
		}
		// Formal defaults in Nix are evaluated in the scope containing all formals.
		for _, f := range n.Formals {
			if f.Default != nil {
				collectFreeVars(f.Default, innerBound, out)
			}
		}
		collectFreeVars(n.Body, innerBound, out)
	case *nixparse.AppExpr:
		collectFreeVars(n.Fn, bound, out)
		collectFreeVars(n.Arg, bound, out)
	case *nixparse.SelectExpr:
		collectFreeVars(n.Target, bound, out)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				collectFreeVars(seg.Dynamic, bound, out)
			}
		}
		if n.Default != nil {
			collectFreeVars(n.Default, bound, out)
		}
	case *nixparse.HasAttrExpr:
		collectFreeVars(n.Target, bound, out)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				collectFreeVars(seg.Dynamic, bound, out)
			}
		}
	case *nixparse.UnaryExpr:
		collectFreeVars(n.Expr, bound, out)
	case *nixparse.BinaryExpr:
		collectFreeVars(n.Left, bound, out)
		collectFreeVars(n.Right, bound, out)
	case *nixparse.ParenExpr:
		collectFreeVars(n.Expr, bound, out)
	}
}

func collectBindingsFreeVars(bindings []nixparse.Binding, outerBound, innerBound, out map[string]bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					collectFreeVars(seg.Dynamic, innerBound, out)
				}
			}
			collectFreeVars(nb.Value, innerBound, out)
		case *nixparse.InheritBinding:
			if nb.From != nil {
				collectFreeVars(nb.From, innerBound, out)
				for _, seg := range nb.Attrs {
					if seg.IsDynamic {
						collectFreeVars(seg.Dynamic, innerBound, out)
					}
				}
			} else {
				// Bare `inherit x y;` references x, y from OUTER scope!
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

func cloneSet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+4)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func usesIdent(e nixparse.Expr, name string) bool {
	return freeVars(e)[name]
}

// isAtomicOrSelect returns true if expr can be placed directly as a function argument
// without adding parentheses.
func isAtomicOrSelect(e nixparse.Expr) bool {
	switch e.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
		*nixparse.PathExpr, *nixparse.SearchPath, *nixparse.URIExpr,
		*nixparse.ListExpr, *nixparse.AttrSetExpr, *nixparse.ParenExpr:
		return true
	case *nixparse.SelectExpr:
		s := e.(*nixparse.SelectExpr)
		return s.Default == nil
	default:
		return false
	}
}

// formatAsArg returns the source slice of e, wrapped in parentheses if needed to be a function argument.
func formatAsArg(f *nixparse.File, e nixparse.Expr) string {
	s := f.Slice(e.GetSpan())
	if isAtomicOrSelect(e) {
		return s
	}
	return "(" + s + ")"
}

// formatAsEqOperand returns the source slice of e, wrapped in parentheses if needed on either side of == / !=.
func formatAsEqOperand(f *nixparse.File, e nixparse.Expr) string {
	s := f.Slice(e.GetSpan())
	switch e.(type) {
	case *nixparse.IfExpr, *nixparse.LetExpr, *nixparse.WithExpr, *nixparse.AssertExpr, *nixparse.LambdaExpr:
		return "(" + s + ")"
	case *nixparse.BinaryExpr:
		b := e.(*nixparse.BinaryExpr)
		switch b.Op {
		case nixparse.TokArrow, nixparse.TokOrOr, nixparse.TokAndAnd, nixparse.TokEq, nixparse.TokNeq:
			return "(" + s + ")"
		}
	}
	return s
}

func isEmptyList(e nixparse.Expr) bool {
	l, ok := nixparse.UnwrapParen(e).(*nixparse.ListExpr)
	return ok && len(l.Elems) == 0
}

func isEmptyAttrSet(e nixparse.Expr) bool {
	a, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	return ok && len(a.Bindings) == 0
}

func isEmptyString(e nixparse.Expr) bool {
	lit, static := nixparse.StaticString(e)
	return static && lit == ""
}

func isIntLitValue(e nixparse.Expr, val string) bool {
	i, ok := nixparse.UnwrapParen(e).(*nixparse.IntLit)
	return ok && i.Raw == val
}

func isNumericLit(e nixparse.Expr) bool {
	switch nixparse.UnwrapParen(e).(type) {
	case *nixparse.IntLit, *nixparse.FloatLit:
		return true
	default:
		return false
	}
}

func isIdentNamed(e nixparse.Expr, name string) bool {
	id, ok := nixparse.UnwrapParen(e).(*nixparse.Ident)
	return ok && id.Name == name
}
