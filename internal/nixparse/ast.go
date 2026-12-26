package nixparse

import "strconv"

// Expr is implemented by all Nix expression AST nodes.
type Expr interface {
	exprNode()
	GetSpan() Span
}

type Ident struct {
	Span Span
	Name string
}

func (*Ident) exprNode()       {}
func (e *Ident) GetSpan() Span { return e.Span }

type IntLit struct {
	Span Span
	Raw  string
}

func (*IntLit) exprNode()       {}
func (e *IntLit) GetSpan() Span { return e.Span }

type FloatLit struct {
	Span Span
	Raw  string
}

func (*FloatLit) exprNode()       {}
func (e *FloatLit) GetSpan() Span { return e.Span }

type StringPart struct {
	Span   Span
	IsExpr bool
	Text   string // raw text if !IsExpr
	Expr   Expr   // interpolated expr if IsExpr
}

type StringExpr struct {
	Span     Span
	Indented bool
	Parts    []StringPart
}

func (*StringExpr) exprNode()       {}
func (e *StringExpr) GetSpan() Span { return e.Span }

// StaticString returns the literal string value and true if the string has no interpolations.
func (e *StringExpr) StaticString() (string, bool) {
	if len(e.Parts) == 0 {
		return "", true
	}
	if len(e.Parts) == 1 && !e.Parts[0].IsExpr {
		return e.Parts[0].Text, true
	}
	for _, p := range e.Parts {
		if p.IsExpr {
			return "", false
		}
	}
	out := ""
	for _, p := range e.Parts {
		out += p.Text
	}
	return out, true
}

type PathExpr struct {
	Span  Span
	Parts []StringPart
}

func (*PathExpr) exprNode()       {}
func (e *PathExpr) GetSpan() Span { return e.Span }

// StaticPath returns the literal path text and true if there are no interpolations.
func (e *PathExpr) StaticPath() (string, bool) {
	if len(e.Parts) == 1 && !e.Parts[0].IsExpr {
		return e.Parts[0].Text, true
	}
	for _, p := range e.Parts {
		if p.IsExpr {
			return "", false
		}
	}
	out := ""
	for _, p := range e.Parts {
		out += p.Text
	}
	return out, true
}

type SearchPath struct {
	Span Span
	Raw  string // e.g. "<nixpkgs>"
}

func (*SearchPath) exprNode()       {}
func (e *SearchPath) GetSpan() Span { return e.Span }

type URIExpr struct {
	Span Span
	Raw  string
}

func (*URIExpr) exprNode()       {}
func (e *URIExpr) GetSpan() Span { return e.Span }

type ListExpr struct {
	Span  Span
	Elems []Expr
}

func (*ListExpr) exprNode()       {}
func (e *ListExpr) GetSpan() Span { return e.Span }

// AttrSegment is one segment of an attribute path (ident, string, or ${expr}).
type AttrSegment struct {
	Span      Span
	Static    string // non-empty for static ident or static string
	IsDynamic bool
	Dynamic   Expr // set when dynamic (${expr} or interpolated string)
}

// Binding is either an AttrBinding (a.b = expr;) or InheritBinding (inherit (from) a b;).
type Binding interface {
	bindingNode()
	GetSpan() Span
}

type AttrBinding struct {
	Span  Span
	Path  []AttrSegment
	Value Expr
}

func (*AttrBinding) bindingNode()    {}
func (b *AttrBinding) GetSpan() Span { return b.Span }

type InheritBinding struct {
	Span  Span
	From  Expr // nil if bare `inherit a b;`
	Attrs []AttrSegment
}

func (*InheritBinding) bindingNode()    {}
func (b *InheritBinding) GetSpan() Span { return b.Span }

type AttrSetExpr struct {
	Span     Span
	Rec      bool
	Legacy   bool // true for legacy `let { ... }`
	RecSpan  Span // span of the `rec` keyword if Rec == true
	Bindings []Binding
}

func (*AttrSetExpr) exprNode()       {}
func (e *AttrSetExpr) GetSpan() Span { return e.Span }

type LetExpr struct {
	Span     Span
	Bindings []Binding
	Body     Expr
}

func (*LetExpr) exprNode()       {}
func (e *LetExpr) GetSpan() Span { return e.Span }

type IfExpr struct {
	Span Span
	Cond Expr
	Then Expr
	Else Expr
}

func (*IfExpr) exprNode()       {}
func (e *IfExpr) GetSpan() Span { return e.Span }

type WithExpr struct {
	Span      Span
	Namespace Expr
	Body      Expr
}

func (*WithExpr) exprNode()       {}
func (e *WithExpr) GetSpan() Span { return e.Span }

type AssertExpr struct {
	Span Span
	Cond Expr
	Body Expr
}

func (*AssertExpr) exprNode()       {}
func (e *AssertExpr) GetSpan() Span { return e.Span }

type Formal struct {
	Span    Span
	Name    string
	Default Expr // nil if no `? default`
}

type LambdaExpr struct {
	Span        Span
	Param       string // simple parameter name or @-binding name (may be empty if only formals)
	HasFormals  bool
	Formals     []Formal
	HasEllipsis bool
	Body        Expr
}

func (*LambdaExpr) exprNode()       {}
func (e *LambdaExpr) GetSpan() Span { return e.Span }

type AppExpr struct {
	Span Span
	Fn   Expr
	Arg  Expr
}

func (*AppExpr) exprNode()       {}
func (e *AppExpr) GetSpan() Span { return e.Span }

type SelectExpr struct {
	Span    Span
	Target  Expr
	Path    []AttrSegment
	Default Expr // non-nil when `or default` is present
}

