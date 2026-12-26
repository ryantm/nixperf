package absint

import (
	"fmt"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// analyzeNixOSModule detects NixOS module files (`{ config, lib, pkgs, ... }:` or
// `{ config, pkgs, ... }:` or `{ config, lib, ... }:`) and runs high-precision,
// Nix-laziness-accurate static checks for `evalModules` evaluation bottlenecks:
//   - nixos_unconditional_eval
//   - nixos_mkmerge_loop
//   - nixos_submodule_fanout
func analyzeNixOSModule(f *nixparse.File) []Finding {
	if f == nil || f.Root == nil {
		return nil
	}
	lam, ok := nixparse.UnwrapParen(f.Root).(*nixparse.LambdaExpr)
	if !ok || !lam.HasFormals {
		return nil
	}
	hasConfig, hasLib, hasPkgs := false, false, false
	for _, fm := range lam.Formals {
		switch fm.Name {
		case "config":
			hasConfig = true
		case "lib":
			hasLib = true
		case "pkgs":
			hasPkgs = true
		}
	}
	if !hasConfig || (!hasLib && !hasPkgs) {
		return nil
	}

	// Unwrap outer let / with / assert wrappers, collecting top-level let bindings.
	topLets := make(map[string]nixparse.Expr)
	modBody := unwrapModuleBody(lam.Body, topLets)
	if modBody == nil {
		return nil
	}
	if !looksLikeModuleBodyExpr(modBody) {
		return nil
	}

	na := &nixosAnalyzer{
		file:    f,
		topLets: topLets,
		seen:    make(map[findingKey]bool),
	}

	na.checkUnconditionalEval(modBody)
	na.checkMkMergeLoops(modBody)
	na.checkSubmoduleFanout(modBody)

	return na.findings
}

type nixosAnalyzer struct {
	file     *nixparse.File
	topLets  map[string]nixparse.Expr
	findings []Finding
	seen     map[findingKey]bool
}

func (na *nixosAnalyzer) emit(span nixparse.Span, fnName, kind string, cost Poly, explanation, suggestion string) {
	pos := nixparse.Pos{Line: 1, Col: 1}
	if na.file != nil && na.file.Lines != nil {
		pos = na.file.Lines.LineCol(span.Start)
	}
	file := "<expr>"
	if na.file != nil && na.file.Path != "" {
		file = na.file.Path
	}
	if fnName == "" {
		fnName = "<module>"
	}
	key := findingKey{file: file, line: pos.Line, col: pos.Col, kind: kind}
	if na.seen[key] {
		return
	}
	na.seen[key] = true
	na.findings = append(na.findings, Finding{
		File:         file,
		Line:         pos.Line,
		Col:          pos.Col,
		FunctionName: fnName,
		Kind:         kind,
		BigO:         cost.BigO(),
		Polynomial:   cost.String(),
		Explanation:  explanation,
		Suggestion:   suggestion,
	})
}

func unwrapModuleBody(e nixparse.Expr, topLets map[string]nixparse.Expr) nixparse.Expr {
	cur := nixparse.UnwrapParen(e)
	for depth := 0; depth < 16 && cur != nil; depth++ {
		switch n := cur.(type) {
		case *nixparse.LetExpr:
			for _, b := range n.Bindings {
				if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
					topLets[ab.Path[0].Static] = ab.Value
				}
			}
			cur = nixparse.UnwrapParen(n.Body)
		case *nixparse.WithExpr:
			cur = nixparse.UnwrapParen(n.Body)
		case *nixparse.AssertExpr:
			cur = nixparse.UnwrapParen(n.Body)
		default:
			return cur
		}
	}
	return cur
}

func looksLikeModuleBodyExpr(e nixparse.Expr) bool {
	if e == nil {
		return false
	}
	switch n := nixparse.UnwrapParen(e).(type) {
	case *nixparse.AttrSetExpr:
		return true
	case *nixparse.BinaryExpr:
		return n.Op == nixparse.TokUpdate
	case *nixparse.AppExpr:
		if _, _, ok := matchMkIf(n); ok {
			return true
		}
		if _, ok := matchMkMerge(n); ok {
			return true
		}
		if cp, ok := callPathOfApp(n); ok {
			short := shortBuiltinName(cp)
			if short == "seq" || short == "deepSeq" || short == "optionalAttrs" {
				return true
			}
		}
	}
	return false
}

// --- Check 1: nixos_unconditional_eval ---

