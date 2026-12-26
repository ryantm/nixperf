package superopt

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type synthKind int

const (
	skUnknown synthKind = iota
	skInt
	skBool
	skString
	skListInt
	skListString
	skListAttr
	skListList
	skAttrSet
	skFn1
	skFn1List
	skFn1Str
	skFn2
	skFn2Cmp
	skPred1
	skPred2
	skLib
)

type synthVar struct {
	Name        string
	Kind        synthKind
	HasAttrKeys map[string]bool // keys tested via `x ? k` or `hasAttr "k" x` (generate mixed presence)
	SelectKeys  map[string]bool // keys selected via `x.k` (must be present on all elements unless also in HasAttrKeys)
	AttrValKind synthKind
	ElemOfList  string
	KeyOfAttr   string
	InKeysOf    string
	IndexOfList bool
}

func newSynthVar(name string) *synthVar {
	return &synthVar{
		Name:        name,
		HasAttrKeys: make(map[string]bool),
		SelectKeys:  make(map[string]bool),
	}
}

// SynthesizePrelude inspects a Nix expression's AST, infers free variables and their
// types/shapes from usage context (builtins, lib combinators, operators, attribute selects),
// and generates a self-contained `let ... in` prelude so `superopt -verify` can verify and
// benchmark arbitrary Nix expressions without a manual `-prelude`.
//
// Returns "" if the expression has no free variables or cannot be parsed.
func SynthesizePrelude(expr string) string {
	parsed := nixparse.ParseBytes("<synth>", []byte(expr))
	if len(parsed.Errors) > 0 || parsed.Root == nil {
		return ""
	}
	return SynthesizePreludeForAST(parsed.Root)
}

// SynthesizePreludeForAST generates a deterministic `let ... in` prelude for a parsed AST.
func SynthesizePreludeForAST(root nixparse.Expr) string {
	if root == nil {
		return ""
	}

	s := &synthesizer{
		vars: make(map[string]*synthVar),
	}
	// Step 1: Collect all free variables with exact lexical scope tracking.
	s.collectFreeVars(root, initialNixGlobals())
	if len(s.vars) == 0 {
		return ""
	}

	// Step 2: Infer types & attribute shapes from AST usage patterns.
	s.inferConstraints(root, initialNixGlobals(), map[string]paramRole{})

	// Step 3: Resolve linked constraints (e.g. `elem target xs`, `hasAttr k attrs`, `removeAttrs attrs ks`)
	// and apply variable-name heuristics for any remaining unknown variables.
	s.finalizeKinds()

	// Step 4: Emit deterministic `let ... in` prelude.
	return s.emitPrelude()
}

type paramRole struct {
	targetVar string // free list/attrset variable this lambda parameter draws from
	isAttrKey bool   // true if param is a key of targetVar (e.g. `k` in `mapAttrs (k: v: ...)` or `map (k: ...) (attrNames s)`)
	isAttrVal bool   // true if param is a value of targetVar (e.g. `v` in `mapAttrs (k: v: ...)`)
	isListEl  bool   // true if param is an element of list targetVar
}

type synthesizer struct {
	vars map[string]*synthVar
}

func initialNixGlobals() map[string]bool {
	return map[string]bool{
		"builtins":     true,
		"true":         true,
		"false":        true,
		"null":         true,
		"map":          true,
		"filter":       true,
		"toString":     true,
		"import":       true,
		"throw":        true,
		"abort":        true,
		"derivation":   true,
		"baseNameOf":   true,
		"dirOf":        true,
		"removeAttrs":  true,
		"isNull":       true,
		"fetchTarball": true,
		"scopedImport": true,
		"placeholder":  true,
	}
}

func (s *synthesizer) getVar(name string) *synthVar {
	return s.vars[name]
}

func (s *synthesizer) setKind(v *synthVar, k synthKind) {
	if v == nil || k == skUnknown || v.Kind == skLib {
		return
	}
	// Allow refining a generic list (skListInt) to a more specific list kind (skListAttr, skListString, skListList).
	if v.Kind == skUnknown {
		v.Kind = k
		return
	}
	if v.Kind == skListInt && (k == skListAttr || k == skListString || k == skListList) {
		v.Kind = k
		return
	}
	if v.Kind == skFn1 && (k == skFn1List || k == skFn1Str || k == skPred1) {
		v.Kind = k
		return
	}
	if v.Kind == skFn2 && (k == skFn2Cmp || k == skPred2) {
		v.Kind = k
		return
	}
}