func (*SelectExpr) exprNode()       {}
func (e *SelectExpr) GetSpan() Span { return e.Span }

type HasAttrExpr struct {
	Span   Span
	Target Expr
	Path   []AttrSegment
}

func (*HasAttrExpr) exprNode()       {}
func (e *HasAttrExpr) GetSpan() Span { return e.Span }

type UnaryExpr struct {
	Span Span
	Op   TokenKind // TokNot or TokMinus
	Expr Expr
}

func (*UnaryExpr) exprNode()       {}
func (e *UnaryExpr) GetSpan() Span { return e.Span }

type BinaryExpr struct {
	Span  Span
	Op    TokenKind
	Left  Expr
	Right Expr
}

func (*BinaryExpr) exprNode()       {}
func (e *BinaryExpr) GetSpan() Span { return e.Span }

type ParenExpr struct {
	Span Span
	Expr Expr
}

func (*ParenExpr) exprNode()       {}
func (e *ParenExpr) GetSpan() Span { return e.Span }

// UnwrapParen removes wrapping ParenExpr nodes.
func UnwrapParen(e Expr) Expr {
	for {
		if p, ok := e.(*ParenExpr); ok && p.Expr != nil {
			e = p.Expr
			continue
		}
		return e
	}
}

// FlattenApp decomposes ((f a) b) c into fn=f, args=[a, b, c].
func FlattenApp(e Expr) (Expr, []Expr) {
	var args []Expr
	cur := UnwrapParen(e)
	for {
		app, ok := cur.(*AppExpr)
		if !ok {
			break
		}
		args = append(args, app.Arg)
		cur = UnwrapParen(app.Fn)
	}
	// reverse args
	for i, j := 0, len(args)-1; i < j; i, j = i+1, j-1 {
		args[i], args[j] = args[j], args[i]
	}
	return cur, args
}

// StaticString unwraps parentheses and returns the literal string value and true
// if e is a StringExpr without interpolations.
func StaticString(e Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	se, ok := UnwrapParen(e).(*StringExpr)
	if !ok {
		return "", false
	}
	return se.StaticString()
}

// StaticInt unwraps parentheses and returns the signed 64-bit integer value and true
// if e is an integer literal (including unary negated literals such as `-1` or `-(42)`).
func StaticInt(e Expr) (int64, bool) {
	if e == nil {
		return 0, false
	}
	u := UnwrapParen(e)
	if il, ok := u.(*IntLit); ok {
		v, err := strconv.ParseInt(il.Raw, 10, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	if un, ok := u.(*UnaryExpr); ok && un.Op == TokMinus {
		if il, ok := UnwrapParen(un.Expr).(*IntLit); ok {
			v, err := strconv.ParseInt("-"+il.Raw, 10, 64)
			if err != nil {
				return 0, false
			}
			return v, true
		}
	}
	return 0, false
}

// StaticCallPath returns dotted name for simple calls like `builtins.foldl'` or `lib.attrsets.mergeAttrsList` or `map`.
func StaticCallPath(e Expr) (string, bool) {
	e = UnwrapParen(e)
	switch n := e.(type) {
	case *Ident:
		return n.Name, true
	case *SelectExpr:
		if n.Default != nil {
			return "", false
		}
		base, ok := StaticCallPath(n.Target)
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
	default:
		return "", false
	}
}

// Walk traverses an AST depth-first. If fn returns false, children of that node are skipped.
func Walk(root Expr, fn func(Expr) bool) {
	if root == nil {
		return
	}
	if !fn(root) {
		return
	}
	switch n := root.(type) {
	case *StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				Walk(p.Expr, fn)
			}
		}
	case *PathExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				Walk(p.Expr, fn)
			}
		}
	case *ListExpr:
		for _, el := range n.Elems {
			Walk(el, fn)
		}
	case *AttrSetExpr:
		walkBindings(n.Bindings, fn)
	case *LetExpr:
		walkBindings(n.Bindings, fn)
		Walk(n.Body, fn)
	case *IfExpr:
		Walk(n.Cond, fn)
		Walk(n.Then, fn)
		Walk(n.Else, fn)
	case *WithExpr:
		Walk(n.Namespace, fn)
		Walk(n.Body, fn)
	case *AssertExpr:
		Walk(n.Cond, fn)
		Walk(n.Body, fn)
	case *LambdaExpr:
		for _, f := range n.Formals {
			if f.Default != nil {
				Walk(f.Default, fn)
			}
		}
		Walk(n.Body, fn)
	case *AppExpr:
		Walk(n.Fn, fn)
		Walk(n.Arg, fn)
	case *SelectExpr:
		Walk(n.Target, fn)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				Walk(seg.Dynamic, fn)
			}
		}
		if n.Default != nil {
			Walk(n.Default, fn)
		}
	case *HasAttrExpr:
		Walk(n.Target, fn)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				Walk(seg.Dynamic, fn)
			}
		}
	case *UnaryExpr:
		Walk(n.Expr, fn)
	case *BinaryExpr:
		Walk(n.Left, fn)
		Walk(n.Right, fn)
	case *ParenExpr:
		Walk(n.Expr, fn)
	}
}

func walkBindings(bindings []Binding, fn func(Expr) bool) {
	for _, b := range bindings {
		switch nb := b.(type) {
		case *AttrBinding:
			for _, seg := range nb.Path {
				if seg.IsDynamic {
					Walk(seg.Dynamic, fn)
				}
			}
			Walk(nb.Value, fn)
		case *InheritBinding:
			if nb.From != nil {
				Walk(nb.From, fn)
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic {
					Walk(seg.Dynamic, fn)
				}
			}
		}
	}
}
