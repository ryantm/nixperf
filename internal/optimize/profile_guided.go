package optimize

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
)

// ProfileGuidedFinding is a dynamic-only optimization recommendation triggered when a
// pattern that is too noisy to lint purely statically is confirmed hot in a runtime flamegraph.
type ProfileGuidedFinding struct {
	Code       string  `json:"code"` // e.g. PG001..PG005
	Title      string  `json:"title"`
	File       string  `json:"file"`
	Line       int     `json:"line"`
	RuntimePct float64 `json:"runtime_pct"`
	HotFrame   string  `json:"hot_frame"`
	Snippet    string  `json:"snippet,omitempty"`
	Message    string  `json:"message"`
	Suggestion string  `json:"suggestion"`
}

const minProfileGuidedPct = 2.0

// analyzeProfileGuidedHotspots inspects hot user-code lines (>= 2% runtime share) for
// dynamic-only performance patterns that are intentionally not flagged statically.
func analyzeProfileGuidedHotspots(profRes *profile.ProfileResult, inlineExpr string, confirmed []CorrelatedFinding) []ProfileGuidedFinding {
	if profRes == nil || profRes.Flamegraph == nil {
		return nil
	}

	// Track lines already covered by ConfirmedHot line_match findings so we don't duplicate advice.
	covered := make(map[string]bool)
	for _, cf := range confirmed {
		if cf.Correlation == "line_match" {
			key := canonicalFile(cf.Diagnostic.File)
			for ln := cf.Diagnostic.Line - 1; ln <= cf.Diagnostic.EndLine+1; ln++ {
				covered[fmt.Sprintf("%s:%d", key, ln)] = true
			}
		}
	}

	// Deduplicate hot entries by (file, line), keeping max runtime share.
	type hotSite struct {
		file  string
		line  int
		pct   float64
		frame string
	}
	sites := make(map[string]hotSite)
	addHot := func(h profile.HotspotEntry) {
		if h.Line <= 0 {
			return
		}
		if h.Scope != "user" && h.Scope != "expr" {
			return
		}
		pct := h.InclPct
		if h.BoundaryPct > pct {
			pct = h.BoundaryPct
		}
		if pct < minProfileGuidedPct {
			return
		}
		f := canonicalFile(h.File)
		if h.Scope == "expr" {
			f = "<expr>"
		}
		k := fmt.Sprintf("%s:%d", f, h.Line)
		if covered[k] {
			return
		}
		if cur, exists := sites[k]; !exists || pct > cur.pct {
			sites[k] = hotSite{file: f, line: h.Line, pct: pct, frame: h.Display}
		}
	}
	for _, h := range profRes.Flamegraph.UserHotspots {
		addHot(h)
	}
	for _, h := range profRes.Flamegraph.TopInclusive {
		addHot(h)
	}
	for _, h := range profRes.Flamegraph.TopSelf {
		addHot(h)
	}
	if len(sites) == 0 {
		return nil
	}

	// Cache parsed files by canonical path.
	parsedFiles := make(map[string]*nixparse.File)
	getParsed := func(path string) *nixparse.File {
		if f, ok := parsedFiles[path]; ok {
			return f
		}
		var src []byte
		if path == "<expr>" {
			if inlineExpr == "" {
				parsedFiles[path] = nil
				return nil
			}
			src = []byte(inlineExpr)
		} else {
			data, err := os.ReadFile(path)
			if err != nil {
				parsedFiles[path] = nil
				return nil
			}
			src = data
		}
		f := nixparse.ParseBytes(path, src)
		parsedFiles[path] = f
		return f
	}

	var findings []ProfileGuidedFinding
	emitted := make(map[string]bool)

	for _, site := range sites {
		pf := getParsed(site.file)
		if pf == nil || pf.Root == nil {
			continue
		}
		snippet := strings.TrimSpace(pf.LineText(site.line))
		if len(snippet) > 160 {
			snippet = snippet[:157] + "..."
		}

		// Inspect AST nodes overlapping site.line (both AppExpr calls and hot operators/scopes).
		nixparse.Walk(pf.Root, func(node nixparse.Expr) bool {
			sp := node.GetSpan()
			startLn := pf.Lines.LineCol(sp.Start).Line
			endOff := sp.End
			if endOff > sp.Start {
				endOff--
			}
			endLn := pf.Lines.LineCol(endOff).Line
			if site.line < startLn || site.line > endLn {
				return true
			}

			var code, title, msg, sugg string

			switch n := node.(type) {
			case *nixparse.AppExpr:
				fn, _ := nixparse.FlattenApp(n)
				fnPath, ok := nixparse.StaticCallPath(fn)
				if !ok {
					return true
				}
				short := fnPath
				if idx := strings.LastIndex(fnPath, "."); idx >= 0 {
					short = fnPath[idx+1:]
				}
				switch short {
				case "unique", "subtractLists", "intersectLists", "mutuallyExclusive":
					code = "PG001"
					title = "Hot O(n^2) / O(n * m) pure-Nix list set operation"
					msg = fmt.Sprintf("Confirmed hot `lib.%s` at %.1f%% runtime share runs quadratic/O(n*m) linear scanning in pure Nix.", short, site.pct)
					sugg = "For string lists, index with `builtins.groupBy builtins.unsafeDiscardStringContext` or `builtins.listToAttrs` and query via `set ? ${x}` in O(n log n)."
				case "elem":
					code = "PG002"
					title = "Hot linear `builtins.elem` scan on dynamic list"
					msg = fmt.Sprintf("Confirmed hot `elem` call at %.1f%% runtime share scans a list linearly.", site.pct)
					sugg = "Pre-index the searched list once into an attrset (`builtins.listToAttrs`) outside the loop and test `set ? ${x}` in O(log n)."
				case "mkMerge", "evalModules", "attrsOf":
					code = "PG003"
					title = "Hot NixOS module-system evaluation site"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share is spending significant time inside module merging/type-checking.", fnPath, site.pct)
					sugg = "Prefer `lib.types.lazyAttrsOf` over strict `types.attrsOf`, hoist `mkIf` above large attrsets, and minimize stacked `mkMerge` layers."
				case "deepSeq", "callPackage", "override", "overrideAttrs":
					code = "PG004"
					title = "Hot strict forcing or repeated package instantiation"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share forces deep evaluation or repeatedly instantiates packages.", fnPath, site.pct)
					sugg = "Hoist/memoize `callPackage`/`.override` calls outside loops and avoid unnecessary `builtins.deepSeq` on large attrsets."
				case "recursiveUpdate", "mapAttrsRecursive", "filterAttrsRecursive":
					code = "PG005"
					title = "Hot deep attrset recursion"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share recursively walks nested attrsets in pure Nix.", fnPath, site.pct)
					sugg = "Use shallow C++ `//` when deep merging is unnecessary, or guard recursive walks with `mapAttrsRecursiveCond (as: !(lib.isDerivation as))`."
				case "match", "split", "splitString", "splitStringBy", "hasInfix", "replaceStrings", "replaceString", "trim", "trimWith", "stringAsChars", "normalizePath", "toCamelCase":
					code = "PG006"
					title = "Hot regex or string-parsing operation"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share executes expensive regex or per-character string processing.", fnPath, site.pct)
					sugg = "Keep regex patterns static for `RegexCache`, prefer `substring`/`hasPrefix` or single-pass `builtins.match` over `lib.splitString`, and replace `stringAsChars`/`normalizePath` with `builtins.replaceStrings`/`builtins.split`."
				case "sourceByRegex", "sourceByGlobs", "sourceFilesBySuffices", "cleanSource", "cleanSourceWith", "filterSource":
					code = "PG007"
					title = "Hot legacy source-filtering combinator"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share walks source files with pure-Nix regex/filter closures.", fnPath, site.pct)
					sugg = "Migrate to `lib.fileset.toSource` for declarative single-pass source filtering."
				case "fromJSON", "toJSON", "fromTOML", "importJSON", "importTOML", "fromHexString", "readFile", "readDir", "import":
					code = "PG008"
					title = "Hot JSON/TOML/hex parsing or filesystem I/O"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share repeatedly parses or reads files during evaluation.", fnPath, site.pct)
					sugg = "Memoize `readFile`/`fromJSON`/`fromTOML` results in an outer `let`, avoid `toJSON` round-trips, and prefer `.nix` files (cached by `fileEvalCache`) for large static datasets."
				case "naturalSort", "toposort", "listDfs", "compareLists", "findFirst", "findFirstIndex", "allUnique", "cartesianProduct", "mapCartesianProduct", "concatMapAttrs", "foldAttrs", "groupBy'", "zipAttrsWithNames":
					code = "PG009"
					title = "Hot O(n^2) or high-allocation `lib` collection helper"
					msg = fmt.Sprintf("Confirmed hot `lib.%s` at %.1f%% runtime share runs pure-Nix recursion, lazy folding, or multi-pass collection rebuilding.", short, site.pct)
					sugg = "Replace with native C++ builtins where possible (`builtins.sort builtins.lessThan`, `builtins.groupBy`, `builtins.zipAttrsWith`, `builtins.foldl'`, `builtins.listToAttrs`)."
				case "toSource", "fileFilter", "gitTracked", "gitTrackedWith", "unions", "listFilesRecursive", "path":
					code = "PG011"
					title = "Hot fileset or store-path traversal site"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share walks directory trees or constructs filesets repeatedly.", fnPath, site.pct)
					sugg = "Narrow the `root` directory, hoist `lib.fileset.toSource` / `builtins.path` out of per-package lambdas, and avoid `listFilesRecursive` on broad trees."
				case "toINI", "toINIWithGlobalSection", "toYAML", "toLua", "toKeyValue", "toPretty", "toDhall", "toGitINI", "toPlist", "toDconfINI", "toShellVars":
					code = "PG012"
					title = "Hot pure-Nix config generator serialization"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share serializes structured data in pure Nix.", fnPath, site.pct)
					sugg = "Use `builtins.toJSON` where JSON/YAML is accepted, hoist constant rendered configs, or offload large serialization to a build-time `pkgs.formats.*` generator."
				case "mkIf", "mkDefault", "mkForce", "mkOverride", "mkOption", "mkOrder", "mkBefore", "mkAfter", "submodule", "submoduleWith":
					code = "PG013"
					title = "Hot NixOS module option or priority wrapper site"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share drives module-system push-down or priority resolution.", fnPath, site.pct)
					sugg = "Avoid wrapping deeply nested multi-level `config` attrset trees in an outer `lib.mkIf` (which amplifies `pushDownContent` traversal), collapse nested `mkIf`/`mkMerge` (`PERF084`/`PERF116`), and use `lib.types.lazyAttrsOf` for submodule maps (`PERF070`)."
				case "elemAt", "tail", "head", "sublist", "take", "drop", "removeAttrs", "functionArgs", "intersectAttrs", "zipAttrsWith":
					code = "PG014"
					title = "Hot list indexing/slicing or attrset pruning site"
					msg = fmt.Sprintf("Confirmed hot `%s` at %.1f%% runtime share performs repeated list indexing/slicing or attrset introspection/pruning.", fnPath, site.pct)
					sugg = "Replace index-based `elemAt`/`take`/`drop` loops with single-pass `builtins.map`/`foldl'`, collapse chained `removeAttrs`, and hoist invariant `functionArgs`/`intersectAttrs` out of loops."
				default:
					return true
				}

			case *nixparse.BinaryExpr:
				if startLn != site.line {
					return true
				}
				switch n.Op {
				case nixparse.TokUpdate:
					code = "PG010"
					title = "Hot attribute set update (`//`) operator"
					msg = fmt.Sprintf("Confirmed hot `//` operator at %.1f%% runtime share is copying attrset bindings.", site.pct)
					sugg = "Keep the larger attrset on the LHS (`big // small`), merge batches via `builtins.listToAttrs` or `lib.mergeAttrsList`, and avoid `//` inside loops."
				case nixparse.TokConcat:
					code = "PG010"
					title = "Hot list concatenation (`++`) operator"
					msg = fmt.Sprintf("Confirmed hot `++` operator at %.1f%% runtime share is copying list arrays.", site.pct)
					sugg = "Collect sublists and flatten once with `builtins.concatLists` or `builtins.concatMap` instead of incremental `++`."
				case nixparse.TokEq:
					code = "PG010"
					title = "Hot structural equality (`==`) comparison"
					msg = fmt.Sprintf("Confirmed hot `==` at %.1f%% runtime share performs deep structural comparison (C++ Nix does not pointer-short-circuit top-level attrsets/lists).", site.pct)
					sugg = "Compare compact scalar keys (`a.outPath == b.outPath`, `a.id == b.id`) instead of whole attrsets/lists."
				default:
					return true
				}

			case *nixparse.WithExpr:
				if startLn != site.line {
					return true
				}
				code = "PG010"
				title = "Hot dynamic `with` scope"
				msg = fmt.Sprintf("Confirmed hot `with` scope at %.1f%% runtime share forces dynamic attribute lookups (`nrLookups`).", site.pct)
				sugg = "Replace with lexical `let inherit (...) ...; in` bindings."

			default:
				return true
			}

			dedupKey := fmt.Sprintf("%s:%s:%d", code, site.file, site.line)
			if emitted[dedupKey] {
				return true
			}
			emitted[dedupKey] = true
			findings = append(findings, ProfileGuidedFinding{
				Code:       code,
				Title:      title,
				File:       site.file,
				Line:       site.line,
				RuntimePct: site.pct,
				HotFrame:   site.frame,
				Snippet:    snippet,
				Message:    msg,
				Suggestion: sugg,
			})
			return true
		})
	}

	sort.Slice(findings, func(i, j int) bool {
		if findings[i].RuntimePct != findings[j].RuntimePct {
			return findings[i].RuntimePct > findings[j].RuntimePct
		}
		if findings[i].Code != findings[j].Code {
			return findings[i].Code < findings[j].Code
		}
		return findings[i].Line < findings[j].Line
	})
	return findings
}