func (s *synthesizer) collectFreeVars(e nixparse.Expr, bound map[string]bool) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *nixparse.Ident:
		if !bound[n.Name] {
			if _, ok := s.vars[n.Name]; !ok {
				v := newSynthVar(n.Name)
				if n.Name == "lib" {
					v.Kind = skLib
				}
				s.vars[n.Name] = v
			}
		}
	case *nixparse.ParenExpr:
		s.collectFreeVars(n.Expr, bound)
	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				s.collectFreeVars(p.Expr, bound)
			}
		}
	case *nixparse.PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				s.collectFreeVars(p.Expr, bound)
			}
		}
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			s.collectFreeVars(el, bound)
		}
	case *nixparse.AppExpr:
		s.collectFreeVars(n.Fn, bound)
		s.collectFreeVars(n.Arg, bound)
	case *nixparse.BinaryExpr:
		s.collectFreeVars(n.Left, bound)
		s.collectFreeVars(n.Right, bound)
	case *nixparse.UnaryExpr:
		s.collectFreeVars(n.Expr, bound)
	case *nixparse.IfExpr:
		s.collectFreeVars(n.Cond, bound)
		s.collectFreeVars(n.Then, bound)
		s.collectFreeVars(n.Else, bound)
	case *nixparse.SelectExpr:
		s.collectFreeVars(n.Target, bound)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				s.collectFreeVars(seg.Dynamic, bound)
			}
		}
		if n.Default != nil {
			s.collectFreeVars(n.Default, bound)
		}
	case *nixparse.HasAttrExpr:
		s.collectFreeVars(n.Target, bound)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				s.collectFreeVars(seg.Dynamic, bound)
			}
		}
	case *nixparse.AssertExpr:
		s.collectFreeVars(n.Cond, bound)
		s.collectFreeVars(n.Body, bound)
	case *nixparse.WithExpr:
		s.collectFreeVars(n.Namespace, bound)
		s.collectFreeVars(n.Body, bound)
	case *nixparse.LambdaExpr:
		next := copyShadow(bound)
		if n.Param != "" {
			next[n.Param] = true
		}
		for _, fm := range n.Formals {
			next[fm.Name] = true
		}
		for _, fm := range n.Formals {
			if fm.Default != nil {
				s.collectFreeVars(fm.Default, next)
			}
		}
		s.collectFreeVars(n.Body, next)
	case *nixparse.LetExpr:
		next := copyShadow(bound)
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
					next[nb.Path[0].Static] = true
				}
			case *nixparse.InheritBinding:
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic {
						next[seg.Static] = true
					}
				}
			}
		}
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				for _, seg := range nb.Path {
					if seg.IsDynamic {
						s.collectFreeVars(seg.Dynamic, next)
					}
				}
				s.collectFreeVars(nb.Value, next)
			case *nixparse.InheritBinding:
				if nb.From != nil {
					s.collectFreeVars(nb.From, next)
				} else {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic && !bound[seg.Static] {
							if _, ok := s.vars[seg.Static]; !ok {
								v := newSynthVar(seg.Static)
								if seg.Static == "lib" {
									v.Kind = skLib
								}
								s.vars[seg.Static] = v
							}
						}
					}
				}
			}
		}
		s.collectFreeVars(n.Body, next)
	case *nixparse.AttrSetExpr:
		next := bound
		if n.Rec {
			next = copyShadow(bound)
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
						next[nb.Path[0].Static] = true
					}
				case *nixparse.InheritBinding:
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic {
							next[seg.Static] = true
						}
					}
				}
			}
		}
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				for _, seg := range nb.Path {
					if seg.IsDynamic {
						s.collectFreeVars(seg.Dynamic, next)
					}
				}
				s.collectFreeVars(nb.Value, next)
			case *nixparse.InheritBinding:
				if nb.From != nil {
					s.collectFreeVars(nb.From, next)
				} else {
					for _, seg := range nb.Attrs {
						if !seg.IsDynamic && !bound[seg.Static] {
							if _, ok := s.vars[seg.Static]; !ok {
								v := newSynthVar(seg.Static)
								if seg.Static == "lib" {
									v.Kind = skLib
								}
								s.vars[seg.Static] = v
							}
						}
					}
				}
			}
		}
	}
}

func (s *synthesizer) freeIdentVar(e nixparse.Expr, bound map[string]bool) *synthVar {
	if id, ok := nixparse.UnwrapParen(e).(*nixparse.Ident); ok && !bound[id.Name] {
		return s.getVar(id.Name)
	}
	return nil
}

// underlyingListVar traces through list-preserving combinators (filter, reverseList, unique,
// sort, tail) to find the root free list variable whose element shape is being inspected.
func (s *synthesizer) underlyingListVar(e nixparse.Expr, bound map[string]bool) *synthVar {
	e = nixparse.UnwrapParen(e)
	if v := s.freeIdentVar(e, bound); v != nil {
		return v
	}
	if app, ok := e.(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(app)
		if path, ok := nixparse.StaticCallPath(fn); ok {
			switch canonicalSynthFn(path) {
			case "filter", "sort":
				if len(args) == 2 {
					return s.underlyingListVar(args[1], bound)
				}
			case "reverseList", "unique", "tail":
				if len(args) == 1 {
					return s.underlyingListVar(args[0], bound)
				}
			}
		}
	}
	return nil
}

// underlyingAttrNamesTarget checks if `e` is `builtins.attrNames s` (or `lib.attrNames s`)
// and returns the free variable `s` if so.
func (s *synthesizer) underlyingAttrNamesTarget(e nixparse.Expr, bound map[string]bool) *synthVar {
	e = nixparse.UnwrapParen(e)
	if app, ok := e.(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(app)
		if path, ok := nixparse.StaticCallPath(fn); ok && canonicalSynthFn(path) == "attrNames" && len(args) == 1 {
			return s.freeIdentVar(args[0], bound)
		}
	}
	return nil
}

