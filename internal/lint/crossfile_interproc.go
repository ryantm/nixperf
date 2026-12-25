package lint

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// Whole-program cross-file inter-procedural summary facts collected per file.

// exportedFoldSummary describes a 2-arg quadratic fold helper exported by a .nix file
// (either as the file's top-level value or as an attribute of its exported attrset).
type exportedFoldSummary struct {
	AttrName string // "" if the file's top-level value itself is the helper
	Op       string // "++", "//", "+", "recursiveUpdate", etc.
	Line     int
}

// crossFileFoldCall records a foldl'/foldl/foldr call invoking a helper imported from another file.
type crossFileFoldCall struct {
	File        string
	Span        nixparse.Span
	Line        int
	Col         int
	EndLine     int
	EndCol      int
	Snippet     string
	FoldName    string
	TargetFile  string // canonical absolute path of the imported .nix file
	AttrName    string // "" if invoking the imported file directly, else e.g. "mergeStep"
	DisplayCall string
}

// heavyFileProfile summarizes whether a .nix file is a parameterized function whose body
// performs heavy I/O, JSON/TOML parsing, or nixpkgs instantiation.
type heavyFileProfile struct {
	CanonicalPath string
	IsParamFn     bool
	HeavyReasons  []string
}

type interprocGraphFacts struct {
	CanonicalPath  string
	ExportedFolds  []exportedFoldSummary
	CrossFoldCalls []crossFileFoldCall
	HeavyProfile   heavyFileProfile
}

func canonicalPath(p string) string {
	c := filepath.Clean(p)
	if abs, err := filepath.Abs(c); err == nil {
		return abs
	}
	return c
}

func resolveLocalNixPath(baseDir, lit string) string {
	resolved := filepath.Clean(filepath.Join(baseDir, lit))
	if !strings.HasSuffix(resolved, ".nix") {
		resolved = filepath.Join(resolved, "default.nix")
	}
	if abs, err := filepath.Abs(resolved); err == nil {
		return abs
	}
	return resolved
}

