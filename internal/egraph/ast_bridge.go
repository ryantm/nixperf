package egraph

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// WithScopeShadowKey is a sentinel key in a `shadowed` map indicating that the current
// expression is inside a `with <expr>; body` scope, where any non-global identifier
// (such as `lib`) may be dynamically shadowed by the `with` namespace.
const WithScopeShadowKey = "*"

// isNixGlobalBuiltin reports whether name is a true Nix top-level global binding
// that cannot be shadowed by `with <expr>;` (only by lexical let/lambda/rec bindings).
func isNixGlobalBuiltin(name string) bool {
	switch name {
	case "builtins", "map", "toString", "foldl'", "import", "throw", "abort",
		"derivation", "baseNameOf", "dirOf", "removeAttrs", "isNull", "fetchTarball",
		"true", "false", "null":
		return true
	}
	return false
}

// canonicalBuiltins maps recognized Nix builtin/lib call paths to canonical names.
// Only functions whose semantics are universally identical to builtins.* (or standard lib.*)
// are mapped here. Bare unqualified names are ONLY listed when they are genuine Nix globals
// (e.g., `map`, `toString` — never `filter`, `elem`, `length`, etc.).
var canonicalBuiltins = map[string]string{
	// Core Nix builtins (bare names ONLY for genuine Nix top-level globals)
	"map":                          "map",
	"builtins.map":                 "map",
	"builtins.filter":              "filter",
	"lib.filter":                   "filter",
	"lib.lists.filter":             "filter",
	"builtins.concatLists":         "concatLists",
	"lib.concatLists":              "concatLists",
	"lib.lists.concatLists":        "concatLists",
	"builtins.concatMap":           "concatMap",
	"lib.concatMap":                "concatMap",
	"lib.lists.concatMap":          "concatMap",
	"builtins.foldl'":              "foldl'",
	"lib.foldl'":                   "foldl'",
	"builtins.elem":                "elem",
	"lib.elem":                     "elem",
	"lib.lists.elem":               "elem",
	"builtins.any":                 "any",
	"lib.any":                      "any",
	"lib.lists.any":                "any",
	"builtins.all":                 "all",
	"lib.all":                      "all",
	"lib.lists.all":                "all",
	"builtins.length":              "length",
	"lib.length":                   "length",
	"builtins.head":                "head",
	"lib.head":                     "head",
	"builtins.tail":                "tail",
	"lib.tail":                     "tail",
	"builtins.elemAt":              "elemAt",
	"lib.elemAt":                   "elemAt",
	"builtins.attrNames":           "attrNames",
	"lib.attrNames":                "attrNames",
	"builtins.attrValues":          "attrValues",
	"lib.attrValues":               "attrValues",
	"builtins.hasAttr":             "hasAttr",
	"lib.hasAttr":                  "hasAttr",
	"builtins.removeAttrs":         "removeAttrs",
	"builtins.intersectAttrs":      "intersectAttrs",
	"builtins.mapAttrs":            "mapAttrs",
	"lib.mapAttrs":                 "mapAttrs",
	"builtins.listToAttrs":         "listToAttrs",
	"lib.listToAttrs":              "listToAttrs",
	"builtins.catAttrs":            "catAttrs",
	"lib.catAttrs":                 "catAttrs",
	"builtins.concatStringsSep":    "concatStringsSep",
	"lib.concatStringsSep":         "concatStringsSep",
	"lib.strings.concatStringsSep": "concatStringsSep",
	"builtins.genList":             "genList",
	"lib.genList":                  "genList",
	"builtins.sort":                "sort",
	"lib.sort":                     "sort",
	"builtins.groupBy":             "groupBy",
	"builtins.partition":           "partition",
	"builtins.isList":              "isList",
	"builtins.isAttrs":             "isAttrs",
	"builtins.isString":            "isString",
	"builtins.isInt":               "isInt",
	"builtins.isBool":              "isBool",
	"builtins.isNull":              "isNull",
	"builtins.toString":            "toString",
	"toString":                     "toString",

	// Pure nixpkgs lib combinators (normalized only when written with explicit lib.* prefix)
	"lib.reverseList":                 "reverseList",
	"lib.lists.reverseList":           "reverseList",
	"lib.unique":                      "unique",
	"lib.lists.unique":                "unique",
	"lib.filterAttrs":                 "filterAttrs",
	"lib.attrsets.filterAttrs":        "filterAttrs",
	"lib.flatten":                     "flatten",
	"lib.lists.flatten":               "flatten",
	"lib.mergeAttrsList":              "mergeAttrsList",
	"lib.attrsets.mergeAttrsList":     "mergeAttrsList",
	"lib.foldr":                       "foldr",
	"lib.lists.foldr":                 "foldr",
	"lib.foldl":                       "foldl",
	"lib.lists.foldl":                 "foldl",
	"lib.mapAttrsToList":              "mapAttrsToList",
	"lib.attrsets.mapAttrsToList":     "mapAttrsToList",
	"lib.optional":                    "optional",
	"lib.lists.optional":              "optional",
	"lib.optionals":                   "optionals",
	"lib.lists.optionals":             "optionals",
	"lib.concatMapStrings":            "concatMapStrings",
	"lib.strings.concatMapStrings":    "concatMapStrings",
	"lib.concatMapStringsSep":         "concatMapStringsSep",
	"lib.strings.concatMapStringsSep": "concatMapStringsSep",
	"lib.count":                       "count",
	"lib.lists.count":                 "count",
	"lib.pipe":                        "pipe",
	"lib.trivial.pipe":                "pipe",
	"lib.id":                          "id",
	"lib.trivial.id":                  "id",
	"lib.const":                       "const",
	"lib.trivial.const":               "const",
	"lib.flip":                        "flip",
	"lib.trivial.flip":                "flip",
	"lib.compose":                     "compose",
	"lib.trivial.compose":             "compose",
}

