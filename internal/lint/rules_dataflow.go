package lint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type foldLeakCtx struct {
	accParam     string
	destructured map[string]bool
	forcedVars   map[string]bool
	forcedFields map[string]bool
	taintedLet   map[string]bool
	aliasField   map[string]string
	leakyFields  map[string]bool
	leakyIndices map[int]bool
	deepForced   bool
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (c *foldLeakCtx) clone() *foldLeakCtx {
	return &foldLeakCtx{
		accParam:     c.accParam,
		destructured: c.destructured,
		forcedVars:   cloneBoolMap(c.forcedVars),
		forcedFields: cloneBoolMap(c.forcedFields),
		taintedLet:   cloneBoolMap(c.taintedLet),
		aliasField:   cloneStringMap(c.aliasField),
		leakyFields:  c.leakyFields,
		leakyIndices: c.leakyIndices,
		deepForced:   c.deepForced,
	}
}

func (c *foldLeakCtx) isBareAccField(e nixparse.Expr) (string, bool) {
	u := nixparse.UnwrapParen(e)
	if id, ok := u.(*nixparse.Ident); ok {
		if c.destructured[id.Name] {
			return id.Name, true
		}
		if f, ok := c.aliasField[id.Name]; ok {
			return f, true
		}
		return "", false
	}
	if sel, ok := u.(*nixparse.SelectExpr); ok && sel.Default == nil && len(sel.Path) == 1 && !sel.Path[0].IsDynamic {
		if c.accParam != "" && isIdentNamed(sel.Target, c.accParam) {
			return sel.Path[0].Static, true
		}
	}
	return "", false
}

func (c *foldLeakCtx) exprDependsOnAcc(e nixparse.Expr) bool {
	fvs := freeVars(e)
	if c.accParam != "" && fvs[c.accParam] {
		return true
	}
	for k := range c.destructured {
		if fvs[k] {
			return true
		}
	}
	for k := range c.taintedLet {
		if fvs[k] && !c.forcedVars[k] {
			return true
		}
	}
	for k := range c.aliasField {
		if fvs[k] {
			return true
		}
	}
	return false
}

func (c *foldLeakCtx) markForcedExpr(e nixparse.Expr, isDeep bool) {
	u := nixparse.UnwrapParen(e)
	if id, ok := u.(*nixparse.Ident); ok {
		if c.accParam != "" && id.Name == c.accParam && isDeep {
			c.deepForced = true
			return
		}
		c.forcedVars[id.Name] = true
		if c.destructured[id.Name] {
			c.forcedFields[id.Name] = true
		}
		if f, ok := c.aliasField[id.Name]; ok {
			c.forcedFields[f] = true
		}
		return
	}
	if f, ok := c.isBareAccField(u); ok {
		c.forcedFields[f] = true
	}
}

// markStrictCondForced records any accumulator field that is guaranteed to be
// forced to WHNF when evaluating a branch or assert condition.
func (c *foldLeakCtx) markStrictCondForced(e nixparse.Expr) {
	u := nixparse.UnwrapParen(e)
	if f, ok := c.isBareAccField(u); ok {
		c.forcedFields[f] = true
		return
	}
	if id, ok := u.(*nixparse.Ident); ok {
		c.forcedVars[id.Name] = true
		return
	}
	switch n := u.(type) {
	case *nixparse.UnaryExpr:
		c.markStrictCondForced(n.Expr)
	case *nixparse.BinaryExpr:
		switch n.Op {
		case nixparse.TokAndAnd, nixparse.TokOrOr:
			// Only LHS is unconditionally evaluated.
			c.markStrictCondForced(n.Left)
		case nixparse.TokEq, nixparse.TokNeq, nixparse.TokLt, nixparse.TokLeq, nixparse.TokGt, nixparse.TokGeq,
			nixparse.TokPlus, nixparse.TokMinus, nixparse.TokStar, nixparse.TokSlash:
			c.markStrictCondForced(n.Left)
			c.markStrictCondForced(n.Right)
		}
	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		if cp, ok := nixparse.StaticCallPath(fn); ok && len(args) == 1 {
			switch shortFnName(cp) {
			case "length", "stringLength", "isAttrs", "isList", "isNull", "isInt", "isBool", "isString", "head", "attrNames":
				c.markStrictCondForced(args[0])
			}
		}
	}
}

func (c *foldLeakCtx) walkReturnExpr(e nixparse.Expr) {
	if c.deepForced || e == nil {
		return
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.AssertExpr:
		c.markStrictCondForced(n.Cond)
		c.walkReturnExpr(n.Body)
		return

	case *nixparse.IfExpr:
		c.markStrictCondForced(n.Cond)
		cThen := c.clone()
		cThen.walkReturnExpr(n.Then)
		cElse := c.clone()
		cElse.walkReturnExpr(n.Else)
		return

	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		if cp, ok := nixparse.StaticCallPath(fn); ok && len(args) == 2 {
			sh := shortFnName(cp)
			if sh == "seq" || sh == "deepSeq" || sh == "traceSeq" {
				c.markForcedExpr(args[0], sh == "deepSeq")
				if !c.deepForced {
					c.walkReturnExpr(args[1])
				}
				return
			}
		}
		return

	case *nixparse.LetExpr:
		sub := c.clone()
		// Process bindings to propagate aliases and tainted let-bound thunks (2 passes for out-of-order Nix let bindings).
		for pass := 0; pass < 2; pass++ {
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					if len(nb.Path) != 1 || nb.Path[0].IsDynamic {
						continue
					}
					name := nb.Path[0].Static
					// Shadowing kills any prior outer binding with the same name.
					if pass == 0 {
						delete(sub.forcedVars, name)
						delete(sub.taintedLet, name)
						delete(sub.aliasField, name)
					}
					if f, ok := sub.isBareAccField(nb.Value); ok {
						sub.aliasField[name] = f
					} else if _, isLam := nixparse.UnwrapParen(nb.Value).(*nixparse.LambdaExpr); !isLam && sub.exprDependsOnAcc(nb.Value) {
						sub.taintedLet[name] = true
					}
				case *nixparse.InheritBinding:
					if nb.From != nil && sub.accParam != "" && isIdentNamed(nb.From, sub.accParam) {
						for _, seg := range nb.Attrs {
							if !seg.IsDynamic {
								sub.aliasField[seg.Static] = seg.Static
							}
						}
					}
				}
			}
		}
		sub.walkReturnExpr(n.Body)
		return

	case *nixparse.AttrSetExpr:
		for _, b := range n.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) != 1 || nb.Path[0].IsDynamic {
					continue
				}
				key := nb.Path[0].Static
				if c.forcedFields[key] {
					continue
				}
				val := nixparse.UnwrapParen(nb.Value)
				// Skip bare passthroughs (`k = acc.k;`, `k = field;`, `k = alias;`) and already-forced vars.
				if _, ok := c.isBareAccField(val); ok {
					continue
				}
				if id, ok := val.(*nixparse.Ident); ok {
					if c.forcedVars[id.Name] {
						continue
					}
					if c.taintedLet[id.Name] {
						c.leakyFields[key] = true
					}
					continue
				}
				// Skip lambda values (builtins.seq on a lambda does not force its body).
				if _, isLam := val.(*nixparse.LambdaExpr); isLam {
					continue
				}
				if c.exprDependsOnAcc(val) {
					c.leakyFields[key] = true
				}
			case *nixparse.InheritBinding:
				// `inherit sum;` where `sum` is an unforced tainted let binding leaks!
				if nb.From == nil {
					for _, seg := range nb.Attrs {
						if seg.IsDynamic {
							continue
						}
						key := seg.Static
						if !c.forcedFields[key] && !c.forcedVars[key] && c.taintedLet[key] {
							c.leakyFields[key] = true
						}
					}
				}
			}
		}
		return

	case *nixparse.ListExpr:
		if len(n.Elems) == 0 || len(n.Elems) > 8 {
			return
		}
		for i, el := range n.Elems {
			uEl := nixparse.UnwrapParen(el)
			if _, ok := c.isBareAccField(uEl); ok {
				continue
			}
			if id, ok := uEl.(*nixparse.Ident); ok {
				if c.forcedVars[id.Name] {
					continue
				}
				if c.taintedLet[id.Name] {
					c.leakyIndices[i] = true
				}
				continue
			}
			if _, isLam := uEl.(*nixparse.LambdaExpr); isLam {
				continue
			}
			if c.exprDependsOnAcc(uEl) {
				c.leakyIndices[i] = true
			}
		}
		return
	}
}

