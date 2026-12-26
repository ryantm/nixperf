package absint

import "github.com/ryantm/nixperf/internal/nixparse"

// AbsKind identifies the abstract value lattice variant.
type AbsKind uint8

const (
	KindUnknown AbsKind = iota
	KindInt
	KindBool
	KindString
	KindList
	KindAttrSet
	KindClosure
	KindThunk
)

func (k AbsKind) String() string {
	switch k {
	case KindUnknown:
		return "unknown"
	case KindInt:
		return "int"
	case KindBool:
		return "bool"
	case KindString:
		return "string"
	case KindList:
		return "list"
	case KindAttrSet:
		return "attrset"
	case KindClosure:
		return "closure"
	case KindThunk:
		return "thunk"
	default:
		return "unknown"
	}
}

// AbsVal is an element of the abstract value and strictness domain.
type AbsVal struct {
	Kind AbsKind

	// Numeric constant metadata (when Kind == KindInt and HasInt is true).
	IntVal int64
	HasInt bool

	// Symbolic size for KindString, KindList, and KindAttrSet.
	Size Poly

	// Abstract element value for KindList.
	Elem *AbsVal

	// Statically known attribute values for KindAttrSet.
	KnownKeys map[string]AbsVal

	// Closure metadata for KindClosure.
	Params        []string
	Formals       []string
	Body          nixparse.Expr
	Env           *AbsEnv
	SelfName      string
	DefSpan       nixparse.Span
	Builtin       string           // non-empty for builtin or partially applied builtin closures
	BoundArgs     []AbsVal         // already-applied arguments for partially applied builtins/summaries
	Summary       *FunctionSummary // non-empty for imported cross-file or KnownLibSummaries closures
	ModuleFactory *FileSummary     // non-nil for imported `{ lib, ... }: ...` module factory closures

	// Thunk metadata for KindThunk (and nested unforced thunk depth).
	ThunkDepth Poly
	ThunkExpr  nixparse.Expr

	// Accumulator tracking metadata for fold and custom recursion analysis.
	Origin    string // originating binding/parameter name, if known
	IsAcc     bool   // true when derived from a fold or recursive accumulator
	AccDepth  Poly   // unforced WHNF/inner-field thunk chain depth on accumulator
	AccGrowOp string // "++", "//", "+", or "${}" if accumulator grew via a copying op
	Bottom    bool   // true for diverging branches (throw/abort) so Join ignores them
}

// AbsUnknown constructs an abstract unknown value.
func AbsUnknown() AbsVal {
	return AbsVal{Kind: KindUnknown}
}

// AbsInt constructs an abstract integer value.
func AbsInt() AbsVal {
	return AbsVal{Kind: KindInt}
}

// AbsIntConst constructs an abstract integer with a known concrete value.
func AbsIntConst(v int64) AbsVal {
	return AbsVal{Kind: KindInt, IntVal: v, HasInt: true}
}

// AbsBool constructs an abstract boolean value.
func AbsBool() AbsVal {
	return AbsVal{Kind: KindBool}
}

// AbsString constructs an abstract string with symbolic length size.
func AbsString(size Poly) AbsVal {
	return AbsVal{Kind: KindString, Size: size}
}

// AbsList constructs an abstract list with symbolic length size and element value elem.
func AbsList(size Poly, elem *AbsVal) AbsVal {
	if elem == nil {
		u := AbsUnknown()
		elem = &u
	}
	return AbsVal{Kind: KindList, Size: size, Elem: elem}
}

// AbsAttrSet constructs an abstract attribute set with symbolic cardinality size and known keys.
func AbsAttrSet(size Poly, knownKeys map[string]AbsVal) AbsVal {
	return AbsVal{Kind: KindAttrSet, Size: size, KnownKeys: knownKeys}
}

// AbsClosure constructs an abstract function closure capturing env.
func AbsClosure(params []string, body nixparse.Expr, env *AbsEnv) AbsVal {
	return AbsVal{
		Kind:   KindClosure,
		Params: params,
		Body:   body,
		Env:    env,
	}
}