func (na *nixosAnalyzer) checkUnconditionalEval(modBody nixparse.Expr) {
	u := nixparse.UnwrapParen(modBody)

	// 1a. Top-level builtins.seq / deepSeq wrapping the module forces its first argument unconditionally.
	if app, ok := u.(*nixparse.AppExpr); ok {
		if cp, ok := callPathOfApp(app); ok {
			short := shortBuiltinName(cp)
			if short == "seq" || short == "deepSeq" {
				na.emit(
					app.Span,
					"<module>",
					KindNixOSUnconditionalEval,
					PolyN(1),
					fmt.Sprintf("Top-level `%s` forces evaluation unconditionally during NixOS `evalModules`, even when this module is disabled.", cp),
					"Remove top-level `seq`/`deepSeq` and let Nix laziness defer evaluation inside `lib.mkIf cfg.enable { ... }`.",
				)
			} else if isOptionalAttrsPath(cp) {
				na.emit(
					app.Span,
					"<module>",
					KindNixOSUnconditionalEval,
					PolyN(1),
					fmt.Sprintf("Top-level `%s` forces its condition unconditionally to compute module keys during `evalModules` (and risks infinite recursion on `config.*`).", cp),
					"Replace top-level `lib.optionalAttrs cond { ... }` with `lib.mkIf cond { ... }` so module evaluation stays lazy.",
				)
			}
		}
		return
	}

	// 1b. Top-level module attrset update (`{ ... } // ...`) forces both operands' keys unconditionally.
	if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokUpdate {
		if reason, hit := na.exprHasSpineForcing(bin.Left, 0); hit {
			na.emit(
				bin.Span,
				"<module>",
				KindNixOSUnconditionalEval,
				PolyN(1),
				fmt.Sprintf("Top-level module `//` forces `%s` unconditionally during `evalModules` just to discover module attributes.", reason),
				"Use `lib.mkMerge [ { ... } (lib.mkIf cond { ... }) ]` inside `config` instead of top-level `//`.",
			)
		} else if reason, hit := na.exprHasSpineForcing(bin.Right, 0); hit {
			na.emit(
				bin.Span,
				"<module>",
				KindNixOSUnconditionalEval,
				PolyN(1),
				fmt.Sprintf("Top-level module `//` forces `%s` unconditionally during `evalModules` just to discover module attributes.", reason),
				"Use `lib.mkMerge [ { ... } (lib.mkIf cond { ... }) ]` inside `config` instead of top-level `//`.",
			)
		}
		return
	}

	as, ok := u.(*nixparse.AttrSetExpr)
	if !ok {
		return
	}

	hasEnableOpt := moduleDeclaresEnableOption(as)

	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 {
			continue
		}

		// Dynamic attribute key directly on the top-level module attrset forces evaluation at load time.
		if ab.Path[0].IsDynamic {
			na.emit(
				ab.Span,
				"<module>",
				KindNixOSUnconditionalEval,
				PolyN(1),
				"Dynamic attribute name `${...}` on the top-level module attrset is strictly forced by NixOS `evalModules` before any `mkIf` guard.",
				"Move dynamic attribute sets under a concrete option inside `config = lib.mkIf cfg.enable { ... }`.",
			)
			continue
		}

		topKey := ab.Path[0].Static
		switch topKey {
		case "imports":
			na.checkImportsExpr(ab.Value, ab.Span)

		case "options":
			na.checkOptionsBinding(ab)

		case "config":
			na.checkConfigExpr(ab.Value, ab.Span, hasEnableOpt)
		}
	}
}

func (na *nixosAnalyzer) checkImportsExpr(val nixparse.Expr, span nixparse.Span) {
	if val == nil {
		return
	}
	// Check expensive IO (readDir/readFile/fromJSON/listFilesRecursive) in imports.
	if ioName, hit := na.findThroughLets(val, matchExpensiveIO, 0); hit {
		na.emit(
			span,
			"imports",
			KindNixOSUnconditionalEval,
			PolyN(1),
			fmt.Sprintf("`imports` unconditionally forces `%s` for every NixOS evaluation before any module options are merged.", ioName),
			"Replace dynamic filesystem/JSON scanning in `imports` with an explicit static module list `[ ./a.nix ./b.nix ]`.",
		)
		return
	}
	// Check pkgs.* referenced in imports (forces nixpkgs evaluation unconditionally / infinite recursion).
	if na.findPkgsThroughLets(val, 0) {
		na.emit(
			span,
			"imports",
			KindNixOSUnconditionalEval,
			PolyN(1),
			"`imports` references `pkgs`, forcing unconditional `nixpkgs` evaluation (or infinite recursion) during `evalModules` module collection.",
			"Never depend on `pkgs` inside `imports`; use static relative module paths or `modulesPath` instead.",
		)
		return
	}
	// Check dynamic list construction (`++ (map ...)` or top-level `map`/`filter`/`concatMap`/`genList`/`attrNames`) in imports.
	if opName, hit := na.findDynamicImportsOp(val, 0); hit {
		na.emit(
			span,
			"imports",
			KindNixOSUnconditionalEval,
			PolyN(1),
			fmt.Sprintf("`imports` dynamically computes module paths via `%s`, which `evalModules` must strictly force on every evaluation.", opName),
			"List imported module paths statically where possible so `evalModules` avoids dynamic list construction.",
		)
	}
}