func canonicalSynthFn(path string) string {
	parts := strings.Split(path, ".")
	return parts[len(parts)-1]
}

func copyRoles(m map[string]paramRole) map[string]paramRole {
	out := make(map[string]paramRole, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *synthesizer) inferConstraints(e nixparse.Expr, bound map[string]bool, roles map[string]paramRole) {
	if e == nil {
		return
	}
	e = nixparse.UnwrapParen(e)

	switch n := e.(type) {
	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		if path, ok := nixparse.StaticCallPath(fn); ok {
			rootSeg := path
			if idx := strings.IndexByte(path, '.'); idx >= 0 {
				rootSeg = path[:idx]
			}
			// Check if it's a known builtin/lib call (not a free user function variable).
			if rootSeg == "builtins" || rootSeg == "lib" || bound[rootSeg] {
				s.inferBuiltinCall(canonicalSynthFn(path), args, bound, roles)
				return
			}
		}
		// General function application: if fn is a free var, infer function arity.
		if fv := s.freeIdentVar(fn, bound); fv != nil {
			if len(args) >= 2 {
				s.setKind(fv, skFn2)
			} else {
				s.setKind(fv, skFn1)
			}
		}
		s.inferConstraints(fn, bound, roles)
		for _, a := range args {
			s.inferConstraints(a, bound, roles)
		}

	case *nixparse.BinaryExpr:
		s.inferBinary(n, bound, roles)
		s.inferConstraints(n.Left, bound, roles)
		s.inferConstraints(n.Right, bound, roles)

	case *nixparse.UnaryExpr:
		if n.Op == nixparse.TokNot {
			s.setKind(s.freeIdentVar(n.Expr, bound), skBool)
		} else if n.Op == nixparse.TokMinus {
			s.setKind(s.freeIdentVar(n.Expr, bound), skInt)
		}
		s.inferConstraints(n.Expr, bound, roles)

	case *nixparse.IfExpr:
		s.setKind(s.freeIdentVar(n.Cond, bound), skBool)
		s.inferConstraints(n.Cond, bound, roles)
		s.inferConstraints(n.Then, bound, roles)
		s.inferConstraints(n.Else, bound, roles)

	case *nixparse.SelectExpr:
		s.inferSelect(n, bound, roles)
		s.inferConstraints(n.Target, bound, roles)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				s.setKind(s.freeIdentVar(seg.Dynamic, bound), skString)
				if tgt := s.freeIdentVar(n.Target, bound); tgt != nil {
					if dynV := s.freeIdentVar(seg.Dynamic, bound); dynV != nil {
						dynV.KeyOfAttr = tgt.Name
					}
				}
				s.inferConstraints(seg.Dynamic, bound, roles)
			}
		}
		if n.Default != nil {
			s.inferConstraints(n.Default, bound, roles)
		}

	case *nixparse.HasAttrExpr:
		s.inferHasAttr(n, bound, roles)
		s.inferConstraints(n.Target, bound, roles)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				s.setKind(s.freeIdentVar(seg.Dynamic, bound), skString)
				s.inferConstraints(seg.Dynamic, bound, roles)
			}
		}

	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			s.inferConstraints(el, bound, roles)
		}

	case *nixparse.LambdaExpr:
		next := copyShadow(bound)
		nextRoles := copyRoles(roles)
		if n.Param != "" {
			next[n.Param] = true
			delete(nextRoles, n.Param)
		}
		for _, fm := range n.Formals {
			next[fm.Name] = true
			delete(nextRoles, fm.Name)
		}
		for _, fm := range n.Formals {
			if fm.Default != nil {
				s.inferConstraints(fm.Default, next, nextRoles)
			}
		}
		s.inferConstraints(n.Body, next, nextRoles)

	case *nixparse.LetExpr:
		next := copyShadow(bound)
		nextRoles := copyRoles(roles)
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
					next[nb.Path[0].Static] = true
					delete(nextRoles, nb.Path[0].Static)
				}
			case *nixparse.InheritBinding:
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic {
						next[seg.Static] = true
						delete(nextRoles, seg.Static)
					}
				}
			}
		}
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				s.inferConstraints(nb.Value, next, nextRoles)
			case *nixparse.InheritBinding:
				if nb.From != nil {
					s.inferConstraints(nb.From, next, nextRoles)
				}
			}
		}
		s.inferConstraints(n.Body, next, nextRoles)

	case *nixparse.AttrSetExpr:
		next := bound
		if n.Rec {
			next = copyShadow(bound)
			for _, b := range n.Bindings {
				if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
					next[ab.Path[0].Static] = true
				}
			}
		}
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				s.inferConstraints(nb.Value, next, roles)
			case *nixparse.InheritBinding:
				if nb.From != nil {
					s.inferConstraints(nb.From, next, roles)
				}
			}
		}

	case *nixparse.WithExpr:
		s.setKind(s.freeIdentVar(n.Namespace, bound), skAttrSet)
		s.inferConstraints(n.Namespace, bound, roles)
		s.inferConstraints(n.Body, bound, roles)

	case *nixparse.AssertExpr:
		s.setKind(s.freeIdentVar(n.Cond, bound), skBool)
		s.inferConstraints(n.Cond, bound, roles)
		s.inferConstraints(n.Body, bound, roles)
	}
}

