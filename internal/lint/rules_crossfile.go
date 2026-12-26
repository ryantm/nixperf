package lint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

type flakeLockFile struct {
	Root  string                   `json:"root"`
	Nodes map[string]flakeLockNode `json:"nodes"`
}

type flakeLockNode struct {
	Inputs map[string]json.RawMessage `json:"inputs"`
	Locked *struct {
		Type  string `json:"type"`
		Owner string `json:"owner"`
		Repo  string `json:"repo"`
		Rev   string `json:"rev"`
		URL   string `json:"url"`
	} `json:"locked"`
}

// resolveLockInput resolves a flake.lock input reference (either a node name string or a follows path array).
func resolveLockInput(lock *flakeLockFile, raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil && s != "" {
		return s
	}
	var path []string
	if err := json.Unmarshal(raw, &path); err == nil && len(path) > 0 {
		cur := lock.Root
		if cur == "" {
			cur = "root"
		}
		for _, seg := range path {
			node, ok := lock.Nodes[cur]
			if !ok {
				return ""
			}
			nextRaw, ok := node.Inputs[seg]
			if !ok {
				return ""
			}
			cur = resolveLockInput(lock, nextRaw)
			if cur == "" {
				return ""
			}
		}
		return cur
	}
	return ""
}

func isNixpkgsLockNode(name string, node flakeLockNode) bool {
	if node.Locked != nil {
		if strings.EqualFold(node.Locked.Repo, "nixpkgs") {
			return true
		}
		if strings.Contains(strings.ToLower(node.Locked.URL), "nixpkgs") {
			return true
		}
	}
	return name == "nixpkgs" || strings.HasPrefix(name, "nixpkgs_")
}

