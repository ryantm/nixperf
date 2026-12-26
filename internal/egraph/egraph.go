package egraph

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// EClassID identifies an equivalence class in the E-Graph.
type EClassID int

const InvalidClass EClassID = -1

// OpKind identifies the operator of an E-Node.
type OpKind uint8

const (
	OpIdent OpKind = iota
	OpBuiltin
	OpInt
	OpFloat
	OpString
	OpBool
	OpNull
	OpPath
	OpApp
	OpLam
	OpLet
	OpBin
	OpUnary
	OpIf
	OpSelect
	OpSelectOr
	OpSelectDyn
	OpSelectDynOr
	OpHasAttr
	OpHasAttrDyn
	OpList
	OpAttr
	OpOpaque
)

// ENode is a single expression node whose children are canonical E-Class IDs.
type ENode struct {
	Op       OpKind
	Label    string
	Children []EClassID
}

// Key returns a unique canonical hashcons key for an ENode (assuming canonical children).
func (n ENode) Key() string {
	var b strings.Builder
	b.Grow(16 + len(n.Label) + len(n.Children)*5)
	b.WriteByte(byte(n.Op) + 33)
	b.WriteByte(':')
	b.WriteString(fmt.Sprintf("%d:", len(n.Label)))
	b.WriteString(n.Label)
	for _, c := range n.Children {
		b.WriteByte(',')
		b.WriteString(fmt.Sprintf("%d", c))
	}
	return b.String()
}

// ClassData stores lattice / analysis metadata for an E-Class.
type ClassData struct {
	HasStringLit    bool
	StringLit       string
	HasIntLit       bool
	IntLit          int64
	HasBoolLit      bool
	BoolLit         bool
	IsEmptyList     bool
	IsNonEmptyList  bool
	HasListLen      bool
	ListLen         int
	IsEmptyAttr     bool
	IsNonEmptyAttr  bool
	IsListExpr      bool
	IsAttrExpr      bool
	IsStringExpr    bool
	IsIntExpr       bool
	IsBoolExpr      bool
	IsStrictLam     bool
	AllElemsAttrSet bool
	AllElemsString  bool
	IsPure          bool
}

// EClass holds all equivalent E-Nodes in an equivalence class.
type EClass struct {
	ID      EClassID
	Nodes   []ENode
	Parents []parentRef
	Data    ClassData
}

type parentRef struct {
	node  ENode
	class EClassID
}

// AppliedRule records a rewrite rule firing for explanation & auditability.
type AppliedRule struct {
	Rule        string
	Iteration   int
	Description string
}

// EGraph is a pure-Go Equality Saturation engine tailored for Nix expressions.
type EGraph struct {
	parent   []EClassID
	classes  map[EClassID]*EClass
	hashcons map[string]EClassID
	worklist []EClassID
	nextID   EClassID

	// Scope / environment facts captured during lowering.
	HasLibScope bool
	OuterScope  map[string]bool // variables shadowed or bound in enclosing scopes

	// Limits to guarantee bounded runtime and memory.
	MaxNodes  int
	NodeCount int

	// Fresh variable counter for capture-avoiding alpha-renaming.
	freshCounter int

	// Provenance tracking: rule names that actually merged two distinct e-classes.
	FiredRules []AppliedRule
	firedSet   map[string]bool

	// Opaque free-variable cache (keyed by opaque source text).
	opaqueFreeVars map[string]map[string]bool
}

// New creates a fresh EGraph with safe default limits.
func New() *EGraph {
	return &EGraph{
		classes:        make(map[EClassID]*EClass),
		hashcons:       make(map[string]EClassID),
		MaxNodes:       4000,
		OuterScope:     make(map[string]bool),
		firedSet:       make(map[string]bool),
		opaqueFreeVars: make(map[string]map[string]bool),
	}
}

// Find returns the canonical representative EClassID with path compression.
func (g *EGraph) Find(id EClassID) EClassID {
	if id < 0 || int(id) >= len(g.parent) {
		return InvalidClass
	}
	root := id
	for g.parent[root] != root {
		root = g.parent[root]
	}
	for g.parent[id] != root {
		next := g.parent[id]
		g.parent[id] = root
		id = next
	}
	return root
}

func (g *EGraph) canonicalize(n ENode) ENode {
	if len(n.Children) == 0 {
		return n
	}
	out := ENode{
		Op:       n.Op,
		Label:    n.Label,
		Children: make([]EClassID, len(n.Children)),
	}
	for i, c := range n.Children {
		out.Children[i] = g.Find(c)
	}
	return out
}

// Add inserts an ENode into the EGraph and returns its canonical EClassID.
func (g *EGraph) Add(n ENode) EClassID {
	cn := g.canonicalize(n)
	key := cn.Key()
	if existing, ok := g.hashcons[key]; ok {
		return g.Find(existing)
	}

	id := g.nextID
	g.nextID++
	g.parent = append(g.parent, id)

	ec := &EClass{
		ID:    id,
		Nodes: []ENode{cn},
		Data:  g.computeNodeData(cn),
	}
	g.classes[id] = ec
	g.hashcons[key] = id
	g.NodeCount++

	for _, child := range cn.Children {
		if cc := g.classes[child]; cc != nil {
			cc.Parents = append(cc.Parents, parentRef{node: cn, class: id})
		}
	}
	return id
}

// Union merges two equivalence classes, returning the surviving canonical ID and whether a merge happened.
func (g *EGraph) Union(a, b EClassID) (EClassID, bool) {
	ra, rb := g.Find(a), g.Find(b)
	if ra == rb || ra == InvalidClass || rb == InvalidClass {
		return ra, false
	}
	ca, cb := g.classes[ra], g.classes[rb]
	if ca == nil || cb == nil {
		return ra, false
	}
	// Union by size (keep larger class as root).
	if len(ca.Nodes) < len(cb.Nodes) {
		ra, rb = rb, ra
		ca, cb = cb, ca
	}
	g.parent[rb] = ra
	ca.Nodes = append(ca.Nodes, cb.Nodes...)
	ca.Parents = append(ca.Parents, cb.Parents...)
	ca.Data = mergeClassData(ca.Data, cb.Data)
	delete(g.classes, rb)
	g.worklist = append(g.worklist, ra)
	return ra, true
}

