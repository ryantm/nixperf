package lint

import (
	"github.com/ryantm/nixperf/internal/nixparse"
)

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
	s, ok := nixparse.UnwrapParen(e).(*nixparse.StringExpr)
	if !ok {
		return false
	}
	lit, static := s.StaticString()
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