func (na *nixosAnalyzer) checkOptionsBinding(ab *nixparse.AttrBinding) {
	// Dynamic segment in `options.${...}` forces evaluation during option schema collection.
	for _, seg := range ab.Path[1:] {
		if seg.IsDynamic {
			na.emit(
				ab.Span,
				"options",
				KindNixOSUnconditionalEval,
				PolyN(1),
				"Dynamic attribute name `${...}` in `options` forces evaluation unconditionally during NixOS option declaration.",
				"Declare static option names and use `lib.types.attrsOf` for dynamic user-supplied keys.",
			)
			break
		}
	}

	// Inspect `mkOption { ... }` calls inside options for forced IO or pkgs in description/default.
	nixparse.Walk(ab.Value, func(cur nixparse.Expr) bool {
		app, ok := cur.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, args := nixparse.FlattenApp(app)
		cp, ok := nixparse.StaticCallPath(fn)
		if !ok || len(args) < 1 {
			return true
		}
		short := shortBuiltinName(cp)
		if short != "mkOption" {
			return true
		}
		optSet, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr)
		if !ok {
			return true
		}
		for _, ob := range optSet.Bindings {
			oab, ok := ob.(*nixparse.AttrBinding)
			if !ok || len(oab.Path) != 1 || oab.Path[0].IsDynamic {
				continue
			}
			field := oab.Path[0].Static
			switch field {
			case "description", "defaultText":
				if ioName, hit := na.findThroughLets(oab.Value, matchExpensiveIO, 0); hit {
					na.emit(
						oab.Span,
						"options."+field,
						KindNixOSUnconditionalEval,
						PolyN(1),
						fmt.Sprintf("`mkOption` `%s` calls `%s`, forcing I/O during NixOS option declaration/documentation evaluation.", field, ioName),
						"Use a static string description instead of reading/parsing files in option metadata.",
					)
				} else if na.findPkgsThroughLets(oab.Value, 0) {
					na.emit(
						oab.Span,
						"options."+field,
						KindNixOSUnconditionalEval,
						PolyN(1),
						fmt.Sprintf("`mkOption` `%s` evaluates `pkgs.*`, forcing package attributes during NixOS option metadata evaluation.", field),
						"Use `lib.literalExpression` or a static string in `description`/`defaultText` instead of referencing `pkgs.*` directly.",
					)
				}
			case "default":
				if ioName, hit := na.findThroughLets(oab.Value, matchExpensiveIO, 0); hit {
					na.emit(
						oab.Span,
						"options.default",
						KindNixOSUnconditionalEval,
						PolyN(1),
						fmt.Sprintf("`mkOption` `default` calls `%s`, forcing expensive I/O whenever this option is evaluated.", ioName),
						"Avoid `readDir`/`readFile`/`fromJSON` in option defaults; compute derived files lazily inside `config = lib.mkIf cfg.enable { ... }`.",
					)
				}
			}
		}
		return true
	})
}