func (s *synthesizer) inferSelect(n *nixparse.SelectExpr, bound map[string]bool, roles map[string]paramRole) {
	if len(n.Path) == 0 {
		return
	}
	firstKey := ""
	if !n.Path[0].IsDynamic {
		firstKey = n.Path[0].Static
	}
	if fv := s.freeIdentVar(n.Target, bound); fv != nil {
		s.setKind(fv, skAttrSet)
		if firstKey != "" {
			fv.SelectKeys[firstKey] = true
		}
		return
	}
	if id, ok := nixparse.UnwrapParen(n.Target).(*nixparse.Ident); ok {
		if role, ok := roles[id.Name]; ok {
			if tgt := s.getVar(role.targetVar); tgt != nil {
				if role.isListEl {
					s.setKind(tgt, skListAttr)
					if firstKey != "" {
						tgt.SelectKeys[firstKey] = true
					}
				} else if role.isAttrVal {
					tgt.AttrValKind = skAttrSet
				}
			}
		}
	}
}

func (s *synthesizer) inferHasAttr(n *nixparse.HasAttrExpr, bound map[string]bool, roles map[string]paramRole) {
	if len(n.Path) == 0 {
		return
	}
	firstKey := ""
	if !n.Path[0].IsDynamic {
		firstKey = n.Path[0].Static
	}
	if fv := s.freeIdentVar(n.Target, bound); fv != nil {
		s.setKind(fv, skAttrSet)
		if firstKey != "" {
			fv.HasAttrKeys[firstKey] = true
		}
		return
	}
	if id, ok := nixparse.UnwrapParen(n.Target).(*nixparse.Ident); ok {
		if role, ok := roles[id.Name]; ok && role.isListEl {
			if tgt := s.getVar(role.targetVar); tgt != nil {
				s.setKind(tgt, skListAttr)
				if firstKey != "" {
					tgt.HasAttrKeys[firstKey] = true
				}
			}
		}
	}
}

func (s *synthesizer) inferBinary(n *nixparse.BinaryExpr, bound map[string]bool, roles map[string]paramRole) {
	lv := s.freeIdentVar(n.Left, bound)
	rv := s.freeIdentVar(n.Right, bound)

	switch n.Op {
	case nixparse.TokConcat:
		s.setKind(lv, skListInt)
		s.setKind(rv, skListInt)
	case nixparse.TokUpdate:
		s.setKind(lv, skAttrSet)
		s.setKind(rv, skAttrSet)
	case nixparse.TokAndAnd, nixparse.TokOrOr, nixparse.TokArrow:
		s.setKind(lv, skBool)
		s.setKind(rv, skBool)
	case nixparse.TokMinus, nixparse.TokStar, nixparse.TokSlash:
		s.setKind(lv, skInt)
		s.setKind(rv, skInt)
	case nixparse.TokPlus:
		if isStaticStringExpr(n.Left) || isStaticStringExpr(n.Right) {
			s.setKind(lv, skString)
			s.setKind(rv, skString)
			s.noteParamString(n.Left, roles)
			s.noteParamString(n.Right, roles)
		} else {
			s.setKind(lv, skInt)
			s.setKind(rv, skInt)
		}
	case nixparse.TokLt, nixparse.TokLeq, nixparse.TokGt, nixparse.TokGeq:
		if isStaticStringExpr(n.Left) || isStaticStringExpr(n.Right) {
			s.setKind(lv, skString)
			s.setKind(rv, skString)
		} else {
			s.setKind(lv, skInt)
			s.setKind(rv, skInt)
		}
	case nixparse.TokEq, nixparse.TokNeq:
		if isStaticStringExpr(n.Left) {
			s.setKind(rv, skString)
			s.noteParamString(n.Right, roles)
		} else if isStaticStringExpr(n.Right) {
			s.setKind(lv, skString)
			s.noteParamString(n.Left, roles)
		} else if isIntExpr(n.Left) {
			s.setKind(rv, skInt)
		} else if isIntExpr(n.Right) {
			s.setKind(lv, skInt)
		}
	}
}

func (s *synthesizer) noteParamString(e nixparse.Expr, roles map[string]paramRole) {
	if id, ok := nixparse.UnwrapParen(e).(*nixparse.Ident); ok {
		if role, ok := roles[id.Name]; ok && role.isListEl {
			if tgt := s.getVar(role.targetVar); tgt != nil {
				s.setKind(tgt, skListString)
			}
		}
	}
}