// AbsThunk constructs an abstract unforced thunk with symbolic chain depth.
func AbsThunk(depth Poly, expr nixparse.Expr) AbsVal {
	return AbsVal{
		Kind:       KindThunk,
		ThunkDepth: depth,
		ThunkExpr:  expr,
	}
}

func absBottom() AbsVal {
	return AbsVal{Kind: KindUnknown, Bottom: true}
}

// MaxNestedAccDepth returns the maximum unforced accumulator thunk depth on v
// or any of its immediate container elements/fields.
func (v AbsVal) MaxNestedAccDepth() Poly {
	d := v.AccDepth
	if v.Kind == KindThunk {
		d = d.Max(v.ThunkDepth)
	}
	if v.Kind == KindList && v.Elem != nil {
		d = d.Max(v.Elem.AccDepth)
		if v.Elem.Kind == KindThunk {
			d = d.Max(v.Elem.ThunkDepth)
		}
	}
	if v.Kind == KindAttrSet {
		for _, fv := range v.KnownKeys {
			d = d.Max(fv.AccDepth)
			if fv.Kind == KindThunk {
				d = d.Max(fv.ThunkDepth)
			}
		}
	}
	return d
}

// Join computes the lattice least upper bound of two abstract values (e.g. if/else branches).
func Join(a, b AbsVal) AbsVal {
	if a.Bottom {
		return b
	}
	if b.Bottom {
		return a
	}
	growOp := a.AccGrowOp
	if growOp == "" {
		growOp = b.AccGrowOp
	}
	isAcc := a.IsAcc || b.IsAcc
	accDepth := a.AccDepth.Max(b.AccDepth)
	thunkDepth := a.ThunkDepth.Max(b.ThunkDepth)

	// If one side is Unknown and the other has concrete structure (e.g. list/attrset/string),
	// preserve the richer container structure so a base-case unknown does not erase growth.
	if a.Kind == KindUnknown && b.Kind != KindUnknown {
		out := b
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.ThunkDepth = thunkDepth
		out.AccGrowOp = growOp
		return out
	}
	if b.Kind == KindUnknown && a.Kind != KindUnknown {
		out := a
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.ThunkDepth = thunkDepth
		out.AccGrowOp = growOp
		return out
	}

	if a.Kind != b.Kind {
		// If one is a Thunk, preserve the thunk depth while falling back to unknown kind.
		if a.Kind == KindThunk || b.Kind == KindThunk {
			return AbsVal{
				Kind:       KindThunk,
				ThunkDepth: thunkDepth.Max(accDepth),
				IsAcc:      isAcc,
				AccDepth:   accDepth,
				AccGrowOp:  growOp,
			}
		}
		return AbsVal{
			Kind:       KindUnknown,
			Size:       a.Size.Max(b.Size),
			IsAcc:      isAcc,
			AccDepth:   accDepth,
			ThunkDepth: thunkDepth,
			AccGrowOp:  growOp,
		}
	}

	switch a.Kind {
	case KindInt:
		out := AbsInt()
		if a.HasInt && b.HasInt && a.IntVal == b.IntVal {
			out.HasInt = true
			out.IntVal = a.IntVal
		}
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindBool:
		out := AbsBool()
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindString:
		out := AbsString(a.Size.Max(b.Size))
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindList:
		var elem AbsVal
		if a.Elem != nil && b.Elem != nil {
			elem = Join(*a.Elem, *b.Elem)
		} else if a.Elem != nil {
			elem = *a.Elem
		} else if b.Elem != nil {
			elem = *b.Elem
		} else {
			elem = AbsUnknown()
		}
		out := AbsList(a.Size.Max(b.Size), &elem)
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindAttrSet:
		merged := make(map[string]AbsVal, len(a.KnownKeys)+len(b.KnownKeys))
		for k, va := range a.KnownKeys {
			if vb, ok := b.KnownKeys[k]; ok {
				merged[k] = Join(va, vb)
			} else {
				merged[k] = va
			}
		}
		for k, vb := range b.KnownKeys {
			if _, ok := merged[k]; !ok {
				merged[k] = vb
			}
		}
		out := AbsAttrSet(a.Size.Max(b.Size), merged)
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindClosure:
		// Keep a's closure structure if populated, else prefer the richer closure.
		out := a
		if out.Body == nil && out.Builtin == "" && out.Summary == nil && out.ModuleFactory == nil {
			out = b
		} else if a.Summary != nil && b.Summary != nil && a.Summary.Cost.StrictlyGreater(b.Summary.Cost) {
			out = b
		}
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	case KindThunk:
		out := AbsThunk(thunkDepth, a.ThunkExpr)
		if out.ThunkExpr == nil {
			out.ThunkExpr = b.ThunkExpr
		}
		out.IsAcc = isAcc
		out.AccDepth = accDepth
		out.AccGrowOp = growOp
		return out

	default:
		return AbsVal{
			Kind:       KindUnknown,
			Size:       a.Size.Max(b.Size),
			IsAcc:      isAcc,
			AccDepth:   accDepth,
			ThunkDepth: thunkDepth,
			AccGrowOp:  growOp,
		}
	}
}