func (na *nixosAnalyzer) checkConfigExpr(cfgVal nixparse.Expr, span nixparse.Span, hasEnableOpt bool) {
	if cfgVal == nil {
		return
	}
	u := unwrapLocalLetWith(cfgVal, na.topLets)
	if u == nil {
		return
	}

	// If `config = lib.mkIf cond { ... }`, the entire config body is properly guarded!
	if _, _, isIf := matchMkIf(u); isIf {
		return
	}

	// `config = builtins.seq ...` forces eagerly outside mkIf.
	if app, ok := u.(*nixparse.AppExpr); ok {
		if cp, ok := callPathOfApp(app); ok {
			short := shortBuiltinName(cp)
			if short == "seq" || short == "deepSeq" {
				na.emit(
					app.Span,
					"config",
					KindNixOSUnconditionalEval,
					PolyN(1),
					fmt.Sprintf("Unguarded `config` uses `%s` outside `lib.mkIf`, forcing evaluation unconditionally during `evalModules`.", cp),
					"Guard conditional configuration with `lib.mkIf cfg.enable { ... }` instead of top-level `seq`.",
				)
				return
			}
			if isOptionalAttrsPath(cp) {
				na.emit(
					app.Span,
					"config",
					KindNixOSUnconditionalEval,
					PolyN(1),
					fmt.Sprintf("Top-level `config = %s ...` strictly forces the condition to determine config attribute names during `evalModules` (and can trigger infinite recursion).", cp),
					"Replace `config = lib.optionalAttrs cond { ... }` with `config = lib.mkIf cond { ... }`.",
				)
				return
			}
		}
	}

	// `config = { ... } // (lib.optionalAttrs ...)` forces the RHS to compute top-level config keys.
	if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokUpdate {
		if reason, hit := na.exprHasSpineForcing(bin.Left, 0); hit {
			na.emit(
				bin.Span,
				"config",
				KindNixOSUnconditionalEval,
				PolyN(1),
				fmt.Sprintf("Top-level `config = ... // ...` forces `%s` unconditionally during `evalModules` to compute config keys.", reason),
				"Use `config = lib.mkMerge [ { ... } (lib.mkIf cond { ... }) ];` instead of `//` on top-level `config`.",
			)
			return
		}
		if reason, hit := na.exprHasSpineForcing(bin.Right, 0); hit {
			na.emit(
				bin.Span,
				"config",
				KindNixOSUnconditionalEval,
				PolyN(1),
				fmt.Sprintf("Top-level `config = ... // ...` forces `%s` unconditionally during `evalModules` to compute config keys.", reason),
				"Use `config = lib.mkMerge [ { ... } (lib.mkIf cond { ... }) ];` instead of `//` on top-level `config`.",
			)
			return
		}
	}

	// `config = lib.mkMerge [ ... ]`: inspect each list element individually (skipping mkIf-guarded elements!).
	if mergeArg, isMerge := matchMkMerge(u); isMerge {
		if list, ok := nixparse.UnwrapParen(mergeArg).(*nixparse.ListExpr); ok {
			for _, elem := range list.Elems {
				na.checkConfigExpr(elem, elem.GetSpan(), hasEnableOpt)
			}
		}
		return
	}

	// `config = { ... }` (unguarded attrset): check top-level dynamic keys, and if the module
	// defines an `enable` option, check direct unguarded readDir/readFile/fromJSON outside mkIf.
	if as, ok := u.(*nixparse.AttrSetExpr); ok {
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) == 0 {
				continue
			}
			if ab.Path[0].IsDynamic {
				na.emit(
					ab.Span,
					"config",
					KindNixOSUnconditionalEval,
					PolyN(1),
					"Dynamic attribute name `${...}` directly on unguarded `config` is strictly forced by NixOS `evalModules` before `mkIf`.",
					"Wrap the dynamic attribute definition inside `lib.mkIf cfg.enable { ... }` under a concrete option path.",
				)
				continue
			}
			if hasEnableOpt {
				// Only flag unguarded IO in `config` when the binding value itself is NOT guarded by `mkIf`
				// and directly invokes `readDir`/`readFile`/`fromJSON` (not lazy unused let bindings).
				if _, _, isIf := matchMkIf(ab.Value); !isIf {
					if ioName, hit := findDirectUnguardedIO(ab.Value); hit {
						na.emit(
							ab.Span,
							"config."+ab.Path[0].Static,
							KindNixOSUnconditionalEval,
							PolyN(1),
							fmt.Sprintf("Module declares an `enable` option, but `config.%s` calls `%s` outside `lib.mkIf`, forcing I/O even when disabled.", ab.Path[0].Static, ioName),
							"Wrap this configuration block inside `lib.mkIf cfg.enable { ... }` so it is only evaluated when enabled.",
						)
					}
				}
			}
		}
	}
}

// --- Check 2: nixos_mkmerge_loop ---

func (na *nixosAnalyzer) checkMkMergeLoops(modBody nixparse.Expr) {
	nixparse.Walk(modBody, func(cur nixparse.Expr) bool {
		app, ok := cur.(*nixparse.AppExpr)
		if !ok {
			return true
		}

		// Pattern 2a: `foldl'` / `foldl` / `foldr` whose step function calls `mkMerge`.
		if foldKind, opExpr, _, _, isFold := matchFoldCall(app); isFold {
			if exprContainsMkMerge(opExpr) {
				na.emit(
					app.Span,
					foldKind,
					KindNixOSMkMergeLoop,
					PolyN2(1),
					fmt.Sprintf("`%s` builds nested `lib.mkMerge` values iteratively on every element, creating an O(N) deep merge tree with O(N^2) `evalModules` merge overhead.", foldKind),
					"Build a single flat list of definitions with `map` / `lib.mapAttrsToList` and pass it once to `lib.mkMerge`.",
				)
				return false
			}
		}

		// Pattern 2b & 2c: `lib.mkMerge <arg>` where `<arg>` is:
		//   - a fold accumulating with `++` or `//`
		//   - a loop (`map`/`forEach`/`concatMap`/`mapAttrsToList`/`genList`) producing nested `mkMerge`
		//   - a nested loop (loop inside loop) producing `mkMerge` or `mkIf`
		mergeArg, isMerge := matchMkMerge(app)
		if !isMerge {
			return true
		}
		argU := nixparse.UnwrapParen(mergeArg)

		if foldKind, opExpr, _, _, isFold := matchFoldCall(argU); isFold {
			if growOp, grows := exprHasAccumGrowOp(opExpr); grows {
				na.emit(
					app.Span,
					"mkMerge",
					KindNixOSMkMergeLoop,
					PolyN2(1),
					fmt.Sprintf("`lib.mkMerge` receives a list/attrset built via `%s` with `%s`, causing O(N^2) copying on top of module merging.", foldKind, growOp),
					"Replace the `"+foldKind+"` accumulation with a single `map` or `builtins.concatMap` passed directly to `lib.mkMerge`.",
				)
				return false
			}
		}

		if loopName, cbExpr, isLoop := matchLoopCall(argU); isLoop {
			if exprContainsMkMerge(cbExpr) {
				na.emit(
					app.Span,
					"mkMerge",
					KindNixOSMkMergeLoop,
					PolyN2(1),
					fmt.Sprintf("`lib.mkMerge` wraps `%s` whose callback produces nested `lib.mkMerge` values per element, causing quadratic module-merge blowup.", loopName),
					"Flatten the inner `lib.mkMerge` using `builtins.concatMap` (or `lib.concatLists`) and call `lib.mkMerge` once at the outer level.",
				)
				return false
			}
			if innerLoop, hasNested := callbackHasNestedLoopWithModuleCombinator(cbExpr); hasNested {
				na.emit(
					app.Span,
					"mkMerge",
					KindNixOSMkMergeLoop,
					PolyN2(1),
					fmt.Sprintf("`lib.mkMerge` wraps nested loops (`%s` -> `%s`) producing module `mkMerge`/`mkIf` fragments, causing quadratic module-merge fanout.", loopName, innerLoop),
					"Consolidate nested loops into a single `builtins.listToAttrs` / `lib.mapAttrs` or pre-group definitions before calling `lib.mkMerge`.",
				)
				return false
			}
		}

		return true
	})
}