// PERF078: inspect sibling flake.lock alongside flake.nix for duplicate locked nixpkgs instances.
// Explicitly advisory (NO auto-fix) because adding `.follows = "nixpkgs"` changes package versions
// and can miss upstream binary caches.
func (a *analyzer) checkFlakeLockDuplicateNixpkgs() {
	if filepath.Base(a.file.Path) != "flake.nix" {
		return
	}
	lockPath := filepath.Join(filepath.Dir(a.file.Path), "flake.lock")
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return
	}
	var lock flakeLockFile
	if err := json.Unmarshal(data, &lock); err != nil || len(lock.Nodes) == 0 {
		return
	}
	rootKey := lock.Root
	if rootKey == "" {
		rootKey = "root"
	}
	rootNode, ok := lock.Nodes[rootKey]
	if !ok {
		return
	}

	rootNixpkgsNode := ""
	if raw, ok := rootNode.Inputs["nixpkgs"]; ok {
		rootNixpkgsNode = resolveLockInput(&lock, raw)
	}
	if rootNixpkgsNode == "" {
		return
	}
	rootNixpkgsRev := ""
	if rn, ok := lock.Nodes[rootNixpkgsNode]; ok && rn.Locked != nil {
		rootNixpkgsRev = rn.Locked.Rev
	}

	// Collect spans of top-level `inputs.<name>` bindings in flake.nix for accurate diagnostic anchors.
	inputSpans := findFlakeInputSpans(a.file.Root)

	type dupEntry struct {
		directInput string
		subInput    string
		targetNode  string
		revShort    string
	}
	var dups []dupEntry
	distinctNodes := make(map[string]bool)

	directNames := make([]string, 0, len(rootNode.Inputs))
	for k := range rootNode.Inputs {
		directNames = append(directNames, k)
	}
	sort.Strings(directNames)

	for _, direct := range directNames {
		if direct == "nixpkgs" {
			continue
		}
		dNodeKey := resolveLockInput(&lock, rootNode.Inputs[direct])
		if dNodeKey == "" {
			continue
		}
		// BFS over transitive lock graph from this direct input to catch both 1-hop (`foo.nixpkgs`)
		// and multi-hop (`determinate.nix.nixpkgs`) duplicate nixpkgs instances!
		type qItem struct {
			nodeKey string
			path    []string
		}
		visited := map[string]bool{dNodeKey: true}
		queue := []qItem{{nodeKey: dNodeKey, path: []string{direct}}}
		foundForDirect := make(map[string]bool)
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			curNode, ok := lock.Nodes[cur.nodeKey]
			if !ok || len(curNode.Inputs) == 0 {
				continue
			}
			subNames := make([]string, 0, len(curNode.Inputs))
			for sk := range curNode.Inputs {
				subNames = append(subNames, sk)
			}
			sort.Strings(subNames)
			for _, sub := range subNames {
				targetKey := resolveLockInput(&lock, curNode.Inputs[sub])
				if targetKey == "" || targetKey == rootNixpkgsNode {
					continue
				}
				tNode, ok := lock.Nodes[targetKey]
				if !ok {
					continue
				}
				nextPath := append(append([]string(nil), cur.path...), sub)
				if sub == "nixpkgs" && isNixpkgsLockNode(targetKey, tNode) {
					if rootNixpkgsRev != "" && tNode.Locked != nil && tNode.Locked.Rev == rootNixpkgsRev {
						continue
					}
					if foundForDirect[targetKey] {
						continue
					}
					foundForDirect[targetKey] = true
					revShort := targetKey
					if tNode.Locked != nil && len(tNode.Locked.Rev) >= 7 {
						revShort = tNode.Locked.Rev[:7]
					}
					distinctNodes[targetKey] = true
					dups = append(dups, dupEntry{
						directInput: direct,
						subInput:    strings.Join(nextPath, ".inputs."),
						targetNode:  targetKey,
						revShort:    revShort,
					})
					continue
				}
				if !visited[targetKey] && len(nextPath) <= 4 {
					visited[targetKey] = true
					queue = append(queue, qItem{nodeKey: targetKey, path: nextPath})
				}
			}
		}
	}

	if len(dups) == 0 {
		return
	}

	for _, d := range dups {
		span := a.file.Root.GetSpan()
		if sp, ok := inputSpans[d.directInput]; ok {
			span = sp
		} else if sp, ok := inputSpans["__inputs__"]; ok {
			span = sp
		}
		followsAttr := fmt.Sprintf("inputs.%s.follows = \"nixpkgs\";", d.subInput)
		a.emit("PERF078", span,
			fmt.Sprintf("Flake input `%s` locks a separate `nixpkgs` instance via `%s` (`%s`, %d extra `nixpkgs` node(s) in `flake.lock`), multiplying Nixpkgs evaluation memory and time.",
				d.directInput, d.subInput, d.revShort, len(distinctNodes)),
			fmt.Sprintf("Consider adding `%s` to share one Nixpkgs evaluation. Caution: `.follows` changes the Nixpkgs version seen by `%s` and may alter behavior or miss upstream binary caches — test builds before keeping.",
				followsAttr, d.directInput),
			nil)
	}
}

func findFlakeInputSpans(root nixparse.Expr) map[string]nixparse.Span {
	out := make(map[string]nixparse.Span)
	as, ok := nixparse.UnwrapParen(root).(*nixparse.AttrSetExpr)
	if !ok {
		return out
	}
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static != "inputs" {
			continue
		}
		if _, exists := out["__inputs__"]; !exists {
			out["__inputs__"] = ab.Span
		}
		if len(ab.Path) >= 2 && !ab.Path[1].IsDynamic {
			name := ab.Path[1].Static
			if _, exists := out[name]; !exists {
				out[name] = ab.Span
			}
			continue
		}
		if len(ab.Path) == 1 {
			if inner, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.AttrSetExpr); ok {
				for _, ib := range inner.Bindings {
					iab, ok := ib.(*nixparse.AttrBinding)
					if !ok || len(iab.Path) == 0 || iab.Path[0].IsDynamic {
						continue
					}
					name := iab.Path[0].Static
					if _, exists := out[name]; !exists {
						out[name] = iab.Span
					}
				}
			}
		}
	}
	return out
}