func collectInterprocGraphFacts(f *nixparse.File, supp *suppressions) interprocGraphFacts {
	var out interprocGraphFacts
	if f == nil || f.Root == nil {
		return out
	}
	canon := canonicalPath(f.Path)
	out.CanonicalPath = canon
	baseDir := filepath.Dir(f.Path)

	// 1. Exported quadratic fold helper summaries from this file's top-level return expression.
	rootVal := unwrapLetBodyInterproc(f.Root)
	if op := summarizeQuadFoldHelperExpr(rootVal); op != "" {
		pos := f.Lines.LineCol(rootVal.GetSpan().Start)
		out.ExportedFolds = append(out.ExportedFolds, exportedFoldSummary{AttrName: "", Op: op, Line: pos.Line})
	} else if as, ok := nixparse.UnwrapParen(rootVal).(*nixparse.AttrSetExpr); ok {
		for _, b := range as.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				continue
			}
			if op := summarizeQuadFoldHelperExpr(ab.Value); op != "" {
				pos := f.Lines.LineCol(ab.Value.GetSpan().Start)
				out.ExportedFolds = append(out.ExportedFolds, exportedFoldSummary{
					AttrName: ab.Path[0].Static,
					Op:       op,
					Line:     pos.Line,
				})
			}
		}
	}

	// 2. Heavy parameterized module profile (for PERF241).
	if lam, ok := nixparse.UnwrapParen(f.Root).(*nixparse.LambdaExpr); ok {
		reasons := collectHeavyBodyReasons(lam.Body)
		if len(reasons) > 0 {
			out.HeavyProfile = heavyFileProfile{
				CanonicalPath: canon,
				IsParamFn:     true,
				HeavyReasons:  reasons,
			}
		}
	}

	// 3. Collect local `let h = import ./util.nix;` bindings and direct `foldl' (import ./step.nix)` calls (for PERF240).
	// Maintain a scoped map of local variable -> imported file path.
	var walk func(e nixparse.Expr, impEnv map[string]string)
	walk = func(e nixparse.Expr, impEnv map[string]string) {
		if e == nil {
			return
		}
		switch n := e.(type) {
		case *nixparse.LetExpr:
			next := copyStrMap(impEnv)
			for _, b := range n.Bindings {
				ab, ok := b.(*nixparse.AttrBinding)
				if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
					continue
				}
				if target := matchStaticImportTarget(ab.Value, baseDir); target != "" {
					next[ab.Path[0].Static] = target
				}
			}
			for _, b := range n.Bindings {
				if ab, ok := b.(*nixparse.AttrBinding); ok {
					walk(ab.Value, next)
				}
			}
			walk(n.Body, next)
			return

		case *nixparse.AppExpr:
			fn, args := nixparse.FlattenApp(n)
			if path, ok := nixparse.StaticCallPath(fn); ok {
				sh := shortFnName(path)
				if (sh == "foldl'" || sh == "foldl" || sh == "foldr") && len(args) >= 3 {
					startPos := f.Lines.LineCol(n.Span.Start)
					if supp == nil || !supp.isSuppressed("PERF240", startPos.Line) {
						stepArg := nixparse.UnwrapParen(args[0])
						targetFile, attrName, disp := resolveImportedStepRef(stepArg, baseDir, impEnv)
						if targetFile != "" {
							endOff := n.Span.End
							if endOff > n.Span.Start {
								endOff--
							}
							endPos := f.Lines.LineCol(endOff)
							snip := strings.TrimSpace(f.LineText(startPos.Line))
							if len(snip) > 160 {
								snip = snip[:157] + "..."
							}
							out.CrossFoldCalls = append(out.CrossFoldCalls, crossFileFoldCall{
								File:        f.Path,
								Span:        n.Span,
								Line:        startPos.Line,
								Col:         startPos.Col,
								EndLine:     endPos.Line,
								EndCol:      endPos.Col,
								Snippet:     snip,
								FoldName:    path,
								TargetFile:  targetFile,
								AttrName:    attrName,
								DisplayCall: disp,
							})
						}
					}
				}
			}
			walk(n.Fn, impEnv)
			walk(n.Arg, impEnv)
			return
		}

		// Generic recursion for all other AST nodes.
		switch n := e.(type) {
		case *nixparse.LambdaExpr:
			walk(n.Body, impEnv)
		case *nixparse.AttrSetExpr:
			for _, b := range n.Bindings {
				if ab, ok := b.(*nixparse.AttrBinding); ok {
					walk(ab.Value, impEnv)
				}
			}
		case *nixparse.IfExpr:
			walk(n.Cond, impEnv)
			walk(n.Then, impEnv)
			walk(n.Else, impEnv)
		case *nixparse.BinaryExpr:
			walk(n.Left, impEnv)
			walk(n.Right, impEnv)
		case *nixparse.UnaryExpr:
			walk(n.Expr, impEnv)
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, impEnv)
			}
		case *nixparse.SelectExpr:
			walk(n.Target, impEnv)
			if n.Default != nil {
				walk(n.Default, impEnv)
			}
		case *nixparse.WithExpr:
			walk(n.Namespace, impEnv)
			walk(n.Body, impEnv)
		case *nixparse.AssertExpr:
			walk(n.Cond, impEnv)
			walk(n.Body, impEnv)
		case *nixparse.ParenExpr:
			walk(n.Expr, impEnv)
		}
	}

	walk(f.Root, map[string]string{})
	return out
}

func unwrapLetBodyInterproc(e nixparse.Expr) nixparse.Expr {
	cur := nixparse.UnwrapParen(e)
	for {
		if le, ok := cur.(*nixparse.LetExpr); ok {
			cur = nixparse.UnwrapParen(le.Body)
			continue
		}
		return cur
	}
}

func summarizeQuadFoldHelperExpr(e nixparse.Expr) string {
	l1, ok := nixparse.UnwrapParen(e).(*nixparse.LambdaExpr)
	if !ok || l1.HasFormals || l1.Param == "" {
		return ""
	}
	l2, ok := nixparse.UnwrapParen(l1.Body).(*nixparse.LambdaExpr)
	if !ok || l2.HasFormals || l2.Param == "" || l2.Param == l1.Param {
		return ""
	}
	p1, p2 := l1.Param, l2.Param
	op := ""
	nixparse.Walk(l2.Body, func(node nixparse.Expr) bool {
		if op != "" {
			return false
		}
		if be, ok := node.(*nixparse.BinaryExpr); ok {
			switch be.Op {
			case nixparse.TokConcat:
				if exprUsesIdent(be.Left, p1) || exprUsesIdent(be.Right, p1) || exprUsesIdent(be.Left, p2) || exprUsesIdent(be.Right, p2) {
					op = "++"
					return false
				}
			case nixparse.TokUpdate:
				if exprUsesIdent(be.Left, p1) || exprUsesIdent(be.Right, p2) {
					op = "//"
					return false
				}
			}
		}
		if app, ok := node.(*nixparse.AppExpr); ok {
			fn, args := nixparse.FlattenApp(app)
			if p, ok := nixparse.StaticCallPath(fn); ok {
				sh := shortFnName(p)
				if (sh == "recursiveUpdate" || sh == "mergeAttrs" || sh == "concatLists") && len(args) >= 1 {
					if exprUsesIdent(app, p1) && exprUsesIdent(app, p2) {
						op = sh
						return false
					}
				}
			}
		}
		return true
	})
	return op
}