// builtinRenderName maps canonical builtin names back to valid Nix syntax.
var builtinRenderName = map[string]string{
	"map":              "builtins.map",
	"filter":           "builtins.filter",
	"concatLists":      "builtins.concatLists",
	"concatMap":        "builtins.concatMap",
	"foldl'":           "builtins.foldl'",
	"elem":             "builtins.elem",
	"any":              "builtins.any",
	"all":              "builtins.all",
	"length":           "builtins.length",
	"head":             "builtins.head",
	"tail":             "builtins.tail",
	"elemAt":           "builtins.elemAt",
	"attrNames":        "builtins.attrNames",
	"attrValues":       "builtins.attrValues",
	"hasAttr":          "builtins.hasAttr",
	"removeAttrs":      "builtins.removeAttrs",
	"intersectAttrs":   "builtins.intersectAttrs",
	"mapAttrs":         "builtins.mapAttrs",
	"listToAttrs":      "builtins.listToAttrs",
	"catAttrs":         "builtins.catAttrs",
	"concatStringsSep": "builtins.concatStringsSep",
	"genList":          "builtins.genList",
	"sort":             "builtins.sort",
	"groupBy":          "builtins.groupBy",
	"partition":        "builtins.partition",
	"isList":           "builtins.isList",
	"isAttrs":          "builtins.isAttrs",
	"isString":         "builtins.isString",
	"isInt":            "builtins.isInt",
	"isBool":           "builtins.isBool",
	"isNull":           "builtins.isNull",
	"toString":         "builtins.toString",

	"reverseList":         "lib.reverseList",
	"unique":              "lib.unique",
	"filterAttrs":         "lib.filterAttrs",
	"flatten":             "lib.flatten",
	"mergeAttrsList":      "lib.mergeAttrsList",
	"foldr":               "lib.foldr",
	"foldl":               "lib.foldl",
	"mapAttrsToList":      "lib.mapAttrsToList",
	"optional":            "lib.optional",
	"optionals":           "lib.optionals",
	"concatMapStrings":    "lib.concatMapStrings",
	"concatMapStringsSep": "lib.concatMapStringsSep",
	"count":               "lib.count",
	"pipe":                "lib.pipe",
	"id":                  "lib.id",
	"const":               "lib.const",
	"flip":                "lib.flip",
	"compose":             "lib.compose",
}