func (s *synthesizer) inferBuiltinCall(fn string, args []nixparse.Expr, bound map[string]bool, roles map[string]paramRole) {
	// Helper to walk a 1-arg lambda with a paramRole attached.
	walkLam1 := func(lamExpr nixparse.Expr, role paramRole) bool {
		lam, ok := nixparse.UnwrapParen(lamExpr).(*nixparse.LambdaExpr)
		if !ok || lam.HasFormals || lam.Param == "" {
			return false
		}
		nextB := copyShadow(bound)
		nextB[lam.Param] = true
		nextR := copyRoles(roles)
		nextR[lam.Param] = role
		s.inferConstraints(lam.Body, nextB, nextR)
		return true
	}
	walkLam2 := func(lamExpr nixparse.Expr, r1, r2 paramRole) bool {
		l1, ok := nixparse.UnwrapParen(lamExpr).(*nixparse.LambdaExpr)
		if !ok || l1.HasFormals || l1.Param == "" {
			return false
		}
		l2, ok := nixparse.UnwrapParen(l1.Body).(*nixparse.LambdaExpr)
		if !ok || l2.HasFormals || l2.Param == "" {
			return false
		}
		nextB := copyShadow(bound)
		nextB[l1.Param] = true
		nextB[l2.Param] = true
		nextR := copyRoles(roles)
		nextR[l1.Param] = r1
		nextR[l2.Param] = r2
		s.inferConstraints(l2.Body, nextB, nextR)
		return true
	}

	switch fn {
	case "map":
		if len(args) == 2 {
			listV := s.underlyingListVar(args[1], bound)
			if listV != nil {
				s.setKind(listV, skListInt)
			}
			attrTarget := s.underlyingAttrNamesTarget(args[1], bound)
			if attrTarget != nil {
				s.setKind(attrTarget, skAttrSet)
			}
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn1)
			} else if attrTarget != nil && walkLam1(args[0], paramRole{targetVar: attrTarget.Name, isAttrKey: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			} else if listV != nil && walkLam1(args[0], paramRole{targetVar: listV.Name, isListEl: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			}
		}

	case "filter", "any", "all", "count":
		if len(args) == 2 {
			listV := s.underlyingListVar(args[1], bound)
			if listV != nil {
				s.setKind(listV, skListInt)
			}
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skPred1)
			} else if listV != nil && walkLam1(args[0], paramRole{targetVar: listV.Name, isListEl: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			}
		}

	case "concatMap":
		if len(args) == 2 {
			listV := s.underlyingListVar(args[1], bound)
			if listV != nil {
				s.setKind(listV, skListInt)
			}
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn1List)
			} else if listV != nil && walkLam1(args[0], paramRole{targetVar: listV.Name, isListEl: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			}
		}

	case "concatLists", "flatten":
		if len(args) == 1 {
			if lv := s.freeIdentVar(args[0], bound); lv != nil {
				s.setKind(lv, skListList)
			}
		}

	case "head", "tail", "length", "reverseList", "unique":
		if len(args) == 1 {
			if lv := s.freeIdentVar(args[0], bound); lv != nil {
				s.setKind(lv, skListInt)
			}
		}

	case "elemAt":
		if len(args) == 2 {
			if lv := s.freeIdentVar(args[0], bound); lv != nil {
				s.setKind(lv, skListInt)
			}
			if iv := s.freeIdentVar(args[1], bound); iv != nil {
				s.setKind(iv, skInt)
				iv.IndexOfList = true
			}
		}

	case "catAttrs":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skString)
			if lv := s.underlyingListVar(args[1], bound); lv != nil {
				s.setKind(lv, skListAttr)
				if k, ok := staticStringVal(args[0]); ok {
					lv.HasAttrKeys[k] = true
					lv.SelectKeys[k] = true
				}
			}
		}

	case "elem":
		if len(args) == 2 {
			listV := s.underlyingListVar(args[1], bound)
			attrTgt := s.underlyingAttrNamesTarget(args[1], bound)
			if listV != nil {
				s.setKind(listV, skListInt)
				if isStaticStringExpr(args[0]) {
					s.setKind(listV, skListString)
				} else if id, ok := nixparse.UnwrapParen(args[0]).(*nixparse.Ident); ok {
					if role, ok := roles[id.Name]; ok && role.isAttrKey {
						s.setKind(listV, skListString)
						listV.InKeysOf = role.targetVar
					}
				}
			}
			if attrTgt != nil {
				s.setKind(attrTgt, skAttrSet)
				if k, ok := staticStringVal(args[0]); ok {
					attrTgt.SelectKeys[k] = true
				}
				if xv := s.freeIdentVar(args[0], bound); xv != nil {
					s.setKind(xv, skString)
					xv.KeyOfAttr = attrTgt.Name
				}
			} else if xv := s.freeIdentVar(args[0], bound); xv != nil && listV != nil {
				xv.ElemOfList = listV.Name
			}
		}

	case "sort":
		if len(args) == 2 {
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn2Cmp)
			}
			if lv := s.underlyingListVar(args[1], bound); lv != nil {
				s.setKind(lv, skListInt)
			}
		}

	case "concatStringsSep":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skString)
			if lv := s.freeIdentVar(args[1], bound); lv != nil {
				s.setKind(lv, skListString)
			}
		}

	case "concatMapStrings":
		if len(args) == 2 {
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn1Str)
			}
			if lv := s.underlyingListVar(args[1], bound); lv != nil {
				s.setKind(lv, skListInt)
				if walkLam1(args[0], paramRole{targetVar: lv.Name, isListEl: true}) {
					s.inferConstraints(args[1], bound, roles)
					return
				}
			}
		}

	case "concatMapStringsSep":
		if len(args) == 3 {
			s.setKind(s.freeIdentVar(args[0], bound), skString)
			if fv := s.freeIdentVar(args[1], bound); fv != nil {
				s.setKind(fv, skFn1Str)
			}
			if lv := s.underlyingListVar(args[2], bound); lv != nil {
				s.setKind(lv, skListInt)
				if walkLam1(args[1], paramRole{targetVar: lv.Name, isListEl: true}) {
					s.inferConstraints(args[0], bound, roles)
					s.inferConstraints(args[2], bound, roles)
					return
				}
			}
		}

	case "foldl'", "foldl", "foldr":
		if len(args) == 3 {
			lv := s.underlyingListVar(args[2], bound)
			if lv != nil {
				s.setKind(lv, skListInt)
				if isStaticStringExpr(args[1]) {
					s.setKind(lv, skListString)
				} else if as, ok := nixparse.UnwrapParen(args[1]).(*nixparse.AttrSetExpr); ok && len(as.Bindings) == 0 {
					s.setKind(lv, skListAttr)
				}
				var r1, r2 paramRole
				if fn == "foldr" {
					r1 = paramRole{targetVar: lv.Name, isListEl: true}
				} else {
					r2 = paramRole{targetVar: lv.Name, isListEl: true}
				}
				if walkLam2(args[0], r1, r2) {
					s.inferConstraints(args[1], bound, roles)
					s.inferConstraints(args[2], bound, roles)
					return
				}
			}
		}

	case "mergeAttrsList":
		if len(args) == 1 {
			if lv := s.freeIdentVar(args[0], bound); lv != nil {
				s.setKind(lv, skListAttr)
			}
		}

	case "attrNames", "attrValues":
		if len(args) == 1 {
			s.setKind(s.freeIdentVar(args[0], bound), skAttrSet)
		}

	case "hasAttr":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skString)
			if sv := s.freeIdentVar(args[1], bound); sv != nil {
				s.setKind(sv, skAttrSet)
				if k, ok := staticStringVal(args[0]); ok {
					sv.HasAttrKeys[k] = true
				}
				if kv := s.freeIdentVar(args[0], bound); kv != nil {
					kv.KeyOfAttr = sv.Name
				}
			} else if id, ok := nixparse.UnwrapParen(args[1]).(*nixparse.Ident); ok {
				if role, ok := roles[id.Name]; ok && role.isListEl {
					if tgt := s.getVar(role.targetVar); tgt != nil {
						s.setKind(tgt, skListAttr)
						if k, ok := staticStringVal(args[0]); ok {
							tgt.HasAttrKeys[k] = true
						}
					}
				}
			}
		}

	case "mapAttrs", "mapAttrsToList":
		if len(args) == 2 {
			sv := s.freeIdentVar(args[1], bound)
			s.setKind(sv, skAttrSet)
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn2)
			} else if sv != nil && walkLam2(args[0], paramRole{targetVar: sv.Name, isAttrKey: true}, paramRole{targetVar: sv.Name, isAttrVal: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			}
		}

	case "filterAttrs":
		if len(args) == 2 {
			sv := s.freeIdentVar(args[1], bound)
			s.setKind(sv, skAttrSet)
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skPred2)
			} else if sv != nil && walkLam2(args[0], paramRole{targetVar: sv.Name, isAttrKey: true}, paramRole{targetVar: sv.Name, isAttrVal: true}) {
				s.inferConstraints(args[1], bound, roles)
				return
			}
		}

	case "intersectAttrs":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skAttrSet)
			s.setKind(s.freeIdentVar(args[1], bound), skAttrSet)
		}

	case "removeAttrs":
		if len(args) == 2 {
			sv := s.freeIdentVar(args[0], bound)
			s.setKind(sv, skAttrSet)
			if kv := s.freeIdentVar(args[1], bound); kv != nil {
				s.setKind(kv, skListString)
				if sv != nil {
					kv.InKeysOf = sv.Name
				}
			}
		}

	case "genList":
		if len(args) == 2 {
			if fv := s.freeIdentVar(args[0], bound); fv != nil {
				s.setKind(fv, skFn1)
			}
			s.setKind(s.freeIdentVar(args[1], bound), skInt)
		}

	case "optional":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skBool)
		}

	case "optionals":
		if len(args) == 2 {
			s.setKind(s.freeIdentVar(args[0], bound), skBool)
			s.setKind(s.freeIdentVar(args[1], bound), skListInt)
		}

	case "pipe":
		if len(args) == 2 {
			// Inspect first stage of `lib.pipe x [ stage1 ... ]` to infer x's kind!
			if listLit, ok := nixparse.UnwrapParen(args[1]).(*nixparse.ListExpr); ok && len(listLit.Elems) > 0 {
				s.inferPipeInput(args[0], listLit.Elems[0], bound)
			}
		}
	}

	for _, a := range args {
		s.inferConstraints(a, bound, roles)
	}
}

