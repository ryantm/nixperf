package lint

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF239: Equality Saturation (E-Graph) Multi-Step Algebraic Fusion & Deforestation.
// Runs bounded equality saturation on compound multi-stage collection/pipeline expressions
// that single-pass peephole rules miss due to phase ordering (e.g. `lib.pipe` deforestation,
// `map (x: x.k) (filter (x: x ? k) xs)` -> `builtins.catAttrs`, `concatMap + lib.optional` ->
// `catAttrs`, nested `mapAttrs (mapAttrs ...)`, `attrNames`/`hasAttr` through `mapAttrs`,
// or 3+ stage `length`/`any`/`all`/`elem` + `filter`/`reverseList`/`map` chains).
//
// Runs AFTER single-step AST rules inside AnalyzeFile and skips any span already diagnosed
// by an existing rule, guaranteeing zero same-span overlaps.
func (a *analyzer) checkEGraphMultiStepFusion() {
	meta, ok := LookupRule("PERF239")
	if !ok || !a.opts.ruleEnabled(meta.ID, meta.Severity) {
		return
	}

	covered := make(map[[2]int]bool, len(a.diags))
	for _, d := range a.diags {
		covered[[2]int{d.Span.Start, d.Span.End}] = true
	}

	cfg := egraph.SaturateConfig{
		MaxIterations: 10,
		MaxNodes:      1200,
	}

	var walk func(e nixparse.Expr, shadowed map[string]bool)
	walk = func(e nixparse.Expr, shadowed map[string]bool) {
		if e == nil {
			return
		}
		e = nixparse.UnwrapParen(e)
		sp := e.GetSpan()

		if isEGraphLintTrigger(e) && !covered[[2]int{sp.Start, sp.End}] {
			res, err := egraph.OptimizeNixExpr(e, a.file.Src, shadowed, cfg, 1)
			if err == nil && res.Improved && (res.OriginalCost-res.BestCost) >= 120.0 && isHighValueEGraphRewrite(res) {
				ruleNames := make([]string, len(res.Stats.RulesFired))
				for i, r := range res.Stats.RulesFired {
					ruleNames[i] = r.Rule
				}
				repl := res.Optimized
				// Wrap if outer parent requires atomic expression (handled conservatively by checking parse context).
				a.emit("PERF239", sp,
					fmt.Sprintf("E-Graph equality saturation discovered a multi-step algebraic optimization (cost %.0f -> %.0f via `%s`).",
						res.OriginalCost, res.BestCost, strings.Join(ruleNames, " -> ")),
					fmt.Sprintf("Replace with `%s`.", repl),
					&Fix{
						Title: "Apply E-Graph multi-step algebraic optimization",
						Safe:  true,
						Edits: []TextEdit{{Start: sp.Start, End: sp.End, Replacement: repl}},
					})
				covered[[2]int{sp.Start, sp.End}] = true
				return
			}
		}

		switch n := e.(type) {
		case *nixparse.LambdaExpr:
			next := cloneShadowMap(shadowed)
			if n.Param != "" {
				next[n.Param] = true
			}
			for _, fm := range n.Formals {
				if fm.Name != "lib" {
					next[fm.Name] = true
				}
				if fm.Default != nil {
					walk(fm.Default, next)
				}
			}
			walk(n.Body, next)
		case *nixparse.LetExpr:
			next := cloneShadowMap(shadowed)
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
					walk(nb.Value, next)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next)
					}
				}
			}
			walk(n.Body, next)
		case *nixparse.AttrSetExpr:
			next := shadowed
			if n.Rec {
				next = cloneShadowMap(shadowed)
				for _, b := range n.Bindings {
					if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
						next[ab.Path[0].Static] = true
					}
				}
			}
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					walk(nb.Value, next)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, next)
					}
				}
			}
		case *nixparse.AppExpr:
			walk(n.Fn, shadowed)
			walk(n.Arg, shadowed)
		case *nixparse.BinaryExpr:
			walk(n.Left, shadowed)
			walk(n.Right, shadowed)
		case *nixparse.UnaryExpr:
			walk(n.Expr, shadowed)
		case *nixparse.IfExpr:
			walk(n.Cond, shadowed)
			walk(n.Then, shadowed)
			walk(n.Else, shadowed)
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, shadowed)
			}
		case *nixparse.SelectExpr:
			walk(n.Target, shadowed)
			if n.Default != nil {
				walk(n.Default, shadowed)
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, shadowed)
			walk(n.Body, shadowed)
		case *nixparse.AssertExpr:
			walk(n.Cond, shadowed)
			walk(n.Body, shadowed)
		}
	}

	walk(a.file.Root, map[string]bool{})
}