// --- Check 3: nixos_submodule_fanout ---

func (na *nixosAnalyzer) checkSubmoduleFanout(modBody nixparse.Expr) {
	// Track declared attrsOf/listOf submodule options for Pattern 3b.
	var outerSubmoduleSpan nixparse.Span
	hasAttrsOfSubmodule := false

	// Pattern 3a: `attrsOf (submodule ...)` or `listOf (submodule ...)` nested inside
	// another `attrsOf (submodule ...)` or `listOf (submodule ...)`.
	nixparse.Walk(modBody, func(cur nixparse.Expr) bool {
		outerKind, subArg, ok := matchCollectionSubmodule(cur)
		if !ok {
			return true
		}
		if outerKind == "attrsOf" || outerKind == "lazyAttrsOf" {
			hasAttrsOfSubmodule = true
			if outerSubmoduleSpan.Start == 0 && outerSubmoduleSpan.End == 0 {
				outerSubmoduleSpan = cur.GetSpan()
			}
		}

		// Follow single top-level `let` alias if `subArg` is an identifier (e.g. `types.submodule vhostOpts`).
		bodyExpr := subArg
		if id, isId := nixparse.UnwrapParen(subArg).(*nixparse.Ident); isId {
			if bound, found := na.topLets[id.Name]; found {
				bodyExpr = bound
			}
		}

		// Search inside `bodyExpr` for a nested `attrsOf`/`listOf` submodule.
		foundInner := false
		innerKind := ""
		nixparse.Walk(bodyExpr, func(inner nixparse.Expr) bool {
			if foundInner || inner == cur {
				return false
			}
			if ik, _, ok2 := matchCollectionSubmodule(inner); ok2 {
				foundInner = true
				innerKind = ik
				return false
			}
			return true
		})

		if foundInner {
			na.emit(
				cur.GetSpan(),
				"options",
				KindNixOSSubmoduleFanout,
				PolyN2(1),
				fmt.Sprintf("Nested `types.%s (types.submodule ...)` inside `types.%s (types.submodule ...)` causes O(M*K) recursive `evalModules` fanout across every outer and inner entry.", innerKind, outerKind),
				"Flatten nested submodule collections into a single `lib.types.attrsOf` keyed by composite name, or use `lib.types.lazyAttrsOf` / a freeform type (`pkgs.formats.json`) for inner entries.",
			)
			return false
		}
		return true
	})

	// Pattern 3b: Module declares `attrsOf (submodule ...)` AND unconditionally runs
	// `config = lib.mkMerge (mapAttrsToList/map ...)` outside any `mkIf` guard.
	if hasAttrsOfSubmodule {
		if as, ok := nixparse.UnwrapParen(modBody).(*nixparse.AttrSetExpr); ok {
			for _, b := range as.Bindings {
				ab, ok := b.(*nixparse.AttrBinding)
				if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic || ab.Path[0].Static != "config" {
					continue
				}
				cfgU := unwrapLocalLetWith(ab.Value, na.topLets)
				if _, _, isIf := matchMkIf(cfgU); isIf {
					continue
				}
				if mergeArg, isMerge := matchMkMerge(cfgU); isMerge {
					if loopName, _, isLoop := matchLoopCall(mergeArg); isLoop {
						na.emit(
							ab.Span,
							"config",
							KindNixOSSubmoduleFanout,
							PolyN2(1),
							fmt.Sprintf("Module declares `types.attrsOf (types.submodule ...)` and merges per-entry config via unguarded `config = lib.mkMerge (%s ...)` outside `lib.mkIf`, forcing submodule fanout on every evaluation.", loopName),
							"Guard the merged submodule config with `lib.mkIf (cfg.<entries> != {})` (or `lib.mkIf cfg.enable`) and prefer direct `lib.mapAttrs` per target option over top-level `lib.mkMerge`.",
						)
					}
				}
			}
		}
	}
}