// LowerExpr lowers a parsed Nix expression AST into the EGraph and returns its root EClassID.
// `src` is the original source byte slice (used to preserve OpOpaque subtrees verbatim).
// `shadowed` is the set of variable names shadowed by enclosing scopes (so e.g. a local `map = ...;`
// is NOT mistaken for `builtins.map`).
func (g *EGraph) LowerExpr(expr nixparse.Expr, src []byte, shadowed map[string]bool) EClassID {
	if shadowed == nil {
		shadowed = make(map[string]bool)
	}
	return g.lowerRec(expr, src, shadowed)
}

func (g *EGraph) lowerRec(expr nixparse.Expr, src []byte, shadowed map[string]bool) EClassID {
	if expr == nil {
		return InvalidClass
	}
	expr = nixparse.UnwrapParen(expr)

	// Check for canonical builtin path before general Select/Ident handling.
	if path, ok := nixparse.StaticCallPath(expr); ok {
		if canon, isB := canonicalBuiltins[path]; isB {
			rootVar := path
			if idx := strings.IndexByte(path, '.'); idx >= 0 {
				rootVar = path[:idx]
			}
			// Never treat a locally shadowed variable (like `map` or `lib`) as a builtin!
			// Note: `builtins.*` is only shadowed if `builtins` itself is lexically shadowed.
			// Inside a `with` scope (`shadowed[WithScopeShadowKey]`), any non-global root
			// identifier (including `lib`) may be bound by the `with` namespace.
			withShadowed := shadowed[WithScopeShadowKey] && !isNixGlobalBuiltin(rootVar)
			if !shadowed[rootVar] && !withShadowed {
				if rootVar == "lib" {
					g.HasLibScope = true
				}
				return g.Add(ENode{Op: OpBuiltin, Label: canon})
			}
		}
	}

	switch n := expr.(type) {
	case *nixparse.Ident:
		g.OuterScope[n.Name] = true
		if n.Name == "true" || n.Name == "false" {
			if !shadowed[n.Name] {
				return g.Add(ENode{Op: OpBool, Label: n.Name})
			}
		}
		if n.Name == "null" && !shadowed["null"] {
			return g.Add(ENode{Op: OpNull})
		}
		if n.Name == "lib" && !shadowed["lib"] && !shadowed[WithScopeShadowKey] {
			g.HasLibScope = true
		}
		return g.Add(ENode{Op: OpIdent, Label: n.Name})

	case *nixparse.IntLit:
		return g.Add(ENode{Op: OpInt, Label: n.Raw})

	case *nixparse.FloatLit:
		return g.Add(ENode{Op: OpFloat, Label: n.Raw})

	case *nixparse.StringExpr:
		if !n.Indented {
			if s, ok := n.StaticString(); ok {
				return g.Add(ENode{Op: OpString, Label: unescapeNixString(s)})
			}
		}
		// Interpolated or indented string: preserve verbatim as opaque (with free vars tracked).
		return g.addOpaque(expr, src)

	case *nixparse.PathExpr:
		if p, ok := n.StaticPath(); ok {
			return g.Add(ENode{Op: OpPath, Label: p})
		}
		return g.addOpaque(expr, src)

	case *nixparse.AppExpr:
		fn := g.lowerRec(n.Fn, src, shadowed)
		arg := g.lowerRec(n.Arg, src, shadowed)
		if fn == InvalidClass || arg == InvalidClass {
			return g.addOpaque(expr, src)
		}
		return g.Add(ENode{Op: OpApp, Children: []EClassID{fn, arg}})

	case *nixparse.LambdaExpr:
		if n.HasFormals {
			return g.addOpaque(expr, src)
		}
		g.OuterScope[n.Param] = true
		innerShadow := copyBoolMap(shadowed)
		innerShadow[n.Param] = true
		body := g.lowerRec(n.Body, src, innerShadow)
		if body == InvalidClass {
			return g.addOpaque(expr, src)
		}
		return g.Add(ENode{Op: OpLam, Label: n.Param, Children: []EClassID{body}})

	case *nixparse.LetExpr:
		// Lower simple acyclic single-segment bindings into nested OpLet nodes so the E-Graph
		// can deforest & fuse across let bindings! Fall back to opaque for complex/dotted/inherit lets.
		var names []string
		var vals []nixparse.Expr
		okLet := len(n.Bindings) > 0 && len(n.Bindings) <= 8
		for _, b := range n.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || isQuotedAttrSegment(ab.Path[0], src) {
				okLet = false
				break
			}
			names = append(names, ab.Path[0].Static)
			vals = append(vals, ab.Value)
		}
		if !okLet {
			return g.addOpaque(expr, src)
		}
		// Check for mutual recursion or self-recursion; only lower into nested OpLet if acyclic!
		order, acyclic := topoSortBindings(names, vals)
		if !acyclic {
			return g.addOpaque(expr, src)
		}
		// Build nested OpLet in topological dependency order (outermost = dependencies first).
		curShadow := copyBoolMap(shadowed)
		for _, name := range names {
			g.OuterScope[name] = true
			curShadow[name] = true
		}
		bodyID := g.lowerRec(n.Body, src, curShadow)
		if bodyID == InvalidClass {
			return g.addOpaque(expr, src)
		}
		// Wrap from innermost (last in topo order) to outermost (first in topo order).
		cur := bodyID
		for i := len(order) - 1; i >= 0; i-- {
			idx := order[i]
			// Build shadow map available at binding idx (includes earlier bindings in order).
			valShadow := copyBoolMap(shadowed)
			for j := 0; j < i; j++ {
				valShadow[names[order[j]]] = true
			}
			valID := g.lowerRec(vals[idx], src, valShadow)
			if valID == InvalidClass {
				return g.addOpaque(expr, src)
			}
			cur = g.Add(ENode{Op: OpLet, Label: names[idx], Children: []EClassID{valID, cur}})
		}
		return cur

	case *nixparse.BinaryExpr:
		l := g.lowerRec(n.Left, src, shadowed)
		r := g.lowerRec(n.Right, src, shadowed)
		if l == InvalidClass || r == InvalidClass {
			return g.addOpaque(expr, src)
		}
		return g.Add(ENode{Op: OpBin, Label: n.Op.String(), Children: []EClassID{l, r}})

	case *nixparse.UnaryExpr:
		sub := g.lowerRec(n.Expr, src, shadowed)
		if sub == InvalidClass {
			return g.addOpaque(expr, src)
		}
		return g.Add(ENode{Op: OpUnary, Label: n.Op.String(), Children: []EClassID{sub}})

	case *nixparse.IfExpr:
		c := g.lowerRec(n.Cond, src, shadowed)
		t := g.lowerRec(n.Then, src, shadowed)
		e := g.lowerRec(n.Else, src, shadowed)
		if c == InvalidClass || t == InvalidClass || e == InvalidClass {
			return g.addOpaque(expr, src)
		}
		return g.Add(ENode{Op: OpIf, Children: []EClassID{c, t, e}})

	case *nixparse.ListExpr:
		if len(n.Elems) > 64 {
			return g.addOpaque(expr, src)
		}
		children := make([]EClassID, len(n.Elems))
		for i, el := range n.Elems {
			id := g.lowerRec(el, src, shadowed)
			if id == InvalidClass {
				return g.addOpaque(expr, src)
			}
			children[i] = id
		}
		return g.Add(ENode{Op: OpList, Children: children})

	case *nixparse.SelectExpr:
		if len(n.Path) != 1 {
			// Chain multi-segment select `a.b.c` into nested single-segment selects when no default.
			if n.Default != nil {
				return g.addOpaque(expr, src)
			}
			cur := g.lowerRec(n.Target, src, shadowed)
			if cur == InvalidClass {
				return g.addOpaque(expr, src)
			}
			for _, seg := range n.Path {
				if seg.IsDynamic {
					dyn := g.lowerRec(seg.Dynamic, src, shadowed)
					if dyn == InvalidClass {
						return g.addOpaque(expr, src)
					}
					cur = g.Add(ENode{Op: OpSelectDyn, Children: []EClassID{cur, dyn}})
				} else {
					cur = g.Add(ENode{Op: OpSelect, Label: attrSegmentKey(seg, src), Children: []EClassID{cur}})
				}
			}
			return cur
		}
		tgt := g.lowerRec(n.Target, src, shadowed)
		if tgt == InvalidClass {
			return g.addOpaque(expr, src)
		}
		seg := n.Path[0]
		if seg.IsDynamic {
			dyn := g.lowerRec(seg.Dynamic, src, shadowed)
			if dyn == InvalidClass {
				return g.addOpaque(expr, src)
			}
			if n.Default != nil {
				def := g.lowerRec(n.Default, src, shadowed)
				if def == InvalidClass {
					return g.addOpaque(expr, src)
				}
				return g.Add(ENode{Op: OpSelectDynOr, Children: []EClassID{tgt, dyn, def}})
			}
			return g.Add(ENode{Op: OpSelectDyn, Children: []EClassID{tgt, dyn}})
		}
		segKey := attrSegmentKey(seg, src)
		if n.Default != nil {
			def := g.lowerRec(n.Default, src, shadowed)
			if def == InvalidClass {
				return g.addOpaque(expr, src)
			}
			return g.Add(ENode{Op: OpSelectOr, Label: segKey, Children: []EClassID{tgt, def}})
		}
		return g.Add(ENode{Op: OpSelect, Label: segKey, Children: []EClassID{tgt}})

	case *nixparse.HasAttrExpr:
		if len(n.Path) != 1 {
			return g.addOpaque(expr, src)
		}
		tgt := g.lowerRec(n.Target, src, shadowed)
		if tgt == InvalidClass {
			return g.addOpaque(expr, src)
		}
		seg := n.Path[0]
		if seg.IsDynamic {
			dyn := g.lowerRec(seg.Dynamic, src, shadowed)
			if dyn == InvalidClass {
				return g.addOpaque(expr, src)
			}
			return g.Add(ENode{Op: OpHasAttrDyn, Children: []EClassID{tgt, dyn}})
		}
		return g.Add(ENode{Op: OpHasAttr, Label: attrSegmentKey(seg, src), Children: []EClassID{tgt}})

	case *nixparse.AttrSetExpr:
		if n.Rec || n.Legacy || len(n.Bindings) > 16 {
			return g.addOpaque(expr, src)
		}
		type kv struct {
			k string
			v EClassID
		}
		var kvs []kv
		seenKeys := make(map[string]bool)
		for _, b := range n.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				return g.addOpaque(expr, src)
			}
			k := attrSegmentKey(ab.Path[0], src)
			if seenKeys[k] {
				return g.addOpaque(expr, src)
			}
			seenKeys[k] = true
			v := g.lowerRec(ab.Value, src, shadowed)
			if v == InvalidClass {
				return g.addOpaque(expr, src)
			}
			kvs = append(kvs, kv{k: k, v: v})
		}
		sort.Slice(kvs, func(i, j int) bool { return kvs[i].k < kvs[j].k })
		keys := make([]string, len(kvs))
		vals := make([]EClassID, len(kvs))
		for i, item := range kvs {
			keys[i] = item.k
			vals[i] = item.v
		}
		return g.Add(ENode{Op: OpAttr, Label: strings.Join(keys, "\x00"), Children: vals})

	default:
		return g.addOpaque(expr, src)
	}
}