// UnionWithRule merges a and b and records rule provenance if they were distinct.
func (g *EGraph) UnionWithRule(a, b EClassID, ruleName string, iter int, desc string) bool {
	_, merged := g.Union(a, b)
	if merged && ruleName != "" {
		if !g.firedSet[ruleName] {
			g.firedSet[ruleName] = true
			g.FiredRules = append(g.FiredRules, AppliedRule{
				Rule:        ruleName,
				Iteration:   iter,
				Description: desc,
			})
		}
	}
	return merged
}

// Rebuild restores the E-Graph congruence invariant after a batch of unions.
func (g *EGraph) Rebuild() {
	for len(g.worklist) > 0 {
		todo := make(map[EClassID]bool, len(g.worklist))
		for _, id := range g.worklist {
			todo[g.Find(id)] = true
		}
		g.worklist = g.worklist[:0]

		ids := make([]EClassID, 0, len(todo))
		for id := range todo {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

		for _, id := range ids {
			g.repair(id)
		}
	}
	g.propagateData()
}

// propagateData monotonically propagates ClassData lattice facts upward through parent edges
// until a fixpoint is reached (bounded passes for cyclic e-graphs).
func (g *EGraph) propagateData() {
	ids := g.ClassIDs()
	for pass := 0; pass < 8; pass++ {
		changed := false
		for _, id := range ids {
			ec := g.classes[id]
			if ec == nil {
				continue
			}
			cur := ec.Data
			for _, n := range ec.Nodes {
				cur = mergeClassData(cur, g.computeNodeData(n))
			}
			if cur != ec.Data {
				ec.Data = cur
				changed = true
			}
		}
		if !changed {
			break
		}
	}
}

func (g *EGraph) repair(id EClassID) {
	id = g.Find(id)
	ec := g.classes[id]
	if ec == nil {
		return
	}

	// Re-canonicalize hashcons entries for parent nodes and collect congruence merges.
	newParents := make(map[string]parentRef, len(ec.Parents))
	for _, pr := range ec.Parents {
		oldKey := pr.node.Key()
		delete(g.hashcons, oldKey)

		cn := g.canonicalize(pr.node)
		pClass := g.Find(pr.class)
		newKey := cn.Key()

		if existing, ok := g.hashcons[newKey]; ok {
			g.Union(pClass, existing)
		}
		g.hashcons[newKey] = g.Find(pClass)

		if prev, ok := newParents[newKey]; ok {
			g.Union(pClass, prev.class)
		}
		newParents[newKey] = parentRef{node: cn, class: g.Find(pClass)}
	}

	// Re-fetch canonical class in case unions happened above.
	id = g.Find(id)
	ec = g.classes[id]
	if ec == nil {
		return
	}

	// Deduplicate nodes inside ec.
	seen := make(map[string]bool, len(ec.Nodes))
	dedup := make([]ENode, 0, len(ec.Nodes))
	for _, n := range ec.Nodes {
		cn := g.canonicalize(n)
		k := cn.Key()
		if !seen[k] {
			seen[k] = true
			dedup = append(dedup, cn)
			g.hashcons[k] = id
		}
	}
	ec.Nodes = dedup

	ec.Parents = ec.Parents[:0]
	for _, pr := range newParents {
		pr.class = g.Find(pr.class)
		ec.Parents = append(ec.Parents, pr)
	}
}

// Class returns the canonical EClass for id.
func (g *EGraph) Class(id EClassID) *EClass {
	return g.classes[g.Find(id)]
}

// ClassIDs returns all canonical EClassIDs in deterministic sorted order.
func (g *EGraph) ClassIDs() []EClassID {
	ids := make([]EClassID, 0, len(g.classes))
	for id := range g.classes {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// FreshVar allocates a fresh variable name not colliding with any known identifiers.
func (g *EGraph) FreshVar(hint string) string {
	return g.FreshVarAvoiding(hint)
}

// FreshVarAvoiding allocates a fresh variable name not colliding with OuterScope
// or any identifier in the provided avoid sets.
func (g *EGraph) FreshVarAvoiding(hint string, avoid ...map[string]bool) string {
	base := hint
	if base == "" {
		base = "x"
	}
	// Strip trailing digits to keep names clean.
	base = strings.TrimRight(base, "0123456789")
	if base == "" {
		base = "x"
	}
	for {
		g.freshCounter++
		cand := fmt.Sprintf("%s%d", base, g.freshCounter)
		if g.OuterScope[cand] {
			continue
		}
		collides := false
		for _, m := range avoid {
			if m[cand] {
				collides = true
				break
			}
		}
		if !collides {
			return cand
		}
	}
}

func (g *EGraph) computeNodeData(n ENode) ClassData {
	var d ClassData
	switch n.Op {
	case OpString:
		d.HasStringLit = true
		d.StringLit = n.Label
		d.IsStringExpr = true
		d.IsPure = true
	case OpInt:
		if v, err := strconv.ParseInt(n.Label, 10, 64); err == nil {
			d.HasIntLit = true
			d.IntLit = v
			d.IsIntExpr = true
		}
		d.IsPure = true
	case OpFloat, OpNull, OpPath:
		d.IsPure = true
	case OpBool:
		d.HasBoolLit = true
		d.BoolLit = (n.Label == "true")
		d.IsBoolExpr = true
		d.IsPure = true
	case OpList:
		d.IsListExpr = true
		d.HasListLen = true
		d.ListLen = len(n.Children)
		d.IsPure = true // List literal is already in WHNF (elements are lazy thunks).
		if len(n.Children) == 0 {
			d.IsEmptyList = true
		} else {
			d.IsNonEmptyList = true
		}
		allAttr := true
		allStr := true
		for _, ch := range n.Children {
			cc := g.Class(ch)
			if cc == nil || !cc.Data.IsAttrExpr {
				allAttr = false
			}
			if cc == nil || !cc.Data.IsStringExpr {
				allStr = false
			}
		}
		d.AllElemsAttrSet = allAttr
		d.AllElemsString = allStr
	case OpAttr:
		d.IsAttrExpr = true
		d.IsPure = true // Non-rec attrset literal is already in WHNF (values are lazy thunks).
		if len(n.Children) == 0 {
			d.IsEmptyAttr = true
		} else {
			d.IsNonEmptyAttr = true
		}
	case OpHasAttr:
		d.IsBoolExpr = true
		if len(n.Children) == 1 {
			if c := g.Class(n.Children[0]); c != nil && c.Data.IsPure {
				d.IsPure = true
			}
		}
	case OpHasAttrDyn:
		d.IsBoolExpr = true
		if len(n.Children) == 2 {
			c0, c1 := g.Class(n.Children[0]), g.Class(n.Children[1])
			if c0 != nil && c1 != nil && c0.Data.IsPure && c1.Data.IsPure && c1.Data.IsStringExpr {
				d.IsPure = true
			}
		}
	case OpUnary:
		if n.Label == "!" {
			d.IsBoolExpr = true
			if len(n.Children) == 1 {
				if c := g.Class(n.Children[0]); c != nil && c.Data.IsPure && c.Data.IsBoolExpr {
					d.IsPure = true
				}
			}
		} else if n.Label == "-" && len(n.Children) == 1 {
			if c := g.Class(n.Children[0]); c != nil && c.Data.IsIntExpr {
				d.IsIntExpr = true
				if c.Data.IsPure {
					d.IsPure = true
				}
			}
		}
	case OpBin:
		var ld, rd ClassData
		if len(n.Children) == 2 {
			if lc := g.Class(n.Children[0]); lc != nil {
				ld = lc.Data
			}
			if rc := g.Class(n.Children[1]); rc != nil {
				rd = rc.Data
			}
		}
		switch n.Label {
		case "++":
			d.IsListExpr = true
			if ld.IsNonEmptyList || rd.IsNonEmptyList {
				d.IsNonEmptyList = true
			}
			if ld.IsEmptyList && rd.IsEmptyList {
				d.IsEmptyList = true
			}
			if ld.HasListLen && rd.HasListLen {
				d.HasListLen = true
				d.ListLen = ld.ListLen + rd.ListLen
			}
			d.AllElemsAttrSet = ld.AllElemsAttrSet && rd.AllElemsAttrSet
			d.AllElemsString = ld.AllElemsString && rd.AllElemsString
			if ld.IsPure && rd.IsPure && ld.IsListExpr && rd.IsListExpr {
				d.IsPure = true
			}
		case "//":
			d.IsAttrExpr = true
			if ld.IsEmptyAttr && rd.IsEmptyAttr {
				d.IsEmptyAttr = true
			}
			if ld.IsNonEmptyAttr || rd.IsNonEmptyAttr {
				d.IsNonEmptyAttr = true
			}
			if ld.IsPure && rd.IsPure && ld.IsAttrExpr && rd.IsAttrExpr {
				d.IsPure = true
			}
		case "+":
			if ld.IsIntExpr && rd.IsIntExpr {
				d.IsIntExpr = true
				if ld.IsPure && rd.IsPure {
					d.IsPure = true
				}
			}
			if ld.IsStringExpr && rd.IsStringExpr {
				d.IsStringExpr = true
				if ld.IsPure && rd.IsPure {
					d.IsPure = true
				}
			}
		case "-", "*":
			if ld.IsIntExpr && rd.IsIntExpr {
				d.IsIntExpr = true
				if ld.IsPure && rd.IsPure {
					d.IsPure = true
				}
			}
		case "/":
			if ld.IsIntExpr && rd.IsIntExpr {
				d.IsIntExpr = true
				if ld.IsPure && rd.IsPure && rd.HasIntLit && rd.IntLit != 0 {
					d.IsPure = true
				}
			}
		case "&&", "||", "->":
			d.IsBoolExpr = true
			if ld.IsPure && ld.IsBoolExpr && rd.IsPure && rd.IsBoolExpr {
				d.IsPure = true
			}
		case "==", "!=":
			d.IsBoolExpr = true
			if ld.IsPure && rd.IsPure &&
				((ld.IsIntExpr && rd.IsIntExpr) || (ld.IsStringExpr && rd.IsStringExpr) || (ld.IsBoolExpr && rd.IsBoolExpr)) {
				d.IsPure = true
			}
		case "<", "<=", ">", ">=":
			d.IsBoolExpr = true
			if ld.IsPure && rd.IsPure &&
				((ld.IsIntExpr && rd.IsIntExpr) || (ld.IsStringExpr && rd.IsStringExpr)) {
				d.IsPure = true
			}
		}
	case OpIf:
		if len(n.Children) == 3 {
			cc, tc, ec := g.Class(n.Children[0]), g.Class(n.Children[1]), g.Class(n.Children[2])
			if tc != nil && ec != nil {
				td, ed := tc.Data, ec.Data
				d.IsListExpr = td.IsListExpr && ed.IsListExpr
				d.IsAttrExpr = td.IsAttrExpr && ed.IsAttrExpr
				d.IsStringExpr = td.IsStringExpr && ed.IsStringExpr
				d.IsIntExpr = td.IsIntExpr && ed.IsIntExpr
				d.IsBoolExpr = td.IsBoolExpr && ed.IsBoolExpr
				d.AllElemsAttrSet = td.AllElemsAttrSet && ed.AllElemsAttrSet
				d.AllElemsString = td.AllElemsString && ed.AllElemsString
				// Only propagate value/cardinality/purity facts when condition is pure & boolean
				// so `length (if (throw "boom") then [ 1 ] else [ 2 ])` never swallows the throw.
				if cc != nil && cc.Data.IsBoolExpr && cc.Data.IsPure {
					d.IsNonEmptyList = td.IsNonEmptyList && ed.IsNonEmptyList
					d.IsEmptyList = td.IsEmptyList && ed.IsEmptyList
					d.IsEmptyAttr = td.IsEmptyAttr && ed.IsEmptyAttr
					d.IsNonEmptyAttr = td.IsNonEmptyAttr && ed.IsNonEmptyAttr
					if td.HasListLen && ed.HasListLen && td.ListLen == ed.ListLen {
						d.HasListLen = true
						d.ListLen = td.ListLen
					}
					d.IsPure = td.IsPure && ed.IsPure
				}
			}
		}
	case OpLet:
		if len(n.Children) == 2 {
			if bc := g.Class(n.Children[1]); bc != nil {
				d = bc.Data
				// Preserve purity only if bound value is also pure (or unused).
				if d.IsPure {
					if vc := g.Class(n.Children[0]); vc == nil || !vc.Data.IsPure {
						if g.ClassFreeVars(n.Children[1])[n.Label] {
							d.IsPure = false
						}
					}
				}
			}
		}
	case OpLam:
		d.IsPure = true // A lambda is already in WHNF.
		if len(n.Children) == 1 {
			if g.isStrictIn(n.Children[0], n.Label) {
				d.IsStrictLam = true
			}
		}
	case OpApp:
		// Check builtin return types & abstract value propagation at full arity.
		if fnName, args := g.decomposeAppSimple(n); fnName != "" {
			switch fnName {
			case "map":
				if len(args) == 2 {
					d.IsListExpr = true
					if xc := g.Class(args[1]); xc != nil {
						d.IsNonEmptyList = xc.Data.IsNonEmptyList
						d.IsEmptyList = xc.Data.IsEmptyList
						d.HasListLen = xc.Data.HasListLen
						d.ListLen = xc.Data.ListLen
						if fc := g.Class(args[0]); fc != nil && fc.Data.IsPure && xc.Data.IsPure && xc.Data.IsListExpr {
							d.IsPure = true
						}
					}
					if g.lamBodyReturnsAttr(args[0]) {
						d.AllElemsAttrSet = true
					}
				}
			case "reverseList":
				if len(args) == 1 {
					d.IsListExpr = true
					if xc := g.Class(args[0]); xc != nil {
						d.IsNonEmptyList = xc.Data.IsNonEmptyList
						d.IsEmptyList = xc.Data.IsEmptyList
						d.HasListLen = xc.Data.HasListLen
						d.ListLen = xc.Data.ListLen
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
						if xc.Data.IsPure && xc.Data.IsListExpr {
							d.IsPure = true
						}
					}
				}
			case "sort":
				if len(args) == 2 {
					d.IsListExpr = true
					if xc := g.Class(args[1]); xc != nil {
						d.IsNonEmptyList = xc.Data.IsNonEmptyList
						d.IsEmptyList = xc.Data.IsEmptyList
						d.HasListLen = xc.Data.HasListLen
						d.ListLen = xc.Data.ListLen
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
					}
				}
			case "unique":
				if len(args) == 1 {
					d.IsListExpr = true
					if xc := g.Class(args[0]); xc != nil {
						d.IsNonEmptyList = xc.Data.IsNonEmptyList
						d.IsEmptyList = xc.Data.IsEmptyList
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
					}
				}
			case "genList":
				if len(args) == 2 {
					d.IsListExpr = true
					if nc := g.Class(args[1]); nc != nil && nc.Data.HasIntLit && nc.Data.IntLit >= 0 {
						d.HasListLen = true
						d.ListLen = int(nc.Data.IntLit)
						d.IsEmptyList = nc.Data.IntLit == 0
						d.IsNonEmptyList = nc.Data.IntLit > 0
					}
					if g.lamBodyReturnsAttr(args[0]) {
						d.AllElemsAttrSet = true
					}
				}
			case "attrNames":
				if len(args) == 1 {
					d.IsListExpr = true
					d.AllElemsString = true
					if xc := g.Class(args[0]); xc != nil && xc.Data.IsPure && xc.Data.IsAttrExpr {
						d.IsPure = true
					}
				}
			case "tail":
				if len(args) == 1 {
					d.IsListExpr = true
					if xc := g.Class(args[0]); xc != nil {
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
					}
				}
			case "concatLists", "attrValues", "flatten":
				if len(args) == 1 {
					d.IsListExpr = true
				}
			case "filter":
				if len(args) == 2 {
					d.IsListExpr = true
					if xc := g.Class(args[1]); xc != nil {
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
					}
				}
			case "optional":
				if len(args) == 2 {
					d.IsListExpr = true
					if vc := g.Class(args[1]); vc != nil {
						d.AllElemsAttrSet = vc.Data.IsAttrExpr
						d.AllElemsString = vc.Data.IsStringExpr
					}
				}
			case "optionals":
				if len(args) == 2 {
					d.IsListExpr = true
					if xc := g.Class(args[1]); xc != nil {
						d.AllElemsAttrSet = xc.Data.AllElemsAttrSet
						d.AllElemsString = xc.Data.AllElemsString
					}
				}
			case "mapAttrsToList":
				if len(args) == 2 {
					d.IsListExpr = true
					if g.twoArgLamBodyReturnsAttr(args[0]) {
						d.AllElemsAttrSet = true
					}
				}
			case "concatMap", "catAttrs":
				if len(args) == 2 {
					d.IsListExpr = true
				}
			case "listToAttrs":
				if len(args) == 1 {
					d.IsAttrExpr = true
					if xc := g.Class(args[0]); xc != nil {
						d.IsEmptyAttr = xc.Data.IsEmptyList
						d.IsNonEmptyAttr = xc.Data.IsNonEmptyList
					}
				}
			case "mergeAttrsList":
				if len(args) == 1 {
					d.IsAttrExpr = true
				}
			case "mapAttrs":
				if len(args) == 2 {
					d.IsAttrExpr = true
					if sc := g.Class(args[1]); sc != nil {
						d.IsEmptyAttr = sc.Data.IsEmptyAttr
						d.IsNonEmptyAttr = sc.Data.IsNonEmptyAttr
						if fc := g.Class(args[0]); fc != nil && fc.Data.IsPure && sc.Data.IsPure && sc.Data.IsAttrExpr {
							d.IsPure = true
						}
					}
				}
			case "intersectAttrs":
				if len(args) == 2 {
					d.IsAttrExpr = true
					c0, c1 := g.Class(args[0]), g.Class(args[1])
					if c0 != nil && c1 != nil && c0.Data.IsPure && c0.Data.IsAttrExpr && c1.Data.IsPure && c1.Data.IsAttrExpr {
						d.IsPure = true
					}
				}
			case "filterAttrs", "removeAttrs", "groupBy", "partition":
				if len(args) == 2 {
					d.IsAttrExpr = true
				}
			case "toString":
				if len(args) == 1 {
					d.IsStringExpr = true
				}
			case "concatStringsSep", "concatMapStrings":
				if len(args) == 2 {
					d.IsStringExpr = true
				}
			case "concatMapStringsSep":
				if len(args) == 3 {
					d.IsStringExpr = true
				}
			case "length":
				if len(args) == 1 {
					d.IsIntExpr = true
					if xc := g.Class(args[0]); xc != nil && xc.Data.IsPure && xc.Data.IsListExpr {
						d.IsPure = true
					}
				}
			case "count":
				if len(args) == 2 {
					d.IsIntExpr = true
				}
			case "isList", "isAttrs", "isString", "isInt", "isBool", "isNull":
				if len(args) == 1 {
					d.IsBoolExpr = true
					if xc := g.Class(args[0]); xc != nil && xc.Data.IsPure {
						d.IsPure = true
					}
				}
			case "hasAttr":
				if len(args) == 2 {
					d.IsBoolExpr = true
					c0, c1 := g.Class(args[0]), g.Class(args[1])
					if c0 != nil && c1 != nil && c0.Data.IsPure && c0.Data.IsStringExpr && c1.Data.IsPure && c1.Data.IsAttrExpr {
						d.IsPure = true
					}
				}
			case "elem", "any", "all":
				if len(args) == 2 {
					d.IsBoolExpr = true
				}
			}
		}
	}
	return d
}

// lamBodyReturnsAttr returns true if id contains a 1-arg lambda whose body is statically an attrset.
func (g *EGraph) lamBodyReturnsAttr(id EClassID) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpLam && len(n.Children) == 1 {
			if bc := g.Class(n.Children[0]); bc != nil && bc.Data.IsAttrExpr {
				return true
			}
		}
	}
	return false
}

// twoArgLamBodyReturnsAttr returns true if id contains a 2-arg lambda whose body is statically an attrset.
func (g *EGraph) twoArgLamBodyReturnsAttr(id EClassID) bool {
	ec := g.Class(id)
	if ec == nil {
		return false
	}
	for _, l1 := range ec.Nodes {
		if l1.Op == OpLam && len(l1.Children) == 1 {
			if g.lamBodyReturnsAttr(l1.Children[0]) {
				return true
			}
		}
	}
	return false
}

// isPurePredicate returns true if predClass contains a 1-arg lambda whose body cannot
// execute throw/abort/assert or unknown function calls (so fusing filter into short-circuiting
// any/all cannot swallow an error from a throwing predicate on later elements).
func (g *EGraph) isPurePredicate(predClass EClassID) bool {
	ec := g.Class(predClass)
	if ec == nil {
		return false
	}
	for _, n := range ec.Nodes {
		if n.Op == OpLam && len(n.Children) == 1 {
			params := map[string]bool{n.Label: true}
			visited := make(map[EClassID]bool)
			if g.isPurePredicateBody(n.Children[0], params, visited, 0) {
				return true
			}
		}
	}
	return false
}

func (g *EGraph) isPurePredicateBody(id EClassID, pureParams map[string]bool, visited map[EClassID]bool, depth int) bool {
	if depth > 24 || id == InvalidClass || visited[id] {
		return false
	}
	id = g.Find(id)
	ec := g.classes[id]
	if ec == nil {
		return false
	}
	if ec.Data.IsPure {
		return true
	}
	visited[id] = true
	defer delete(visited, id)

	for _, n := range ec.Nodes {
		switch n.Op {
		case OpInt, OpFloat, OpString, OpBool, OpNull, OpPath:
			return true
		case OpIdent:
			if pureParams[n.Label] {
				return true
			}
		case OpHasAttr:
			if len(n.Children) == 1 && g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) {
				return true
			}
		case OpHasAttrDyn:
			if len(n.Children) == 2 &&
				g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) &&
				g.isPurePredicateBody(n.Children[1], pureParams, visited, depth+1) {
				return true
			}
		case OpUnary:
			if len(n.Children) == 1 && (n.Label == "!" || n.Label == "-") &&
				g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) {
				return true
			}
		case OpBin:
			if len(n.Children) == 2 {
				switch n.Label {
				case "==", "!=", "<", "<=", ">", ">=", "&&", "||", "->", "+", "-", "*", "++", "//":
					if g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) &&
						g.isPurePredicateBody(n.Children[1], pureParams, visited, depth+1) {
						return true
					}
				case "/":
					if rc := g.Class(n.Children[1]); rc != nil && rc.Data.HasIntLit && rc.Data.IntLit != 0 &&
						g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) {
						return true
					}
				}
			}
		case OpIf:
			if len(n.Children) == 3 &&
				g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) &&
				g.isPurePredicateBody(n.Children[1], pureParams, visited, depth+1) &&
				g.isPurePredicateBody(n.Children[2], pureParams, visited, depth+1) {
				return true
			}
		case OpLet:
			if len(n.Children) == 2 && g.isPurePredicateBody(n.Children[0], pureParams, visited, depth+1) {
				nextParams := copyBoolMap(pureParams)
				nextParams[n.Label] = true
				if g.isPurePredicateBody(n.Children[1], nextParams, visited, depth+1) {
					return true
				}
			}
		case OpList, OpAttr:
			return true
		case OpApp:
			if fnName, args := g.decomposeAppSimple(n); fnName != "" {
				switch fnName {
				case "isList", "isAttrs", "isString", "isInt", "isBool", "isNull",
					"length", "attrNames", "attrValues", "toString":
					if len(args) == 1 && g.isPurePredicateBody(args[0], pureParams, visited, depth+1) {
						return true
					}
				case "hasAttr", "elem":
					if len(args) == 2 &&
						g.isPurePredicateBody(args[0], pureParams, visited, depth+1) &&
						g.isPurePredicateBody(args[1], pureParams, visited, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// isStrictIn returns true if evaluating e-class `id` to WHNF is guaranteed to force `param` to WHNF
// (i.e., `f ⊥ = ⊥` in Nix call-by-need semantics).
func (g *EGraph) isStrictIn(id EClassID, param string) bool {
	visited := make(map[EClassID]bool)
	return g.isStrictInRec(g.Find(id), param, visited, 0)
}

func (g *EGraph) isStrictInRec(id EClassID, param string, visited map[EClassID]bool, depth int) bool {
	if depth > 24 || id == InvalidClass || visited[id] {
		return false
	}
	ec := g.classes[id]
	if ec == nil {
		return false
	}
	visited[id] = true
	defer delete(visited, id)

	for _, n := range ec.Nodes {
		switch n.Op {
		case OpIdent:
			if n.Label == param {
				return true
			}
		case OpUnary:
			if len(n.Children) == 1 && g.isStrictInRec(g.Find(n.Children[0]), param, visited, depth+1) {
				return true
			}
		case OpBin:
			if len(n.Children) == 2 {
				l, r := g.Find(n.Children[0]), g.Find(n.Children[1])
				switch n.Label {
				case "+", "-", "*", "/", "++", "//", "==", "!=", "<", "<=", ">", ">=":
					if g.isStrictInRec(l, param, visited, depth+1) || g.isStrictInRec(r, param, visited, depth+1) {
						return true
					}
				case "&&", "||", "->":
					// Short-circuiting: strictly forces left operand first.
					if g.isStrictInRec(l, param, visited, depth+1) {
						return true
					}
				}
			}
		case OpIf:
			if len(n.Children) == 3 {
				c, t, e := g.Find(n.Children[0]), g.Find(n.Children[1]), g.Find(n.Children[2])
				if g.isStrictInRec(c, param, visited, depth+1) {
					return true
				}
				if g.isStrictInRec(t, param, visited, depth+1) && g.isStrictInRec(e, param, visited, depth+1) {
					return true
				}
			}
		case OpSelect, OpSelectOr, OpHasAttr, OpHasAttrDyn, OpSelectDynOr:
			if len(n.Children) >= 1 && g.isStrictInRec(g.Find(n.Children[0]), param, visited, depth+1) {
				return true
			}
		case OpSelectDyn:
			if len(n.Children) == 2 {
				if g.isStrictInRec(g.Find(n.Children[0]), param, visited, depth+1) ||
					g.isStrictInRec(g.Find(n.Children[1]), param, visited, depth+1) {
					return true
				}
			}
		case OpLet:
			if len(n.Children) == 2 && n.Label != param {
				val, body := g.Find(n.Children[0]), g.Find(n.Children[1])
				if g.isStrictInRec(body, param, visited, depth+1) {
					return true
				}
				if g.isStrictInRec(body, n.Label, visited, depth+1) && g.isStrictInRec(val, param, visited, depth+1) {
					return true
				}
			}
		case OpApp:
			if len(n.Children) == 2 {
				fn, arg := g.Find(n.Children[0]), g.Find(n.Children[1])
				// Application always forces the function expression to WHNF.
				if g.isStrictInRec(fn, param, visited, depth+1) {
					return true
				}
				// Compositional strictness: applying a provably strict lambda forces its argument.
				if fnEC := g.classes[fn]; fnEC != nil && fnEC.Data.IsStrictLam {
					if g.isStrictInRec(arg, param, visited, depth+1) {
						return true
					}
				}
				// Known strict builtin argument positions.
				if fnName, args := g.decomposeAppSimple(n); fnName != "" {
					if g.isStrictInBuiltinArgs(fnName, args, param, visited, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (g *EGraph) isStrictInBuiltinArgs(fnName string, args []EClassID, param string, visited map[EClassID]bool, depth int) bool {
	check := func(idx int) bool {
		return idx < len(args) && g.isStrictInRec(g.Find(args[idx]), param, visited, depth)
	}
	switch fnName {
	case "length", "head", "tail", "attrNames", "attrValues", "toString",
		"isList", "isAttrs", "isString", "isInt", "isBool", "isNull",
		"reverseList", "concatLists", "listToAttrs", "unique", "flatten", "mergeAttrsList":
		return len(args) == 1 && check(0)
	case "map", "filter", "concatMap", "elem", "any", "all",
		"mapAttrs", "filterAttrs", "mapAttrsToList", "sort", "groupBy",
		"partition", "concatMapStrings", "count", "genList":
		return len(args) == 2 && check(1)
	case "elemAt", "hasAttr", "catAttrs", "concatStringsSep", "intersectAttrs", "removeAttrs":
		return len(args) == 2 && (check(0) || check(1))
	case "optional", "optionals":
		return len(args) == 2 && check(0)
	case "concatMapStringsSep":
		return len(args) == 3 && (check(0) || check(2))
	case "foldl'", "foldl", "foldr":
		return len(args) == 3 && check(2)
	}
	return false
}

func (g *EGraph) decomposeAppSimple(n ENode) (string, []EClassID) {
	if n.Op != OpApp || len(n.Children) != 2 {
		return "", nil
	}
	var args []EClassID
	args = append(args, n.Children[1])
	cur := g.Find(n.Children[0])
	for depth := 0; depth < 6; depth++ {
		ec := g.classes[cur]
		if ec == nil {
			return "", nil
		}
		for _, cn := range ec.Nodes {
			if cn.Op == OpBuiltin {
				// reverse args
				for i, j := 0, len(args)-1; i < j; i, j = i+1, j-1 {
					args[i], args[j] = args[j], args[i]
				}
				return cn.Label, args
			}
		}
		foundApp := false
		for _, cn := range ec.Nodes {
			if cn.Op == OpApp && len(cn.Children) == 2 {
				args = append(args, cn.Children[1])
				cur = g.Find(cn.Children[0])
				foundApp = true
				break
			}
		}
		if !foundApp {
			return "", nil
		}
	}
	return "", nil
}

func mergeClassData(a, b ClassData) ClassData {
	out := a
	if !out.HasStringLit && b.HasStringLit {
		out.HasStringLit = true
		out.StringLit = b.StringLit
	}
	if !out.HasIntLit && b.HasIntLit {
		out.HasIntLit = true
		out.IntLit = b.IntLit
	}
	if !out.HasBoolLit && b.HasBoolLit {
		out.HasBoolLit = true
		out.BoolLit = b.BoolLit
	}
	if !out.HasListLen && b.HasListLen {
		out.HasListLen = true
		out.ListLen = b.ListLen
	}
	out.IsEmptyList = a.IsEmptyList || b.IsEmptyList
	out.IsNonEmptyList = a.IsNonEmptyList || b.IsNonEmptyList
	out.IsEmptyAttr = a.IsEmptyAttr || b.IsEmptyAttr
	out.IsNonEmptyAttr = a.IsNonEmptyAttr || b.IsNonEmptyAttr
	out.IsListExpr = a.IsListExpr || b.IsListExpr
	out.IsAttrExpr = a.IsAttrExpr || b.IsAttrExpr
	out.IsStringExpr = a.IsStringExpr || b.IsStringExpr
	out.IsIntExpr = a.IsIntExpr || b.IsIntExpr
	out.IsBoolExpr = a.IsBoolExpr || b.IsBoolExpr
	out.IsStrictLam = a.IsStrictLam || b.IsStrictLam
	out.AllElemsAttrSet = a.AllElemsAttrSet || b.AllElemsAttrSet
	out.AllElemsString = a.AllElemsString || b.AllElemsString
	out.IsPure = a.IsPure || b.IsPure
	return out
}

// NodeFreeVars computes the exact free variables of an ENode (using best-effort traversal up to bounded depth).
func (g *EGraph) ClassFreeVars(id EClassID) map[string]bool {
	visited := make(map[EClassID]bool)
	return g.classFreeVarsRec(g.Find(id), visited)
}

func (g *EGraph) classFreeVarsRec(id EClassID, visited map[EClassID]bool) map[string]bool {
	id = g.Find(id)
	out := make(map[string]bool)
	if id == InvalidClass || visited[id] {
		return out
	}
	visited[id] = true
	ec := g.classes[id]
	if ec == nil || len(ec.Nodes) == 0 {
		return out
	}
	// Use the first (original/simplest) node in the e-class to compute free variables.
	// Since all rewrites preserve semantics, free variables of any member are a sound approximation;
	// taking the union over all non-cyclic nodes guarantees we never accidentally capture a variable.
	for _, n := range ec.Nodes {
		switch n.Op {
		case OpIdent:
			out[n.Label] = true
		case OpOpaque:
			if fvs, ok := g.opaqueFreeVars[n.Label]; ok {
				for v := range fvs {
					out[v] = true
				}
			}
		case OpLam:
			if len(n.Children) == 1 {
				sub := g.classFreeVarsRec(n.Children[0], visited)
				for v := range sub {
					if v != n.Label {
						out[v] = true
					}
				}
			}
		case OpLet:
			if len(n.Children) == 2 {
				valFV := g.classFreeVarsRec(n.Children[0], visited)
				bodyFV := g.classFreeVarsRec(n.Children[1], visited)
				for v := range valFV {
					if v != n.Label {
						out[v] = true
					}
				}
				for v := range bodyFV {
					if v != n.Label {
						out[v] = true
					}
				}
			}
		default:
			for _, c := range n.Children {
				for v := range g.classFreeVarsRec(c, visited) {
					out[v] = true
				}
			}
		}
	}
	return out
}

// Subst performs capture-avoiding substitution of `varName -> replClass` inside a single representative tree of `bodyClass`.
// Returns InvalidClass if substitution cannot be completed safely (e.g. opaque node containing varName or cycle).
func (g *EGraph) Subst(bodyClass EClassID, varName string, replClass EClassID) EClassID {
	replFV := g.ClassFreeVars(replClass)
	visited := make(map[EClassID]bool)
	return g.substRec(g.Find(bodyClass), varName, g.Find(replClass), replFV, visited, 0)
}

func (g *EGraph) substRec(id EClassID, varName string, replClass EClassID, replFV map[string]bool, visited map[EClassID]bool, depth int) EClassID {
	if depth > 40 || g.NodeCount >= g.MaxNodes {
		return InvalidClass
	}
	id = g.Find(id)
	ec := g.classes[id]
	if ec == nil || len(ec.Nodes) == 0 {
		return InvalidClass
	}
	// Fast path: if varName does not occur free in id at all, return id unchanged!
	if !g.ClassFreeVars(id)[varName] {
		return id
	}
	if visited[id] {
		return InvalidClass
	}
	visited[id] = true
	defer delete(visited, id)

	// Pick the smallest non-cyclic node in ec (prefer non-opaque).
	var chosen *ENode
	for i := range ec.Nodes {
		n := &ec.Nodes[i]
		if n.Op == OpOpaque {
			if chosen == nil {
				chosen = n
			}
			continue
		}
		if chosen == nil || chosen.Op == OpOpaque || len(n.Children) < len(chosen.Children) {
			chosen = n
		}
	}
	if chosen == nil {
		return InvalidClass
	}
	n := *chosen

	switch n.Op {
	case OpIdent:
		if n.Label == varName {
			return replClass
		}
		return id
	case OpOpaque:
		// Cannot safely substitute inside an opaque textual chunk if varName is free inside it.
		if fvs, ok := g.opaqueFreeVars[n.Label]; ok && fvs[varName] {
			return InvalidClass
		}
		return id
	case OpLam:
		if len(n.Children) != 1 {
			return InvalidClass
		}
		param := n.Label
		if param == varName {
			return id // shadowed
		}
		body := n.Children[0]
		if replFV[param] {
			// Alpha-rename param to avoid capture!
			bodyFV := g.ClassFreeVars(body)
			fresh := g.FreshVarAvoiding(param, bodyFV, replFV)
			freshID := g.Add(ENode{Op: OpIdent, Label: fresh})
			renamedBody := g.substRec(body, param, freshID, map[string]bool{fresh: true}, visited, depth+1)
			if renamedBody == InvalidClass {
				return InvalidClass
			}
			param = fresh
			body = renamedBody
		}
		newBody := g.substRec(body, varName, replClass, replFV, visited, depth+1)
		if newBody == InvalidClass {
			return InvalidClass
		}
		return g.Add(ENode{Op: OpLam, Label: param, Children: []EClassID{newBody}})
	case OpLet:
		if len(n.Children) != 2 {
			return InvalidClass
		}
		bound := n.Label
		if bound == varName {
			return id // shadowed in recursive Nix let
		}
		val, body := n.Children[0], n.Children[1]
		if replFV[bound] {
			valFV := g.ClassFreeVars(val)
			bodyFV := g.ClassFreeVars(body)
			fresh := g.FreshVarAvoiding(bound, valFV, bodyFV, replFV)
			freshID := g.Add(ENode{Op: OpIdent, Label: fresh})
			rVal := g.substRec(val, bound, freshID, map[string]bool{fresh: true}, visited, depth+1)
			rBody := g.substRec(body, bound, freshID, map[string]bool{fresh: true}, visited, depth+1)
			if rVal == InvalidClass || rBody == InvalidClass {
				return InvalidClass
			}
			bound = fresh
			val = rVal
			body = rBody
		}
		newVal := g.substRec(val, varName, replClass, replFV, visited, depth+1)
		newBody := g.substRec(body, varName, replClass, replFV, visited, depth+1)
		if newVal == InvalidClass || newBody == InvalidClass {
			return InvalidClass
		}
		return g.Add(ENode{Op: OpLet, Label: bound, Children: []EClassID{newVal, newBody}})
	default:
		if len(n.Children) == 0 {
			return id
		}
		newChildren := make([]EClassID, len(n.Children))
		for i, c := range n.Children {
			sc := g.substRec(c, varName, replClass, replFV, visited, depth+1)
			if sc == InvalidClass {
				return InvalidClass
			}
			newChildren[i] = sc
		}
		return g.Add(ENode{Op: n.Op, Label: n.Label, Children: newChildren})
	}
}

// CountVarOccurrences counts lexical occurrences of varName in the simplest representative of id.
// Returns -1 if variable might appear inside an opaque node or under a cycle.
func (g *EGraph) CountVarOccurrences(id EClassID, varName string) int {
	visited := make(map[EClassID]bool)
	return g.countVarRec(g.Find(id), varName, visited, 0)
}

func (g *EGraph) countVarRec(id EClassID, varName string, visited map[EClassID]bool, depth int) int {
	if depth > 40 {
		return -1
	}
	id = g.Find(id)
	ec := g.classes[id]
	if ec == nil || len(ec.Nodes) == 0 {
		return -1
	}
	if visited[id] {
		return -1
	}
	visited[id] = true
	defer delete(visited, id)

	n := ec.Nodes[0]
	switch n.Op {
	case OpIdent:
		if n.Label == varName {
			return 1
		}
		return 0
	case OpOpaque:
		if fvs, ok := g.opaqueFreeVars[n.Label]; ok && fvs[varName] {
			return -1
		}
		return 0
	case OpLam:
		if n.Label == varName {
			return 0
		}
		// Inside a lambda, a use may execute 0..many times! Mark as >= 2 if present.
		sub := g.countVarRec(n.Children[0], varName, visited, depth+1)
		if sub < 0 {
			return -1
		}
		if sub > 0 {
			return 2
		}
		return 0
	case OpLet:
		if n.Label == varName {
			return 0
		}
		c1 := g.countVarRec(n.Children[0], varName, visited, depth+1)
		c2 := g.countVarRec(n.Children[1], varName, visited, depth+1)
		if c1 < 0 || c2 < 0 {
			return -1
		}
		return c1 + c2
	default:
		total := 0
		for _, c := range n.Children {
			sub := g.countVarRec(c, varName, visited, depth+1)
			if sub < 0 {
				return -1
			}
			total += sub
		}
		return total
	}
}