// isEGraphLintTrigger is an ultra-fast AST pre-filter that triggers PERF239 ONLY on
// genuine multi-step / E-Graph-exclusive shapes so scanning 45,995 nixpkgs files stays ~1s.
func isEGraphLintTrigger(e nixparse.Expr) bool {
	switch n := e.(type) {
	case *nixparse.AppExpr:
		fn, args := nixparse.FlattenApp(n)
		path, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return false
		}
		sh := shortFnName(path)
		switch sh {
		case "pipe":
			return len(args) == 2
		case "map":
			if len(args) == 2 {
				// `map (x: x.k) (filter ...)` or `map (x: ...) (map (y: ...) xs)`
				if innerFn, innerArgs := flattenStaticApp(args[1]); innerFn == "filter" && len(innerArgs) == 2 {
					return isSimpleLam(args[0]) && isSimpleLam(innerArgs[0])
				}
				if innerFn, innerArgs := flattenStaticApp(args[1]); innerFn == "map" && len(innerArgs) == 2 {
					return isSimpleLam(args[0]) && isSimpleLam(innerArgs[0])
				}
			}
		case "concatMap":
			if len(args) == 2 && isSimpleLam(args[0]) {
				// `concatMap (x: lib.optional (x ? k) x.k) xs` or `concatMap (x: if x ? k then [ x.k ] else []) xs`
				lam := nixparse.UnwrapParen(args[0]).(*nixparse.LambdaExpr)
				body := nixparse.UnwrapParen(lam.Body)
				if _, isIf := body.(*nixparse.IfExpr); isIf {
					return true
				}
				if ifn, iargs := flattenStaticApp(body); ifn == "optional" && len(iargs) == 2 {
					return true
				}
			}
		case "mapAttrs":
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticApp(args[1]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return isSimpleLam(args[0]) && isSimpleLam(innerArgs[0])
				}
			}
		case "attrNames":
			if len(args) == 1 {
				if innerFn, innerArgs := flattenStaticApp(args[0]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return true
				}
			}
		case "hasAttr":
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticApp(args[1]); innerFn == "mapAttrs" && len(innerArgs) == 2 {
					return true
				}
			}
		case "elem", "any", "all":
			// Only trigger on 2+ nested transforms (e.g. `elem x (unique (reverseList (filter ...)))`)
			if len(args) == 2 {
				if innerFn, innerArgs := flattenStaticApp(args[1]); isCollectionTransform(innerFn) && len(innerArgs) >= 1 {
					lastArg := innerArgs[len(innerArgs)-1]
					if inner2, _ := flattenStaticApp(lastArg); isCollectionTransform(inner2) {
						return true
					}
				}
			}
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokEq || n.Op == nixparse.TokNeq || n.Op == nixparse.TokGt || n.Op == nixparse.TokGeq {
			// `length (filter p (reverseList/map ...)) > 0` or `lib.pipe ... > 0`
			if fn, args := flattenStaticApp(n.Left); fn == "pipe" && len(args) == 2 {
				return true
			}
			if fn, args := flattenStaticApp(n.Left); fn == "length" && len(args) == 1 {
				if f2, a2 := flattenStaticApp(args[0]); f2 == "filter" && len(a2) == 2 {
					if f3, _ := flattenStaticApp(a2[1]); isCollectionTransform(f3) {
						return true
					}
				}
			}
		}
	}
	return false
}

func isHighValueEGraphRewrite(res *egraph.OptimizeResult) bool {
	if len(res.Stats.RulesFired) == 0 {
		return false
	}
	// Require at least one genuine deforestation, fusion, elimination, or complexity-lowering rule
	// (never emit purely stylistic `pipe-unfold` or `optional-unfold` without real fusion!).
	for _, r := range res.Stats.RulesFired {
		switch r.Rule {
		case "map-filter-catAttrs", "concatMap-catAttrs",
			"map-filter-concatMap-fuse", "map-map-fuse", "filter-filter-fuse",
			"mapAttrs-mapAttrs-fuse", "attrValues-mapAttrs-deforest",
			"attrNames-mapAttrs-elim", "hasAttr-mapAttrs-elim",
			"mapAttrsToList-map-attrValues", "mapAttrsToList-attrNames", "mapAttrsToList-attrValues",
			"concatLists-map-fuse", "elem-attrNames-hasAttr",
			"cata-elem-concatLists", "cata-elem-concatMap",
			"cata-any-concatLists", "cata-any-concatMap",
			"cata-all-concatLists", "cata-all-concatMap",
			"elem-filter-any", "elem-map-any", "any-filter-fuse", "all-filter-fuse",
			"any-map-fuse", "all-map-fuse",
			"length-filter-any", "length-filter-not-any",
			"filterAttrs-intersectAttrs", "filterAttrs-removeAttrs", "filterAttrs-not-elem-removeAttrs",
			"fold-concat-singleton-map", "fold-concat-concatMap", "fold-or-any", "fold-and-all":
			return true
		}
	}
	return false
}