// Cross-file import graph facts collected per parsed file in zero extra passes.
type importCallFact struct {
	File      string
	Span      nixparse.Span
	Line      int
	Col       int
	EndLine   int
	EndCol    int
	Snippet   string
	TargetKey string // "nixpkgs" or canonical local file path
	ArgsKey   string // normalized arguments signature for parameterized local imports
	IsNixpkgs bool
	Display   string
}

type dataReadFact struct {
	File      string
	Span      nixparse.Span
	Line      int
	Col       int
	EndLine   int
	EndCol    int
	Snippet   string
	TargetKey string // canonical absolute path of the data file or directory
	Kind      string // readFile, readDir, importJSON, importTOML, fromJSON(readFile), fromTOML(readFile)
	Display   string
}

type fileGraphFacts struct {
	Imports   []importCallFact
	DataReads []dataReadFact
	Interproc interprocGraphFacts
}

func collectFileGraphFacts(f *nixparse.File, supp *suppressions) fileGraphFacts {
	var facts fileGraphFacts
	if f == nil || f.Root == nil {
		return facts
	}
	baseDir := filepath.Dir(f.Path)
	recordedReadSpans := make(map[int]bool)
	var walk func(node nixparse.Expr, parent nixparse.Expr, inFormalDefault bool)
	walk = func(node nixparse.Expr, parent nixparse.Expr, inFormalDefault bool) {
		if node == nil {
			return
		}
		if app, ok := node.(*nixparse.AppExpr); ok {
			// Only inspect outermost AppExpr of a curried application chain so multi-arg
			// calls like `import ./foo.nix a b` are never double-counted.
			isOutermost := true
			if pApp, ok := parent.(*nixparse.AppExpr); ok && pApp.Fn == app {
				isOutermost = false
			}
			if isOutermost {
				fn, args := nixparse.FlattenApp(app)
				if fnName, ok := nixparse.StaticCallPath(fn); ok {
					// Collect cross-file static local data reads for PERF230.
					if len(args) == 1 && !recordedReadSpans[app.Span.Start] {
						sh := shortFnName(fnName)
						var pathExpr *nixparse.PathExpr
						var kind string
						switch sh {
						case "readFile", "readDir", "importJSON", "importTOML":
							if pe, ok := nixparse.UnwrapParen(args[0]).(*nixparse.PathExpr); ok {
								pathExpr = pe
								kind = sh
							}
						case "fromJSON", "fromTOML":
							if _, rfArgs, ok := matchCall(args[0], "readFile"); ok && len(rfArgs) == 1 {
								if pe, ok := nixparse.UnwrapParen(rfArgs[0]).(*nixparse.PathExpr); ok {
									pathExpr = pe
									kind = sh + "(readFile)"
									recordedReadSpans[nixparse.UnwrapParen(args[0]).GetSpan().Start] = true
								}
							}
						}
						if pathExpr != nil {
							if lit, static := pathExpr.StaticPath(); static {
								startPos := f.Lines.LineCol(app.Span.Start)
								if supp == nil || !supp.isSuppressed("PERF230", startPos.Line) {
									endOff := app.Span.End
									if endOff > app.Span.Start {
										endOff--
									}
									endPos := f.Lines.LineCol(endOff)
									snippet := strings.TrimSpace(f.LineText(startPos.Line))
									if len(snippet) > 160 {
										snippet = snippet[:157] + "..."
									}
									resolved := filepath.Clean(filepath.Join(baseDir, lit))
									if abs, err := filepath.Abs(resolved); err == nil {
										resolved = abs
									}
									facts.DataReads = append(facts.DataReads, dataReadFact{
										File:      f.Path,
										Span:      app.Span,
										Line:      startPos.Line,
										Col:       startPos.Col,
										EndLine:   endPos.Line,
										EndCol:    endPos.Col,
										Snippet:   snippet,
										TargetKey: resolved,
										Kind:      kind,
										Display:   lit,
									})
								}
							}
						}
					}

					// Collect cross-file `import` calls for PERF079 (skipping formal defaults like `{ pkgs ? import <nixpkgs> {} }:`).
					if !inFormalDefault && (fnName == "import" || fnName == "builtins.import") && len(args) >= 2 {
						startPos := f.Lines.LineCol(app.Span.Start)
						if supp == nil || !supp.isSuppressed("PERF079", startPos.Line) {
							endOff := app.Span.End
							if endOff > app.Span.Start {
								endOff--
							}
							endPos := f.Lines.LineCol(endOff)
							snippet := strings.TrimSpace(f.LineText(startPos.Line))
							if len(snippet) > 160 {
								snippet = snippet[:157] + "..."
							}

							// Case 1: exact `import <nixpkgs> { ... }` or `import nixpkgs { ... }` or `import inputs.nixpkgs { ... }`
							u0 := nixparse.UnwrapParen(args[0])
							if sp, ok := u0.(*nixparse.SearchPath); ok && sp.Raw == "<nixpkgs>" {
								facts.Imports = append(facts.Imports, importCallFact{
									File:      f.Path,
									Span:      app.Span,
									Line:      startPos.Line,
									Col:       startPos.Col,
									EndLine:   endPos.Line,
									EndCol:    endPos.Col,
									Snippet:   snippet,
									TargetKey: "nixpkgs",
									IsNixpkgs: true,
									Display:   sp.Raw,
								})
							} else if p, ok := nixparse.StaticCallPath(u0); ok && (p == "nixpkgs" || p == "inputs.nixpkgs" || strings.HasSuffix(p, ".nixpkgs")) {
								facts.Imports = append(facts.Imports, importCallFact{
									File:      f.Path,
									Span:      app.Span,
									Line:      startPos.Line,
									Col:       startPos.Col,
									EndLine:   endPos.Line,
									EndCol:    endPos.Col,
									Snippet:   snippet,
									TargetKey: "nixpkgs",
									IsNixpkgs: true,
									Display:   p,
								})
							} else if pe, ok := u0.(*nixparse.PathExpr); ok {
								// Case 2: Parameterized local file import `import ./lib.nix <args...>`
								if lit, static := pe.StaticPath(); static && strings.HasSuffix(lit, ".nix") {
									resolved := filepath.Clean(filepath.Join(baseDir, lit))
									if abs, err := filepath.Abs(resolved); err == nil {
										resolved = abs
									}
									argParts := make([]string, 0, len(args)-1)
									for _, a := range args[1:] {
										argParts = append(argParts, strings.Join(strings.Fields(f.Slice(a.GetSpan())), " "))
									}
									facts.Imports = append(facts.Imports, importCallFact{
										File:      f.Path,
										Span:      app.Span,
										Line:      startPos.Line,
										Col:       startPos.Col,
										EndLine:   endPos.Line,
										EndCol:    endPos.Col,
										Snippet:   snippet,
										TargetKey: resolved,
										ArgsKey:   strings.Join(argParts, " "),
										IsNixpkgs: false,
										Display:   lit,
									})
								}
							}
						}
					}
				}
			}
		}

		switch n := node.(type) {
		case *nixparse.StringExpr:
			for _, p := range n.Parts {
				if p.IsExpr {
					walk(p.Expr, node, inFormalDefault)
				}
			}
		case *nixparse.PathExpr:
			for _, p := range n.Parts {
				if p.IsExpr {
					walk(p.Expr, node, inFormalDefault)
				}
			}
		case *nixparse.ListExpr:
			for _, el := range n.Elems {
				walk(el, node, inFormalDefault)
			}
		case *nixparse.AttrSetExpr:
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					for _, seg := range nb.Path {
						if seg.IsDynamic {
							walk(seg.Dynamic, node, inFormalDefault)
						}
					}
					walk(nb.Value, node, inFormalDefault)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, node, inFormalDefault)
					}
					for _, seg := range nb.Attrs {
						if seg.IsDynamic {
							walk(seg.Dynamic, node, inFormalDefault)
						}
					}
				}
			}
		case *nixparse.LetExpr:
			for _, b := range n.Bindings {
				switch nb := b.(type) {
				case *nixparse.AttrBinding:
					for _, seg := range nb.Path {
						if seg.IsDynamic {
							walk(seg.Dynamic, node, inFormalDefault)
						}
					}
					walk(nb.Value, node, inFormalDefault)
				case *nixparse.InheritBinding:
					if nb.From != nil {
						walk(nb.From, node, inFormalDefault)
					}
					for _, seg := range nb.Attrs {
						if seg.IsDynamic {
							walk(seg.Dynamic, node, inFormalDefault)
						}
					}
				}
			}
			walk(n.Body, node, inFormalDefault)
		case *nixparse.IfExpr:
			walk(n.Cond, node, inFormalDefault)
			walk(n.Then, node, inFormalDefault)
			walk(n.Else, node, inFormalDefault)
		case *nixparse.WithExpr:
			walk(n.Namespace, node, inFormalDefault)
			walk(n.Body, node, inFormalDefault)
		case *nixparse.AssertExpr:
			walk(n.Cond, node, inFormalDefault)
			walk(n.Body, node, inFormalDefault)
		case *nixparse.LambdaExpr:
			for _, fm := range n.Formals {
				if fm.Default != nil {
					walk(fm.Default, node, true)
				}
			}
			walk(n.Body, node, inFormalDefault)
		case *nixparse.AppExpr:
			walk(n.Fn, node, inFormalDefault)
			walk(n.Arg, node, inFormalDefault)
		case *nixparse.SelectExpr:
			walk(n.Target, node, inFormalDefault)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, node, inFormalDefault)
				}
			}
			if n.Default != nil {
				walk(n.Default, node, inFormalDefault)
			}
		case *nixparse.HasAttrExpr:
			walk(n.Target, node, inFormalDefault)
			for _, seg := range n.Path {
				if seg.IsDynamic {
					walk(seg.Dynamic, node, inFormalDefault)
				}
			}
		case *nixparse.UnaryExpr:
			walk(n.Expr, node, inFormalDefault)
		case *nixparse.BinaryExpr:
			walk(n.Left, node, inFormalDefault)
			walk(n.Right, node, inFormalDefault)
		case *nixparse.ParenExpr:
			walk(n.Expr, node, inFormalDefault)
		}
	}
	walk(f.Root, nil, false)
	facts.Interproc = collectInterprocGraphFacts(f, supp)
	return facts
}