func (g *EGraph) addOpaque(expr nixparse.Expr, src []byte) EClassID {
	sp := expr.GetSpan()
	if sp.Start < 0 || sp.End > len(src) || sp.Start >= sp.End {
		return InvalidClass
	}
	raw := strings.TrimSpace(string(src[sp.Start:sp.End]))
	if _, exists := g.opaqueFreeVars[raw]; !exists {
		fvs := collectASTFreeVars(expr)
		g.opaqueFreeVars[raw] = fvs
		for v := range fvs {
			g.OuterScope[v] = true
		}
	}
	return g.Add(ENode{Op: OpOpaque, Label: raw})
}

func isQuotedAttrSegment(seg nixparse.AttrSegment, src []byte) bool {
	return seg.Span.Start >= 0 && seg.Span.Start < len(src) && src[seg.Span.Start] == '"'
}

func attrSegmentKey(seg nixparse.AttrSegment, src []byte) string {
	if isQuotedAttrSegment(seg, src) {
		return unescapeNixString(seg.Static)
	}
	return seg.Static
}

func collectASTFreeVars(expr nixparse.Expr) map[string]bool {
	out := make(map[string]bool)
	addInheritFreeVars := func(bindings []nixparse.Binding) {
		for _, b := range bindings {
			if ib, ok := b.(*nixparse.InheritBinding); ok && ib.From == nil {
				for _, seg := range ib.Attrs {
					if !seg.IsDynamic && seg.Static != "" {
						out[seg.Static] = true
					}
				}
			}
		}
	}
	nixparse.Walk(expr, func(e nixparse.Expr) bool {
		switch n := e.(type) {
		case *nixparse.Ident:
			out[n.Name] = true
		case *nixparse.AttrSetExpr:
			addInheritFreeVars(n.Bindings)
		case *nixparse.LetExpr:
			addInheritFreeVars(n.Bindings)
		}
		return true
	})
	return out
}