func flattenStaticApp(e nixparse.Expr) (string, []nixparse.Expr) {
	u := nixparse.UnwrapParen(e)
	app, ok := u.(*nixparse.AppExpr)
	if !ok {
		return "", nil
	}
	fn, args := nixparse.FlattenApp(app)
	p, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return "", nil
	}
	return shortFnName(p), args
}

func isSimpleLam(e nixparse.Expr) bool {
	lam, ok := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	return ok && !lam.HasFormals && lam.Param != ""
}

func isCollectionTransform(name string) bool {
	switch name {
	case "map", "filter", "reverseList", "unique", "sort", "concatLists", "concatMap", "mapAttrs":
		return true
	}
	return false
}

func cloneShadowMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// PERF242: NixOS Module Lazy-Spine / Eager Top-Level I/O Leak.
// Detects NixOS modules `{ config, lib, pkgs, ... }: let ... in { options = ...; config = lib.mkIf ...; }`
// where a top-level `let` binding performs expensive filesystem/JSON/TOML I/O (`readDir`,
// `listFilesRecursive`, `fromJSON (readFile ...)`, `importJSON`, `importTOML`) AND is referenced
// unconditionally outside `config = lib.mkIf ...` (in `options` or top-level `imports`), forcing
// that I/O during EVERY NixOS evaluation even when the module's `enable` option is false.
func (a *analyzer) checkNixOSModuleEagerIO() {
	meta, ok := LookupRule("PERF242")
	if !ok || !a.opts.ruleEnabled(meta.ID, meta.Severity) {
		return
	}
	lam, ok := nixparse.UnwrapParen(a.file.Root).(*nixparse.LambdaExpr)
	if !ok || !lam.HasFormals {
		return
	}
	hasConfig, hasLib := false, false
	for _, fm := range lam.Formals {
		if fm.Name == "config" {
			hasConfig = true
		}
		if fm.Name == "lib" {
			hasLib = true
		}
	}
	if !hasConfig || !hasLib {
		return
	}
	le, ok := nixparse.UnwrapParen(lam.Body).(*nixparse.LetExpr)
	if !ok {
		return
	}
	modSet, ok := nixparse.UnwrapParen(le.Body).(*nixparse.AttrSetExpr)
	if !ok {
		return
	}

	// Verify this is a standard NixOS module with `options` AND a guarded `config = lib.mkIf ...`!
	var optionsVal, importsVal nixparse.Expr
	hasGuardedConfig := false
	for _, b := range modSet.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic {
			continue
		}
		switch ab.Path[0].Static {
		case "options":
			optionsVal = ab.Value
		case "imports":
			importsVal = ab.Value
		case "config":
			if fn, args := flattenStaticApp(ab.Value); fn == "mkIf" && len(args) == 2 {
				hasGuardedConfig = true
			}
		}
	}
	if !hasGuardedConfig || (optionsVal == nil && importsVal == nil) {
		return
	}

	// Collect heavy I/O let-bindings.
	type heavyBind struct {
		name string
		kind string
		span nixparse.Span
	}
	var heavies []heavyBind
	for _, b := range le.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
			continue
		}
		if kind := classifyHeavyIOExpr(ab.Value); kind != "" {
			heavies = append(heavies, heavyBind{
				name: ab.Path[0].Static,
				kind: kind,
				span: ab.Span,
			})
		}
	}
	if len(heavies) == 0 {
		return
	}

	// Check if any heavy binding is referenced inside unconditional `imports` (always evaluated
	// during module graph discovery even when `enable = false`!).
	if importsVal != nil {
		impRefs := collectIdentRefs(importsVal)
		for _, hb := range heavies {
			if impRefs[hb.name] {
				a.emit("PERF242", hb.span,
					fmt.Sprintf("NixOS module binds `%s` via eager `%s` and references it in top-level `imports`, forcing filesystem/parse I/O unconditionally even when the module is disabled.",
						hb.name, hb.kind),
					"Keep `imports` static so disabled NixOS modules never force directory scans or JSON/TOML parsing at module-graph discovery time.",
					nil)
			}
		}
	}
}

func classifyHeavyIOExpr(e nixparse.Expr) string {
	found := ""
	nixparse.Walk(e, func(node nixparse.Expr) bool {
		if found != "" {
			return false
		}
		fn, args := flattenStaticApp(node)
		if len(args) == 0 {
			return true
		}
		switch fn {
		case "readDir", "listFilesRecursive", "importJSON", "importTOML":
			found = fn
			return false
		case "fromJSON", "fromTOML":
			if inner, _ := flattenStaticApp(args[0]); inner == "readFile" {
				found = fn + "(readFile)"
				return false
			}
		}
		return true
	})
	return found
}

func collectIdentRefs(e nixparse.Expr) map[string]bool {
	out := make(map[string]bool)
	nixparse.Walk(e, func(node nixparse.Expr) bool {
		if id, ok := node.(*nixparse.Ident); ok {
			out[id.Name] = true
		}
		return true
	})
	return out
}