func (s *synthesizer) inferPipeInput(input nixparse.Expr, firstStage nixparse.Expr, bound map[string]bool) {
	v := s.freeIdentVar(input, bound)
	if v == nil {
		return
	}
	stage := nixparse.UnwrapParen(firstStage)
	var fnName string
	if path, ok := nixparse.StaticCallPath(stage); ok {
		fnName = canonicalSynthFn(path)
	} else if app, ok := stage.(*nixparse.AppExpr); ok {
		fn, _ := nixparse.FlattenApp(app)
		if path, ok := nixparse.StaticCallPath(fn); ok {
			fnName = canonicalSynthFn(path)
		}
	}
	switch fnName {
	case "map", "filter", "concatMap", "reverseList", "unique", "sort", "length", "head", "tail", "elem", "any", "all":
		s.setKind(v, skListInt)
	case "concatLists", "flatten":
		s.setKind(v, skListList)
	case "catAttrs", "mergeAttrsList":
		s.setKind(v, skListAttr)
	case "attrNames", "attrValues", "mapAttrs", "filterAttrs", "mapAttrsToList", "intersectAttrs", "removeAttrs":
		s.setKind(v, skAttrSet)
	}
}

func (s *synthesizer) finalizeKinds() {
	// Resolve cross-variable links (e.g. `elem target xs`).
	for _, v := range s.vars {
		if v.Kind == skUnknown && v.ElemOfList != "" {
			if lv := s.getVar(v.ElemOfList); lv != nil {
				switch lv.Kind {
				case skListString:
					v.Kind = skString
				case skListAttr:
					v.Kind = skAttrSet
				case skListList:
					v.Kind = skListInt
				default:
					v.Kind = skInt
				}
			}
		}
	}
	// Apply clean name heuristics ONLY for variables still skUnknown.
	for _, v := range s.vars {
		if v.Kind != skUnknown {
			continue
		}
		lower := strings.ToLower(v.Name)
		switch lower {
		case "xs", "ys", "zs", "list", "items", "elems", "nums":
			v.Kind = skListInt
		case "objs", "records", "entries", "pkgs":
			v.Kind = skListAttr
		case "xss", "lists", "chunks":
			v.Kind = skListList
		case "strs", "strings", "names", "keys", "dropkeys":
			v.Kind = skListString
		case "attrs", "set", "s", "t", "mask", "cfg", "config", "env":
			v.Kind = skAttrSet
		case "str", "name", "key", "sep", "prefix", "suffix":
			v.Kind = skString
		case "cond", "flag", "ok", "enabled":
			v.Kind = skBool
		default:
			v.Kind = skInt
		}
	}
}