func topoSortBindings(names []string, vals []nixparse.Expr) ([]int, bool) {
	n := len(names)
	nameToIdx := make(map[string]int, n)
	for i, nm := range names {
		if _, dup := nameToIdx[nm]; dup {
			return nil, false
		}
		nameToIdx[nm] = i
	}
	deps := make([][]int, n)
	for i, v := range vals {
		fvs := collectASTFreeVars(v)
		for fv := range fvs {
			if j, ok := nameToIdx[fv]; ok {
				if j == i {
					return nil, false // self-recursive
				}
				deps[i] = append(deps[i], j)
			}
		}
	}
	// Kahn's / DFS topological sort: emit dependencies before dependents.
	state := make([]int, n) // 0=unvisited, 1=visiting, 2=done
	var order []int
	var visit func(int) bool
	visit = func(u int) bool {
		if state[u] == 1 {
			return false // cycle
		}
		if state[u] == 2 {
			return true
		}
		state[u] = 1
		for _, dep := range deps[u] {
			if !visit(dep) {
				return false
			}
		}
		state[u] = 2
		order = append(order, u)
		return true
	}
	for i := 0; i < n; i++ {
		if !visit(i) {
			return nil, false
		}
	}
	return order, true
}

func copyBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ExprTree is a concrete extracted expression tree (no cycles).
type ExprTree struct {
	Op       OpKind
	Label    string
	Children []*ExprTree
}