// analyzeCrossFileGraph emits PERF079 and PERF230 diagnostics from cross-file facts.
func analyzeCrossFileGraph(results []FileResult, opts Options) []Diagnostic {
	var diags []Diagnostic
	if meta, ok := LookupRule("PERF079"); ok && opts.ruleEnabled(meta.ID, meta.Severity) {
		byTarget := make(map[string][]importCallFact)
		for _, fr := range results {
			for _, imp := range fr.graphFacts.Imports {
				key := imp.TargetKey
				if !imp.IsNixpkgs {
					// Only group parameterized local imports when callers pass syntactically identical arguments.
					key = imp.TargetKey + "\x00" + imp.ArgsKey
				}
				byTarget[key] = append(byTarget[key], imp)
			}
		}

		for target, calls := range byTarget {
			distinctFiles := make(map[string]bool)
			for _, c := range calls {
				distinctFiles[c.File] = true
			}
			if target == "nixpkgs" {
				// Emit when >= 2 distinct files each instantiate nixpkgs directly.
				if len(distinctFiles) < 2 {
					continue
				}
				// Report once per distinct file (first call in each file) to avoid spam.
				reported := make(map[string]bool)
				for _, c := range calls {
					if reported[c.File] {
						continue
					}
					reported[c.File] = true
					diags = append(diags, Diagnostic{
						File:       c.File,
						RuleID:     meta.ID,
						RuleName:   meta.Name,
						Category:   meta.Category,
						Severity:   meta.Severity,
						Line:       c.Line,
						Col:        c.Col,
						EndLine:    c.EndLine,
						EndCol:     c.EndCol,
						Span:       c.Span,
						Message:    fmt.Sprintf("`import %s` is instantiated across %d distinct files in this repository; each instantiation evaluates a separate Nixpkgs fixpoint.", c.Display, len(distinctFiles)),
						Impact:     meta.Impact,
						Suggestion: "Instantiate `pkgs` once at the top-level entry point (or use `nixpkgs.legacyPackages.${system}`) and pass `pkgs` down via arguments or `_module.args`.",
						DocsURL:    meta.DocsURL,
						Snippet:    c.Snippet,
					})
				}
			} else {
				// Parameterized local import `import ./foo.nix <same-args>` called >= 3 times across >= 2 distinct files.
				if len(calls) < 3 || len(distinctFiles) < 2 {
					continue
				}
				baseTarget := calls[0].TargetKey
				reported := make(map[string]bool)
				for _, c := range calls {
					if reported[c.File] {
						continue
					}
					reported[c.File] = true
					diags = append(diags, Diagnostic{
						File:       c.File,
						RuleID:     meta.ID,
						RuleName:   meta.Name,
						Category:   meta.Category,
						Severity:   meta.Severity,
						Line:       c.Line,
						Col:        c.Col,
						EndLine:    c.EndLine,
						EndCol:     c.EndCol,
						Span:       c.Span,
						Message:    fmt.Sprintf("Parameterized `import %s { ... }` is called %d times across %d files with identical arguments; Nix memoizes `import` only, not re-applying the returned function.", filepath.Base(baseTarget), len(calls), len(distinctFiles)),
						Impact:     meta.Impact,
						Suggestion: "Evaluate the parameterized helper once at the top level and pass the result down via `specialArgs`, `_module.args`, or function arguments.",
						DocsURL:    meta.DocsURL,
						Snippet:    c.Snippet,
					})
				}
			}
		}
	}

	// PERF230: Same local data file or directory read/parsed across >= 2 distinct files.
	if meta230, ok := LookupRule("PERF230"); ok && opts.ruleEnabled(meta230.ID, meta230.Severity) {
		byRead := make(map[string][]dataReadFact)
		for _, fr := range results {
			for _, dr := range fr.graphFacts.DataReads {
				byRead[dr.TargetKey] = append(byRead[dr.TargetKey], dr)
			}
		}
		for target, reads := range byRead {
			distinctFiles := make(map[string]bool)
			for _, r := range reads {
				distinctFiles[r.File] = true
			}
			if len(distinctFiles) < 2 {
				continue
			}
			reported := make(map[string]bool)
			for _, r := range reads {
				if reported[r.File] {
					continue
				}
				reported[r.File] = true
				diags = append(diags, Diagnostic{
					File:       r.File,
					RuleID:     meta230.ID,
					RuleName:   meta230.Name,
					Category:   meta230.Category,
					Severity:   meta230.Severity,
					Line:       r.Line,
					Col:        r.Col,
					EndLine:    r.EndLine,
					EndCol:     r.EndCol,
					Span:       r.Span,
					Message:    fmt.Sprintf("`%s` on `%s` is repeated across %d distinct files (%d total calls); Nix re-reads/re-parses the path independently at each call site.", r.Kind, filepath.Base(target), len(distinctFiles), len(reads)),
					Impact:     meta230.Impact,
					Suggestion: "Read and parse the shared data file/directory once in a common `.nix` module (memoized by `import`) or pass it down via `_module.args`/`specialArgs`.",
					DocsURL:    meta230.DocsURL,
					Snippet:    r.Snippet,
				})
			}
		}
	}
	// PERF240 & PERF241: Whole-program cross-file inter-procedural summary & heavy-module analysis.
	diags = append(diags, analyzeCrossFileInterproc(results, opts)...)
	return diags
}