// AbsEnv is a lexical environment mapping variable names to abstract values,
// with optional `with` fallback namespaces (which have lower precedence than
// lexical bindings, matching Nix scoping rules).
type AbsEnv struct {
	parent   *AbsEnv
	bindings map[string]AbsVal
	withSets []map[string]AbsVal
	withStd  bool // true if `with builtins;` or `with lib;` is active in this frame
}

// NewEnv creates a new child lexical environment.
func NewEnv(parent *AbsEnv) *AbsEnv {
	return &AbsEnv{
		parent:   parent,
		bindings: make(map[string]AbsVal),
	}
}

// Bind mutates the current frame (used for recursive let / rec attrset frames).
func (e *AbsEnv) Bind(name string, val AbsVal) {
	if e.bindings == nil {
		e.bindings = make(map[string]AbsVal)
	}
	e.bindings[name] = val
}

// Extend returns a new child environment with name bound to val.
func (e *AbsEnv) Extend(name string, val AbsVal) *AbsEnv {
	child := NewEnv(e)
	child.bindings[name] = val
	return child
}

// ExtendMany returns a new child environment with multiple bindings.
func (e *AbsEnv) ExtendMany(vals map[string]AbsVal) *AbsEnv {
	child := NewEnv(e)
	for k, v := range vals {
		child.bindings[k] = v
	}
	return child
}

// ExtendWith returns a child environment with a `with` namespace fallback.
func (e *AbsEnv) ExtendWith(knownKeys map[string]AbsVal, isStd bool) *AbsEnv {
	child := NewEnv(e)
	if len(knownKeys) > 0 {
		child.withSets = append(child.withSets, knownKeys)
	}
	child.withStd = isStd
	return child
}

// Lookup resolves name using Nix lexical precedence first, then `with` namespaces.
func (e *AbsEnv) Lookup(name string) (AbsVal, bool) {
	// Pass 1: lexical scopes (innermost to outermost).
	for cur := e; cur != nil; cur = cur.parent {
		if v, ok := cur.bindings[name]; ok {
			return v, true
		}
	}
	// Pass 2: `with` scopes (innermost to outermost).
	for cur := e; cur != nil; cur = cur.parent {
		for i := len(cur.withSets) - 1; i >= 0; i-- {
			if v, ok := cur.withSets[i][name]; ok {
				return v, true
			}
		}
	}
	return AbsUnknown(), false
}

// HasWithStd reports whether `with builtins;` or `with lib;` is active in scope.
func (e *AbsEnv) HasWithStd() bool {
	for cur := e; cur != nil; cur = cur.parent {
		if cur.withStd {
			return true
		}
	}
	return false
}