// Render pretty-prints an extracted ExprTree back into valid Nix syntax with minimal parentheses.
func (t *ExprTree) Render() string {
	return t.renderPrec(0)
}

// Nix operator precedence levels (higher = binds tighter):
// 0: top-level / lambda / let / if
// 1: ->
// 2: ||
// 3: &&
// 4: ==, !=
// 5: <, <=, >, >=
// 6: //
// 7: !
// 8: +, -
// 9: *, /
// 10: ++
// 11: ?
// 12: unary -
// 13: application
// 14: select (.)
// 15: atom (ident, lit, list, attrset, paren)
func binOpPrec(op string) (prec int, rightAssoc bool) {
	switch op {
	case "->":
		return 1, true
	case "||":
		return 2, false
	case "&&":
		return 3, false
	case "==", "!=":
		return 4, false
	case "<", "<=", ">", ">=":
		return 5, false
	case "//":
		return 6, true
	case "+", "-":
		return 8, false
	case "*", "/":
		return 9, false
	case "++":
		return 10, true
	default:
		return 1, false
	}
}

func wrapIf(s string, need bool) string {
	if need {
		return "(" + s + ")"
	}
	return s
}

func (t *ExprTree) renderPrec(parentPrec int) string {
	if t == nil {
		return ""
	}
	switch t.Op {
	case OpIdent:
		return t.Label
	case OpBuiltin:
		if r, ok := builtinRenderName[t.Label]; ok {
			return r
		}
		return t.Label
	case OpInt, OpFloat:
		if strings.HasPrefix(t.Label, "-") {
			return wrapIf(t.Label, parentPrec > 12)
		}
		return t.Label
	case OpBool, OpPath:
		return t.Label
	case OpNull:
		return "null"
	case OpString:
		return quoteNixString(t.Label)
	case OpOpaque:
		// Wrap opaque expressions conservatively if they might have lower precedence than parent.
		if parentPrec > 0 && !isAtomicOpaque(t.Label) {
			return "(" + t.Label + ")"
		}
		return t.Label
	case OpLam:
		s := fmt.Sprintf("%s: %s", t.Label, t.Children[0].renderPrec(0))
		return wrapIf(s, parentPrec > 0)
	case OpLet:
		// Coalesce nested OpLet into a single `let a = ...; b = ...; in body` ONLY when safe:
		// Nix `let` blocks are mutually recursive and forbid duplicate binding names, so we
		// must stop coalescing if `cur.Label` is already bound in this block or appears free
		// in any earlier binding's RHS.
		var bindings []string
		boundNames := make(map[string]bool)
		earlierRHSFree := make(map[string]bool)
		earlierRHSUnknown := false
		cur := t
		for cur != nil && cur.Op == OpLet && len(cur.Children) == 2 {
			if len(bindings) > 0 && (boundNames[cur.Label] || earlierRHSUnknown || earlierRHSFree[cur.Label]) {
				break
			}
			bindings = append(bindings, fmt.Sprintf("%s = %s;", cur.Label, cur.Children[0].renderPrec(0)))
			boundNames[cur.Label] = true
			rhsFV, unknown := exprTreeFreeVars(cur.Children[0])
			if unknown {
				earlierRHSUnknown = true
			}
			for v := range rhsFV {
				earlierRHSFree[v] = true
			}
			cur = cur.Children[1]
		}
		s := fmt.Sprintf("let %s in %s", strings.Join(bindings, " "), cur.renderPrec(0))
		return wrapIf(s, parentPrec > 0)
	case OpIf:
		s := fmt.Sprintf("if %s then %s else %s",
			t.Children[0].renderPrec(0),
			t.Children[1].renderPrec(0),
			t.Children[2].renderPrec(0))
		return wrapIf(s, parentPrec > 0)
	case OpApp:
		fn := t.Children[0].renderPrec(13)
		arg := t.Children[1].renderPrec(14)
		s := fn + " " + arg
		return wrapIf(s, parentPrec > 13)
	case OpBin:
		prec, rightAssoc := binOpPrec(t.Label)
		leftPrec := prec
		rightPrec := prec + 1
		if rightAssoc {
			leftPrec = prec + 1
			rightPrec = prec
		}
		// Special Nix syntax pitfall: `a - b` vs `a (-b)` or list elems; always space around binary ops.
		s := fmt.Sprintf("%s %s %s", t.Children[0].renderPrec(leftPrec), t.Label, t.Children[1].renderPrec(rightPrec))
		return wrapIf(s, parentPrec > prec)
	case OpUnary:
		if t.Label == "!" {
			s := "!" + t.Children[0].renderPrec(14)
			return wrapIf(s, parentPrec > 7)
		}
		s := "-" + t.Children[0].renderPrec(14)
		return wrapIf(s, parentPrec > 12)
	case OpSelect:
		s := fmt.Sprintf("%s.%s", t.Children[0].renderPrec(14), formatAttrKey(t.Label))
		return wrapIf(s, parentPrec > 14)
	case OpSelectOr:
		s := fmt.Sprintf("%s.%s or %s", t.Children[0].renderPrec(14), formatAttrKey(t.Label), t.Children[1].renderPrec(14))
		return wrapIf(s, parentPrec > 13)
	case OpSelectDyn:
		s := fmt.Sprintf("%s.${%s}", t.Children[0].renderPrec(14), t.Children[1].renderPrec(0))
		return wrapIf(s, parentPrec > 14)
	case OpSelectDynOr:
		s := fmt.Sprintf("%s.${%s} or %s", t.Children[0].renderPrec(14), t.Children[1].renderPrec(0), t.Children[2].renderPrec(14))
		return wrapIf(s, parentPrec > 13)
	case OpHasAttr:
		s := fmt.Sprintf("%s ? %s", t.Children[0].renderPrec(12), formatAttrKey(t.Label))
		return wrapIf(s, parentPrec > 11)
	case OpHasAttrDyn:
		s := fmt.Sprintf("%s ? ${%s}", t.Children[0].renderPrec(12), t.Children[1].renderPrec(0))
		return wrapIf(s, parentPrec > 11)
	case OpList:
		if len(t.Children) == 0 {
			return "[ ]"
		}
		elems := make([]string, len(t.Children))
		for i, c := range t.Children {
			// List elements in Nix must be atomic (precedence 14+); function apps or binops need parens!
			elems[i] = c.renderPrec(14)
		}
		return "[ " + strings.Join(elems, " ") + " ]"
	case OpAttr:
		if len(t.Children) == 0 {
			return "{ }"
		}
		keys := strings.Split(t.Label, "\x00")
		parts := make([]string, len(t.Children))
		for i, c := range t.Children {
			k := ""
			if i < len(keys) {
				k = keys[i]
			}
			parts[i] = fmt.Sprintf("%s = %s;", formatAttrKey(k), c.renderPrec(0))
		}
		return "{ " + strings.Join(parts, " ") + " }"
	default:
		return t.Label
	}
}