// --- Static AST Matchers for NixOS Idioms ---

func unwrapLocalLetWith(e nixparse.Expr, topLets map[string]nixparse.Expr) nixparse.Expr {
	cur := nixparse.UnwrapParen(e)
	for depth := 0; depth < 8 && cur != nil; depth++ {
		switch n := cur.(type) {
		case *nixparse.LetExpr:
			cur = nixparse.UnwrapParen(n.Body)
		case *nixparse.WithExpr:
			cur = nixparse.UnwrapParen(n.Body)
		case *nixparse.AssertExpr:
			cur = nixparse.UnwrapParen(n.Body)
		default:
			return cur
		}
	}
	return cur
}

func callPathOfApp(app *nixparse.AppExpr) (string, bool) {
	fn, _ := nixparse.FlattenApp(app)
	return nixparse.StaticCallPath(fn)
}

func matchMkIf(e nixparse.Expr) (nixparse.Expr, nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return nil, nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 2 {
		return nil, nil, false
	}
	switch cp {
	case "mkIf", "lib.mkIf", "pkgs.lib.mkIf", "l.mkIf", "lib.modules.mkIf":
		return args[0], args[1], true
	}
	return nil, nil, false
}

func matchMkMerge(e nixparse.Expr) (nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 1 {
		return nil, false
	}
	switch cp {
	case "mkMerge", "lib.mkMerge", "pkgs.lib.mkMerge", "l.mkMerge", "lib.modules.mkMerge":
		return args[0], true
	}
	return nil, false
}

func isOptionalAttrsPath(cp string) bool {
	switch cp {
	case "optionalAttrs", "lib.optionalAttrs", "pkgs.lib.optionalAttrs", "l.optionalAttrs", "lib.attrsets.optionalAttrs":
		return true
	}
	return false
}

func matchExpensiveIO(e nixparse.Expr) (string, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return "", false
	}
	cp, ok := callPathOfApp(app)
	if !ok {
		return "", false
	}
	switch cp {
	case "builtins.readDir", "readDir",
		"builtins.readFile", "readFile",
		"builtins.fromJSON", "fromJSON",
		"builtins.fromTOML", "fromTOML",
		"builtins.exec",
		"lib.filesystem.listFilesRecursive", "listFilesRecursive":
		return cp, true
	}
	return "", false
}

func matchDynamicCollectionOp(e nixparse.Expr) (string, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return "", false
	}
	cp, ok := callPathOfApp(app)
	if !ok {
		return "", false
	}
	short := shortBuiltinName(cp)
	switch short {
	case "map", "filter", "concatMap", "genList", "mapAttrs", "filterAttrs",
		"genAttrs", "listToAttrs", "mapAttrsToList", "foldl'", "foldl", "foldr", "attrNames", "forEach":
		return cp, true
	}
	return "", false
}

func matchFoldCall(e nixparse.Expr) (string, nixparse.Expr, nixparse.Expr, nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return "", nil, nil, nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 3 {
		return "", nil, nil, nil, false
	}
	short := shortBuiltinName(cp)
	if short == "foldl'" || short == "foldl" || short == "foldr" {
		return short, args[0], args[1], args[2], true
	}
	return "", nil, nil, nil, false
}

func matchLoopCall(e nixparse.Expr) (string, nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return "", nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 2 {
		return "", nil, false
	}
	short := shortBuiltinName(cp)
	switch short {
	case "map", "concatMap", "mapAttrsToList", "genList", "mapAttrs", "imap0", "imap1":
		return short, args[0], true
	case "forEach", "genAttrs":
		return short, args[1], true
	}
	return "", nil, false
}

func matchCollectionSubmodule(e nixparse.Expr) (string, nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return "", nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 1 {
		return "", nil, false
	}
	short := shortBuiltinName(cp)
	if short != "attrsOf" && short != "lazyAttrsOf" && short != "listOf" {
		return "", nil, false
	}
	// Check if the argument is a `submodule` / `submoduleWith` call (possibly wrapped in `nullOr` / `either`).
	if subArg, ok := extractSubmoduleArg(args[0]); ok {
		return short, subArg, true
	}
	return "", nil, false
}