func (s *synthesizer) emitPrelude() string {
	names := make([]string, 0, len(s.vars))
	for name := range s.vars {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	b.WriteString("let\n")
	attrIdx := 0
	for _, name := range names {
		v := s.vars[name]
		val := s.synthValue(v, attrIdx)
		if v.Kind == skAttrSet {
			attrIdx++
		}
		fmt.Fprintf(&b, "  %s = %s;\n", name, val)
	}
	b.WriteString("in")
	return b.String()
}

func (s *synthesizer) synthValue(v *synthVar, attrIdx int) string {
	switch v.Kind {
	case skLib:
		return standardLibShim
	case skInt:
		if v.IndexOfList {
			return "3"
		}
		return "10"
	case skBool:
		return "true"
	case skString:
		if v.KeyOfAttr != "" {
			return `"k4"`
		}
		if v.ElemOfList != "" {
			return `"s4"`
		}
		return `"k4"`
	case skListInt:
		return "builtins.genList (i: i) 64"
	case skListString:
		if v.InKeysOf != "" {
			return `[ "k0" "k2" "k4" "k6" ]`
		}
		return `builtins.genList (i: "s${builtins.toString i}") 64`
	case skListList:
		return "builtins.genList (i: [ i (i + 1) ]) 32"
	case skListAttr:
		return synthListOfAttrs(v)
	case skAttrSet:
		return synthAttrSet(v, attrIdx)
	case skFn1:
		return "(x: x)"
	case skFn1List:
		return "(x: [ x ])"
	case skFn1Str:
		return "(x: builtins.toString x)"
	case skFn2:
		return "(a: b: b)"
	case skFn2Cmp:
		return "(a: b: a < b)"
	case skPred1:
		return "(x: true)"
	case skPred2:
		return "(k: v: true)"
	default:
		return "10"
	}
}

func synthListOfAttrs(v *synthVar) string {
	// Keys in HasAttrKeys are tested with `x ? k`, so we generate a MIXED list where
	// even elements have them and odd elements omit them (exercising both branches!).
	// Keys ONLY in SelectKeys (never tested with `?`) must exist on ALL elements so
	// unguarded `x.k` never throws a missing-attribute error!
	var optKeys, reqKeys []string
	for k := range v.HasAttrKeys {
		optKeys = append(optKeys, k)
	}
	for k := range v.SelectKeys {
		if !v.HasAttrKeys[k] {
			reqKeys = append(reqKeys, k)
		}
	}
	sort.Strings(optKeys)
	sort.Strings(reqKeys)

	if len(optKeys) == 0 && len(reqKeys) == 0 {
		return "builtins.genList (i: if i - (i / 2) * 2 == 0 then { foo = i; bar = i + 1; } else { bar = i; }) 64"
	}

	buildRecord := func(keys []string, fallbackKey string) string {
		var fields []string
		for idx, k := range keys {
			if idx == 0 {
				fields = append(fields, fmt.Sprintf("%s = i;", formatSynthKey(k)))
			} else {
				fields = append(fields, fmt.Sprintf("%s = i + %d;", formatSynthKey(k), idx))
			}
		}
		if fallbackKey != "" {
			fields = append(fields, fmt.Sprintf("%s = i + 1;", formatSynthKey(fallbackKey)))
		}
		return "{ " + strings.Join(fields, " ") + " }"
	}

	fallback := "bar"
	if v.HasAttrKeys["bar"] || v.SelectKeys["bar"] {
		fallback = "other"
	}
	if len(optKeys) == 0 {
		// All keys are unconditionally selected -> include them on every element.
		return fmt.Sprintf("builtins.genList (i: %s) 64", buildRecord(reqKeys, fallback))
	}
	allKeys := append(append([]string{}, reqKeys...), optKeys...)
	sort.Strings(allKeys)
	evenRec := buildRecord(allKeys, fallback)
	oddRec := buildRecord(reqKeys, fallback)
	return fmt.Sprintf("builtins.genList (i: if i - (i / 2) * 2 == 0 then %s else %s) 64", evenRec, oddRec)
}

func synthAttrSet(v *synthVar, attrIdx int) string {
	n := 32
	if attrIdx%2 == 1 {
		n = 16
	}
	valExpr := "i"
	switch v.AttrValKind {
	case skAttrSet:
		valExpr = "{ v = i; }"
	case skString:
		valExpr = `"v${builtins.toString i}"`
	case skBool:
		valExpr = "(i - (i / 2) * 2 == 0)"
	}
	base := fmt.Sprintf(`builtins.listToAttrs (builtins.genList (i: { name = "k${builtins.toString i}"; value = %s; }) %d)`, valExpr, n)

	// Merge any explicitly accessed static keys (e.g. `attrs.foo` or `builtins.elem "b" (builtins.attrNames attrs)`).
	extraSet := make(map[string]bool)
	for k := range v.SelectKeys {
		extraSet[k] = true
	}
	for k := range v.HasAttrKeys {
		extraSet[k] = true
	}
	if len(extraSet) == 0 {
		return base
	}
	extras := make([]string, 0, len(extraSet))
	for k := range extraSet {
		extras = append(extras, k)
	}
	sort.Strings(extras)
	var fields []string
	for idx, k := range extras {
		fields = append(fields, fmt.Sprintf("%s = %d;", formatSynthKey(k), idx+1))
	}
	return fmt.Sprintf("(%s) // { %s }", base, strings.Join(fields, " "))
}

func formatSynthKey(k string) string {
	if len(k) == 0 {
		return `""`
	}
	valid := true
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			valid = false
			break
		}
		if i > 0 && !isLetter && !isDigit && c != '-' && c != '\'' {
			valid = false
			break
		}
	}
	switch k {
	case "assert", "else", "if", "in", "inherit", "let", "or", "rec", "then", "with":
		valid = false
	}
	if valid {
		return k
	}
	return fmt.Sprintf("%q", k)
}