func exprTreeFreeVars(t *ExprTree) (map[string]bool, bool) {
	out := make(map[string]bool)
	if t == nil {
		return out, false
	}
	unknown := false
	var walk func(n *ExprTree, bound map[string]bool)
	walk = func(n *ExprTree, bound map[string]bool) {
		if n == nil {
			return
		}
		switch n.Op {
		case OpIdent:
			if !bound[n.Label] {
				out[n.Label] = true
			}
		case OpBuiltin:
			rendered := n.Label
			if r, ok := builtinRenderName[n.Label]; ok {
				rendered = r
			}
			rootVar := rendered
			if idx := strings.IndexByte(rendered, '.'); idx >= 0 {
				rootVar = rendered[:idx]
			}
			if rootVar != "" && !bound[rootVar] {
				out[rootVar] = true
			}
		case OpOpaque:
			pf := nixparse.ParseBytes("<opaque>", []byte(n.Label))
			if pf == nil || pf.Root == nil || len(pf.Errors) > 0 {
				unknown = true
				return
			}
			for v := range collectASTFreeVars(pf.Root) {
				if !bound[v] {
					out[v] = true
				}
			}
		case OpLam:
			if len(n.Children) == 1 {
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				walk(n.Children[0], nextBound)
			}
		case OpLet:
			if len(n.Children) == 2 {
				nextBound := copyBoolMap(bound)
				nextBound[n.Label] = true
				walk(n.Children[0], nextBound)
				walk(n.Children[1], nextBound)
			}
		default:
			for _, c := range n.Children {
				walk(c, bound)
			}
		}
	}
	walk(t, map[string]bool{})
	return out, unknown
}