func exprUsesIdent(e nixparse.Expr, name string) bool {
	found := false
	nixparse.Walk(e, func(n nixparse.Expr) bool {
		if id, ok := n.(*nixparse.Ident); ok && id.Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

func matchStaticImportTarget(e nixparse.Expr, baseDir string) string {
	u := nixparse.UnwrapParen(e)
	app, ok := u.(*nixparse.AppExpr)
	if !ok {
		return ""
	}
	fn, args := nixparse.FlattenApp(app)
	p, ok := nixparse.StaticCallPath(fn)
	if !ok || (p != "import" && p != "builtins.import") || len(args) != 1 {
		return ""
	}
	pe, ok := nixparse.UnwrapParen(args[0]).(*nixparse.PathExpr)
	if !ok {
		return ""
	}
	lit, static := pe.StaticPath()
	if !static {
		return ""
	}
	return resolveLocalNixPath(baseDir, lit)
}

func resolveImportedStepRef(step nixparse.Expr, baseDir string, impEnv map[string]string) (targetFile, attrName, disp string) {
	switch s := step.(type) {
	case *nixparse.Ident:
		if tgt, ok := impEnv[s.Name]; ok {
			return tgt, "", s.Name
		}
	case *nixparse.SelectExpr:
		if len(s.Path) == 1 && !s.Path[0].IsDynamic {
			if id, ok := nixparse.UnwrapParen(s.Target).(*nixparse.Ident); ok {
				if tgt, ok := impEnv[id.Name]; ok {
					return tgt, s.Path[0].Static, id.Name + "." + s.Path[0].Static
				}
			}
			if tgt := matchStaticImportTarget(s.Target, baseDir); tgt != "" {
				return tgt, s.Path[0].Static, "(import ...)." + s.Path[0].Static
			}
		}
	case *nixparse.AppExpr:
		if tgt := matchStaticImportTarget(s, baseDir); tgt != "" {
			return tgt, "", "import ..."
		}
	}
	return "", "", ""
}

func collectHeavyBodyReasons(body nixparse.Expr) []string {
	seen := make(map[string]bool)
	var reasons []string
	add := func(r string) {
		if !seen[r] {
			seen[r] = true
			reasons = append(reasons, r)
		}
	}
	nixparse.Walk(body, func(node nixparse.Expr) bool {
		fn, args := flattenStaticApp(node)
		if len(args) == 0 {
			return true
		}
		switch fn {
		case "readDir", "listFilesRecursive", "importJSON", "importTOML":
			add(fn)
		case "fromJSON", "fromTOML":
			add(fn)
		case "readFile":
			add("readFile")
		}
		return true
	})
	return reasons
}

func copyStrMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// analyzeCrossFileInterproc propagates function summaries and heavy-body profiles across
// the entire repository import graph to emit PERF240 and PERF241.
func analyzeCrossFileInterproc(results []FileResult, opts Options) []Diagnostic {
	var diags []Diagnostic

	// Build global summary table: canonicalPath -> attrName -> exportedFoldSummary
	foldSummaries := make(map[string]map[string]exportedFoldSummary)
	heavyFiles := make(map[string]heavyFileProfile)
	for _, fr := range results {
		ip := fr.graphFacts.Interproc
		if len(ip.ExportedFolds) > 0 {
			m := make(map[string]exportedFoldSummary, len(ip.ExportedFolds))
			for _, ef := range ip.ExportedFolds {
				m[ef.AttrName] = ef
			}
			foldSummaries[ip.CanonicalPath] = m
		}
		if ip.HeavyProfile.IsParamFn && len(ip.HeavyProfile.HeavyReasons) > 0 {
			heavyFiles[ip.CanonicalPath] = ip.HeavyProfile
		}
	}

	// PERF240: Cross-file inter-procedural quadratic fold detection.
	if meta240, ok := LookupRule("PERF240"); ok && opts.ruleEnabled(meta240.ID, meta240.Severity) {
		for _, fr := range results {
			for _, call := range fr.graphFacts.Interproc.CrossFoldCalls {
				fileMap, ok := foldSummaries[call.TargetFile]
				if !ok {
					continue
				}
				sum, ok := fileMap[call.AttrName]
				if !ok {
					continue
				}
				diags = append(diags, Diagnostic{
					File:     call.File,
					RuleID:   meta240.ID,
					RuleName: meta240.Name,
					Category: meta240.Category,
					Severity: meta240.Severity,
					Line:     call.Line,
					Col:      call.Col,
					EndLine:  call.EndLine,
					EndCol:   call.EndCol,
					Span:     call.Span,
					Message: fmt.Sprintf("Cross-file quadratic fold: `%s` invokes `%s` imported from `%s:%d`, which accumulates with O(n^2) `%s`.",
						call.FoldName, call.DisplayCall, filepath.Base(call.TargetFile), sum.Line, sum.Op),
					Impact:     meta240.Impact,
					Suggestion: fmt.Sprintf("Refactor `%s` (or this fold) to use `builtins.concatLists`/`concatMap`, `lib.mergeAttrsList`, or `builtins.listToAttrs` instead of accumulating `%s` inside `%s`.", call.DisplayCall, sum.Op, call.FoldName),
					DocsURL:    meta240.DocsURL,
					Snippet:    call.Snippet,
				})
			}
		}
	}

	// PERF241: Cross-file unshared parameterized import of a heavy I/O/parsing module.
	// Fires when a parameterized file proven to perform I/O/parsing is invoked via `import ./heavy.nix { ... }`
	// across >= 2 distinct files (with total calls == 2 so it never duplicates PERF079's >= 3 threshold,
	// OR when called in a distinct span with heavy-body diagnosis).
	if meta241, ok := LookupRule("PERF241"); ok && opts.ruleEnabled(meta241.ID, meta241.Severity) {
		byTarget := make(map[string][]importCallFact)
		for _, fr := range results {
			for _, imp := range fr.graphFacts.Imports {
				if !imp.IsNixpkgs {
					byTarget[imp.TargetKey] = append(byTarget[imp.TargetKey], imp)
				}
			}
		}
		for target, calls := range byTarget {
			prof, isHeavy := heavyFiles[target]
			if !isHeavy {
				continue
			}
			distinct := make(map[string]bool)
			for _, c := range calls {
				distinct[c.File] = true
			}
			// Avoid overlapping with PERF079 which fires when len(calls) >= 3 && len(distinct) >= 2.
			// PERF241 catches the 2-file diamond heavy import (len(calls) == 2 && len(distinct) == 2)
			// AND single-file repeated heavy calls (len(calls) >= 2 && len(distinct) == 1)!
			if len(calls) < 2 || (len(calls) >= 3 && len(distinct) >= 2) {
				continue
			}
			reported := make(map[string]bool)
			for _, c := range calls {
				if reported[c.File] {
					continue
				}
				reported[c.File] = true
				diags = append(diags, Diagnostic{
					File:     c.File,
					RuleID:   meta241.ID,
					RuleName: meta241.Name,
					Category: meta241.Category,
					Severity: meta241.Severity,
					Line:     c.Line,
					Col:      c.Col,
					EndLine:  c.EndLine,
					EndCol:   c.EndCol,
					Span:     c.Span,
					Message: fmt.Sprintf("Parameterized `import %s { ... }` is called %d times across %d file(s), and `%s` performs heavy I/O/parsing (`%s`) on every application.",
						filepath.Base(target), len(calls), len(distinct), filepath.Base(target), strings.Join(prof.HeavyReasons, ", ")),
					Impact:     meta241.Impact,
					Suggestion: fmt.Sprintf("Evaluate `import %s { ... }` once in a shared `let` / `_module.args` / `specialArgs` binding, or hoist the static `%s` work outside the lambda in `%s` so Nix's file-level `import` cache memoizes it.", filepath.Base(target), strings.Join(prof.HeavyReasons, ", "), filepath.Base(target)),
					DocsURL:    meta241.DocsURL,
					Snippet:    c.Snippet,
				})
			}
		}
	}

	return diags
}