func extractSubmoduleArg(e nixparse.Expr) (nixparse.Expr, bool) {
	app, ok := nixparse.UnwrapParen(e).(*nixparse.AppExpr)
	if !ok {
		return nil, false
	}
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 1 {
		return nil, false
	}
	short := shortBuiltinName(cp)
	if short == "submodule" || short == "submoduleWith" {
		return args[0], true
	}
	if short == "nullOr" || short == "coercedTo" {
		for _, a := range args {
			if sub, ok := extractSubmoduleArg(a); ok {
				return sub, true
			}
		}
	}
	return nil, false
}

func moduleDeclaresEnableOption(as *nixparse.AttrSetExpr) bool {
	found := false
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static != "options" {
			continue
		}
		if len(ab.Path) >= 2 && !ab.Path[len(ab.Path)-1].IsDynamic && ab.Path[len(ab.Path)-1].Static == "enable" {
			return true
		}
		nixparse.Walk(ab.Value, func(cur nixparse.Expr) bool {
			if found {
				return false
			}
			if app, ok := cur.(*nixparse.AppExpr); ok {
				if cp, ok := callPathOfApp(app); ok && shortBuiltinName(cp) == "mkEnableOption" {
					found = true
					return false
				}
			}
			if subAS, ok := cur.(*nixparse.AttrSetExpr); ok {
				for _, sb := range subAS.Bindings {
					if sab, ok := sb.(*nixparse.AttrBinding); ok && len(sab.Path) > 0 &&
						!sab.Path[len(sab.Path)-1].IsDynamic && sab.Path[len(sab.Path)-1].Static == "enable" {
						found = true
						return false
					}
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func (na *nixosAnalyzer) exprHasSpineForcing(e nixparse.Expr, depth int) (string, bool) {
	if e == nil || depth > 2 {
		return "", false
	}
	u := nixparse.UnwrapParen(e)
	if id, ok := u.(*nixparse.Ident); ok {
		if bound, exists := na.topLets[id.Name]; exists {
			return na.exprHasSpineForcing(bound, depth+1)
		}
		return "", false
	}
	if app, ok := u.(*nixparse.AppExpr); ok {
		if cp, ok := callPathOfApp(app); ok {
			if isOptionalAttrsPath(cp) {
				return cp, true
			}
			if ioName, ok := matchExpensiveIO(app); ok {
				return ioName, true
			}
			if colOp, ok := matchDynamicCollectionOp(app); ok {
				return colOp, true
			}
		}
	}
	if bin, ok := u.(*nixparse.BinaryExpr); ok && bin.Op == nixparse.TokUpdate {
		if r, hit := na.exprHasSpineForcing(bin.Left, depth+1); hit {
			return r, true
		}
		return na.exprHasSpineForcing(bin.Right, depth+1)
	}
	return "", false
}

func (na *nixosAnalyzer) findThroughLets(e nixparse.Expr, pred func(nixparse.Expr) (string, bool), depth int) (string, bool) {
	if e == nil || depth > 2 {
		return "", false
	}
	var hitName string
	found := false
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		// Uninvoked lambda bodies are lazy in Nix and not forced until called.
		if _, isLam := cur.(*nixparse.LambdaExpr); isLam {
			return false
		}
		if name, ok := pred(cur); ok {
			hitName = name
			found = true
			return false
		}
		if id, ok := cur.(*nixparse.Ident); ok && depth < 2 {
			if bound, exists := na.topLets[id.Name]; exists {
				if name, ok := na.findThroughLets(bound, pred, depth+1); ok {
					hitName = name
					found = true
					return false
				}
			}
		}
		return true
	})
	return hitName, found
}

func (na *nixosAnalyzer) findPkgsThroughLets(e nixparse.Expr, depth int) bool {
	if e == nil || depth > 2 {
		return false
	}
	found := false
	walkWithShadow(e, "pkgs", func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		// Uninvoked lambda bodies (e.g. `config: mkConfigFile ...` inside mkChangedOptionModule)
		// are lazy in Nix and do not force `pkgs` during `imports` evaluation.
		if _, isLam := cur.(*nixparse.LambdaExpr); isLam {
			return false
		}
		switch n := cur.(type) {
		case *nixparse.SelectExpr:
			if id, ok := nixparse.UnwrapParen(n.Target).(*nixparse.Ident); ok && id.Name == "pkgs" {
				found = true
				return false
			}
		case *nixparse.WithExpr:
			if id, ok := nixparse.UnwrapParen(n.Namespace).(*nixparse.Ident); ok && id.Name == "pkgs" {
				found = true
				return false
			}
		case *nixparse.Ident:
			if n.Name == "pkgs" {
				found = true
				return false
			}
			if depth < 2 {
				if bound, exists := na.topLets[n.Name]; exists {
					if na.findPkgsThroughLets(bound, depth+1) {
						found = true
						return false
					}
				}
			}
		}
		return true
	})
	return found
}

func (na *nixosAnalyzer) findDynamicImportsOp(e nixparse.Expr, depth int) (string, bool) {
	if e == nil || depth > 2 {
		return "", false
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.Ident:
		if bound, exists := na.topLets[n.Name]; exists {
			return na.findDynamicImportsOp(bound, depth+1)
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokConcat {
			if op, ok := na.findDynamicImportsOp(n.Left, depth+1); ok {
				return op, true
			}
			return na.findDynamicImportsOp(n.Right, depth+1)
		}
	case *nixparse.AppExpr:
		if op, ok := matchDynamicCollectionOp(n); ok {
			// Idiomatic NixOS deprecation shorthand: `forEach [ "a" "b" ] (attr: mkRemovedOptionModule ...)`
			// over a static literal list (or let-bound static list) is constant-sized and harmless.
			if na.isStaticDeprecationImportLoop(n) {
				return "", false
			}
			return op, true
		}
	}
	return "", false
}

// isStaticDeprecationImportLoop reports whether app is a map/forEach over a static list
// generating NixOS option migration modules (mkRemovedOptionModule / mkRenamedOptionModule / etc.).
func (na *nixosAnalyzer) isStaticDeprecationImportLoop(app *nixparse.AppExpr) bool {
	fn, args := nixparse.FlattenApp(app)
	cp, ok := nixparse.StaticCallPath(fn)
	if !ok || len(args) < 2 {
		return false
	}
	short := shortBuiltinName(cp)
	var listExpr, cbExpr nixparse.Expr
	switch short {
	case "map":
		cbExpr, listExpr = args[0], args[1]
	case "forEach":
		listExpr, cbExpr = args[0], args[1]
	default:
		return false
	}
	if !na.isStaticListExpr(listExpr, 0) {
		return false
	}
	hasMigration := false
	nixparse.Walk(cbExpr, func(cur nixparse.Expr) bool {
		if hasMigration {
			return false
		}
		if subApp, ok := cur.(*nixparse.AppExpr); ok {
			if scp, ok := callPathOfApp(subApp); ok {
				switch shortBuiltinName(scp) {
				case "mkRemovedOptionModule", "mkRenamedOptionModule",
					"mkRenamedOptionModuleWith", "mkAliasOptionModule",
					"mkChangedOptionModule", "mkMergedOptionModule":
					hasMigration = true
					return false
				}
			}
		}
		return true
	})
	return hasMigration
}

func (na *nixosAnalyzer) isStaticListExpr(e nixparse.Expr, depth int) bool {
	if e == nil || depth > 2 {
		return false
	}
	switch n := nixparse.UnwrapParen(e).(type) {
	case *nixparse.ListExpr:
		return true
	case *nixparse.Ident:
		if bound, exists := na.topLets[n.Name]; exists {
			return na.isStaticListExpr(bound, depth+1)
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokConcat {
			return na.isStaticListExpr(n.Left, depth+1) && na.isStaticListExpr(n.Right, depth+1)
		}
	}
	return false
}

// findDirectUnguardedIO searches e for readDir/readFile/fromJSON without descending into `mkIf` blocks.
func findDirectUnguardedIO(e nixparse.Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	var hitName string
	found := false
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		// Never descend into a `mkIf` guard — values inside `mkIf` are lazy when disabled!
		if _, _, isIf := matchMkIf(cur); isIf {
			return false
		}
		if name, ok := matchExpensiveIO(cur); ok {
			hitName = name
			found = true
			return false
		}
		return true
	})
	return hitName, found
}

func exprContainsMkMerge(e nixparse.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		if _, ok := matchMkMerge(cur); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func exprHasAccumGrowOp(e nixparse.Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	var op string
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if op != "" {
			return false
		}
		if bin, ok := cur.(*nixparse.BinaryExpr); ok {
			if bin.Op == nixparse.TokConcat {
				op = "++"
				return false
			}
			if bin.Op == nixparse.TokUpdate {
				op = "//"
				return false
			}
		}
		return true
	})
	return op, op != ""
}

func callbackHasNestedLoopWithModuleCombinator(cb nixparse.Expr) (string, bool) {
	if cb == nil {
		return "", false
	}
	var innerLoopName string
	nixparse.Walk(cb, func(cur nixparse.Expr) bool {
		if innerLoopName != "" {
			return false
		}
		if ln, innerCB, ok := matchLoopCall(cur); ok {
			if exprContainsMkMergeOrMkIf(innerCB) {
				innerLoopName = ln
				return false
			}
		}
		return true
	})
	return innerLoopName, innerLoopName != ""
}

func exprContainsMkMergeOrMkIf(e nixparse.Expr) bool {
	if e == nil {
		return false
	}
	found := false
	nixparse.Walk(e, func(cur nixparse.Expr) bool {
		if found {
			return false
		}
		if _, ok := matchMkMerge(cur); ok {
			found = true
			return false
		}
		if _, _, ok := matchMkIf(cur); ok {
			found = true
			return false
		}
		return true
	})
	return found
}