func unescapeNixString(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			switch raw[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\', '"', '$':
				b.WriteByte(raw[i])
			default:
				b.WriteByte(raw[i])
			}
		} else {
			b.WriteByte(raw[i])
		}
	}
	return b.String()
}

func quoteNixString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte('$')
			}
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func formatAttrKey(k string) string {
	if isValidNixIdent(k) && !isNixKeyword(k) {
		return k
	}
	return quoteNixString(k)
}

func isValidNixIdent(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLetter {
				return false
			}
		} else {
			if !isLetter && !isDigit && c != '-' && c != '\'' {
				return false
			}
		}
	}
	return true
}

func isNixKeyword(s string) bool {
	switch s {
	case "assert", "else", "if", "in", "inherit", "let", "or", "rec", "then", "with":
		return true
	}
	return false
}

func isAtomicOpaque(s string) bool {
	pf := nixparse.ParseBytes("<opaque-atom>", []byte(s))
	if pf == nil || pf.Root == nil || len(pf.Errors) > 0 {
		return false
	}
	switch pf.Root.(type) {
	case *nixparse.Ident, *nixparse.IntLit, *nixparse.FloatLit, *nixparse.StringExpr,
		*nixparse.PathExpr, *nixparse.ParenExpr, *nixparse.ListExpr, *nixparse.AttrSetExpr:
		return true
	}
	return false
}
