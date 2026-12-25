package lint

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF215: `builtins.length [ a b c ]` -> `3` and `builtins.tail [ a b c ]` -> `[ b c ]`.
func (a *analyzer) checkStaticLengthOrTailLiteralList(app *nixparse.AppExpr, fnName, short string, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok {
		return
	}
	switch short {
	case "length":
		repl := strconv.Itoa(len(lst.Elems))
		a.emit("PERF215", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list allocates the list just to compute a constant length.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with constant `%s`.", repl),
			&Fix{
				Title: "Fold `builtins.length` on literal list into integer literal",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	case "tail":
		if len(lst.Elems) == 0 || len(lst.Elems) > 32 {
			return
		}
		repl := formatListSlice(a.file, lst.Elems[1:])
		a.emit("PERF215", app.Span,
			fmt.Sprintf("`%s` on a %d-element literal list allocates both the full list and a sliced copy.", fnName, len(lst.Elems)),
			fmt.Sprintf("Replace with `%s` directly.", repl),
			&Fix{
				Title: "Fold `builtins.tail` on literal list",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
	}
}

// PERF216: `builtins.attrValues { b = 2; a = x; }` -> `[ x 2 ]` (sorted lexicographically by key).
func (a *analyzer) checkStaticAttrValuesLiteral(app *nixparse.AppExpr, fnName string, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	as, ok := nixparse.UnwrapParen(setArg).(*nixparse.AttrSetExpr)
	if !ok || as.Rec || len(as.Bindings) > 32 {
		return
	}
	type kv struct {
		key string
		val nixparse.Expr
	}
	items := make([]kv, 0, len(as.Bindings))
	seen := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" || ab.Value == nil {
			return
		}
		k := ab.Path[0].Static
		if seen[k] {
			return
		}
		seen[k] = true
		items = append(items, kv{key: k, val: ab.Value})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	var repl string
	if len(items) == 0 {
		repl = "[ ]"
	} else {
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = formatAsArg(a.file, it.val)
		}
		repl = "[ " + strings.Join(parts, " ") + " ]"
	}
	a.emit("PERF216", app.Span,
		fmt.Sprintf("`%s` on a plain static attrset literal allocates an attrset just to extract its values into a list.", fnName),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.attrValues` on plain attrset literal into list literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

func staticAttrSetTopKeys(e nixparse.Expr) (map[string]bool, bool) {
	as, ok := nixparse.UnwrapParen(e).(*nixparse.AttrSetExpr)
	if !ok || as.Rec {
		return nil, false
	}
	keys := make(map[string]bool, len(as.Bindings))
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static == "" {
			return nil, false
		}
		keys[ab.Path[0].Static] = true
	}
	return keys, true
}

// PERF217: `{ a = 1; b = x; } ? a` and `builtins.hasAttr "a" { a = 1; b = x; }` -> `true` / `false`.
func (a *analyzer) checkStaticHasAttrOpLiteral(ha *nixparse.HasAttrExpr) {
	if a.hasOverlappingFix(ha.Span) || len(ha.Path) != 1 || ha.Path[0].IsDynamic || ha.Path[0].Static == "" {
		return
	}
	keys, ok := staticAttrSetTopKeys(ha.Target)
	if !ok {
		return
	}
	repl := "false"
	if keys[ha.Path[0].Static] {
		repl = "true"
	}
	a.emit("PERF217", ha.Span,
		fmt.Sprintf("Checking `? %s` on a plain static attrset literal allocates the attrset just to return `%s`.", ha.Path[0].Static, repl),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: "Fold `?` attribute test on static attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: ha.Span.Start, End: ha.Span.End, Replacement: repl}},
		})
}

func (a *analyzer) checkStaticHasAttrCallLiteral(app *nixparse.AppExpr, fnName string, keyArg, setArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	key, ok := staticDoubleQuotedString(keyArg)
	if !ok {
		return
	}
	keys, ok := staticAttrSetTopKeys(setArg)
	if !ok {
		return
	}
	repl := "false"
	if keys[key] {
		repl = "true"
	}
	a.emit("PERF217", app.Span,
		fmt.Sprintf("`%s %q` on a plain static attrset literal allocates the attrset just to return `%s`.", fnName, key, repl),
		fmt.Sprintf("Replace with constant `%s`.", repl),
		&Fix{
			Title: "Fold `builtins.hasAttr` on static attrset literal",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF218: `builtins.genList f 0` -> `[ ]`.
func (a *analyzer) checkEmptyGenListZero(app *nixparse.AppExpr, fnName string, countArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) || !isIntLitZero(countArg) {
		return
	}
	a.emit("PERF218", app.Span,
		fmt.Sprintf("`%s f 0` invokes `genList` with count 0 and always returns `[ ]`.", fnName),
		"Replace with `[ ]`.",
		&Fix{
			Title: "Replace `builtins.genList f 0` with `[ ]`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: "[ ]"}},
		})
}