func initAttrSetStaticKeys(e nixparse.Expr) map[string]bool {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok {
		return nil
	}
	keys := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				keys[nb.Path[0].Static] = true
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic {
					keys[seg.Static] = true
				}
			}
		}
	}
	return keys
}

// PERF233: `builtins.foldl'` / `lib.foldlAttrs` WHNF accumulator thunk leak.
// `foldl'` only forces the accumulator to Weak Head Normal Form (the outer attrset or list wrapper),
// leaving fields/elements that recursively depend on `acc` as O(n)-deep unforced thunk towers
// that retain all intermediate `Env`s and cause stack overflow at ~10,000+ elements.
func (a *analyzer) checkFoldlWHNFThunkLeak(app *nixparse.AppExpr, fnName string, stepFn, initExpr nixparse.Expr, isFoldlAttrs bool) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	sh := shortFnName(fnName)
	if !isFoldlAttrs && sh != "foldl'" {
		return
	}
	accLam, ok := nixparse.UnwrapParen(stepFn).(*nixparse.LambdaExpr)
	if !ok {
		return
	}
	accParam := ""
	if accLam.Param != "" && accLam.Param != "_" {
		accParam = accLam.Param
	}
	destructured := make(map[string]bool)
	for _, fm := range accLam.Formals {
		if fm.Name != "" && fm.Name != "_" {
			destructured[fm.Name] = true
		}
	}
	if accParam == "" && len(destructured) == 0 {
		return
	}

	// Unwrap elem lambda (and value lambda for `foldlAttrs`), removing any shadowed accumulator names.
	lam2, ok := nixparse.UnwrapParen(accLam.Body).(*nixparse.LambdaExpr)
	if !ok {
		return
	}
	removeShadowed := func(l *nixparse.LambdaExpr) {
		if l.Param == accParam {
			accParam = ""
		}
		delete(destructured, l.Param)
		for _, fm := range l.Formals {
			if fm.Name == accParam {
				accParam = ""
			}
			delete(destructured, fm.Name)
		}
	}
	removeShadowed(lam2)
	body := lam2.Body
	if isFoldlAttrs {
		lam3, ok := nixparse.UnwrapParen(lam2.Body).(*nixparse.LambdaExpr)
		if !ok {
			return
		}
		removeShadowed(lam3)
		body = lam3.Body
	}
	if accParam == "" && len(destructured) == 0 {
		return
	}

	ctx := &foldLeakCtx{
		accParam:     accParam,
		destructured: destructured,
		forcedVars:   make(map[string]bool),
		forcedFields: make(map[string]bool),
		taintedLet:   make(map[string]bool),
		aliasField:   make(map[string]string),
		leakyFields:  make(map[string]bool),
		leakyIndices: make(map[int]bool),
	}
	ctx.walkReturnExpr(body)
	if ctx.deepForced || (len(ctx.leakyFields) == 0 && len(ctx.leakyIndices) == 0) {
		return
	}

	var fieldList []string
	for k := range ctx.leakyFields {
		fieldList = append(fieldList, k)
	}
	sort.Strings(fieldList)

	var idxList []int
	for idx := range ctx.leakyIndices {
		idxList = append(idxList, idx)
	}
	sort.Ints(idxList)

	var descParts []string
	if len(fieldList) > 0 {
		quoted := make([]string, len(fieldList))
		for i, k := range fieldList {
			quoted[i] = "`" + k + "`"
		}
		descParts = append(descParts, "attrset field(s) "+strings.Join(quoted, ", "))
	}
	if len(idxList) > 0 {
		idxs := make([]string, len(idxList))
		for i, idx := range idxList {
			idxs[i] = fmt.Sprintf("[%d]", idx)
		}
		descParts = append(descParts, "list element(s) "+strings.Join(idxs, ", "))
	}

	// Build opt-in (`Safe: false`) fix when every leaky field is a guaranteed-present attrset field.
	var fix *Fix
	var suggestion string
	if len(fieldList) > 0 && len(idxList) == 0 {
		initKeys := initAttrSetStaticKeys(initExpr)
		canFix := true
		seqTargets := make([]string, 0, len(fieldList))
		for _, k := range fieldList {
			if !isValidNixIdentifier(k) {
				canFix = false
				break
			}
			if destructured[k] {
				seqTargets = append(seqTargets, k)
			} else if accParam != "" && initKeys[k] {
				seqTargets = append(seqTargets, accParam+"."+k)
			} else {
				canFix = false
				break
			}
		}
		if canFix && len(seqTargets) > 0 {
			bodySrc := strings.TrimSpace(a.file.Slice(body.GetSpan()))
			wrapped := bodySrc
			// Wrap from last target to first so fields are forced in deterministic alphabetical order.
			for i := len(seqTargets) - 1; i >= 0; i-- {
				// Wrap body in parens unless it's already an atomic attrset/paren expression.
				arg := wrapped
				if i == len(seqTargets)-1 {
					if _, isAS := nixparse.UnwrapParen(body).(*nixparse.AttrSetExpr); !isAS {
						if _, isP := body.(*nixparse.ParenExpr); !isP {
							arg = "(" + wrapped + ")"
						}
					}
				} else {
					arg = "(" + wrapped + ")"
				}
				wrapped = fmt.Sprintf("builtins.seq %s %s", seqTargets[i], arg)
			}
			suggestion = fmt.Sprintf("Force accumulator fields with `builtins.seq` on each step (e.g. `%s`, or opt in with `-fix-unsafe`).", wrapped)
			fix = &Fix{
				Title: "Force leaky `foldl'` accumulator fields with `builtins.seq` (changes field strictness)",
				Safe:  false,
				Edits: []TextEdit{{Start: body.GetSpan().Start, End: body.GetSpan().End, Replacement: wrapped}},
			}
		}
	}
	if suggestion == "" {
		suggestion = "Force updated accumulator fields/elements with `builtins.seq` on each fold step (e.g. `builtins.seq acc.field { ... }`) to bound thunk depth to O(1)."
	}

	a.emit("PERF233", app.Span,
		fmt.Sprintf("`%s` only forces its accumulator to WHNF; updating %s without `builtins.seq` builds an O(n)-deep unforced thunk tower that retains all intermediate `Env`s and can stack-overflow.", fnName, strings.Join(descParts, " and ")),
		suggestion, fix)
}