func staticStringVal(e nixparse.Expr) (string, bool) {
	if se, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr); ok && !se.Indented {
		return se.StaticString()
	}
	return "", false
}

func isStaticStringExpr(e nixparse.Expr) bool {
	_, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	return ok
}

func isIntExpr(e nixparse.Expr) bool {
	_, ok := nixparse.UnwrapParen(e).(*nixparse.IntLit)
	return ok
}

const standardLibShim = `let
    reverseList = xs: let n = builtins.length xs; in builtins.genList (i: builtins.elemAt xs (n - 1 - i)) n;
    unique = xs: builtins.foldl' (acc: x: if builtins.elem x acc then acc else acc ++ [ x ]) [ ] xs;
    optional = c: v: if c then [ v ] else [ ];
    optionals = c: xs: if c then xs else [ ];
    filterAttrs = pred: set: builtins.listToAttrs (builtins.concatMap (n: if pred n set.${n} then [ { name = n; value = set.${n}; } ] else [ ]) (builtins.attrNames set));
    flatten = x: if builtins.isList x then builtins.concatMap flatten x else [ x ];
    mergeAttrsList = builtins.foldl' (a: b: a // b) { };
    foldr = op: nul: list: let len = builtins.length list; fold' = n: if n == len then nul else op (builtins.elemAt list n) (fold' (n + 1)); in fold' 0;
    foldl = op: nul: list: let f = n: if n < 0 then nul else op (f (n - 1)) (builtins.elemAt list n); in f (builtins.length list - 1);
    mapAttrsToList = f: set: builtins.map (n: f n set.${n}) (builtins.attrNames set);
    concatMapStrings = f: list: builtins.concatStringsSep "" (builtins.map f list);
    concatMapStringsSep = sep: f: list: builtins.concatStringsSep sep (builtins.map f list);
    count = pred: list: builtins.length (builtins.filter pred list);
    pipe = val: fns: builtins.foldl' (x: f: f x) val fns;
    id = x: x;
    const = x: _: x;
    flip = f: a: b: f b a;
    compose = f: g: x: f (g x);
    base = {
      inherit reverseList unique optional optionals filterAttrs flatten mergeAttrsList foldr foldl mapAttrsToList concatMapStrings concatMapStringsSep count pipe id const flip compose;
      inherit (builtins) map filter concatLists concatMap foldl' elem any all length head tail elemAt attrNames attrValues hasAttr mapAttrs listToAttrs catAttrs concatStringsSep genList sort;
    };
  in base // { lists = base; attrsets = base; strings = base; trivial = base; }`
