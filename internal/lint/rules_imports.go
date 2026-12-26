package lint

// Filesystem I/O, fetcher, fileset, source filter, import, and repeated-read/parse rules.

import (
	"fmt"
	"strings"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// PERF044: `lib.filesystem.listFilesRecursive ./.`
func (a *analyzer) checkRootListFilesRecursive(app *nixparse.AppExpr, arg nixparse.Expr) {
	if p, ok := nixparse.UnwrapParen(arg).(*nixparse.PathExpr); ok {
		if lit, static := p.StaticPath(); static && isRootOrParentPath(lit) {
			a.emit("PERF044", app.Span,
				fmt.Sprintf("`listFilesRecursive %s` recursively walks the entire root/parent directory tree during evaluation.", lit),
				"Scope `listFilesRecursive` to a specific subdirectory (e.g. `./modules`) or use `lib.fileset`.",
				nil)
		}
	}
}

// PERF192: `lib.fileset.unions [ ]` -> `lib.fileset.empty` and `lib.fileset.unions [ a b ]` -> `lib.fileset.union a b`.
func (a *analyzer) checkTrivialFilesetUnions(app *nixparse.AppExpr, fnName string, listArg nixparse.Expr) {
	if a.hasOverlappingFix(app.Span) {
		return
	}
	lst, ok := nixparse.UnwrapParen(listArg).(*nixparse.ListExpr)
	if !ok || (len(lst.Elems) != 0 && len(lst.Elems) != 2) {
		return
	}
	// Derive matching prefix (e.g. `lib.fileset.` or `fileset.`).
	idx := strings.LastIndex(fnName, ".")
	if idx < 0 {
		return
	}
	prefix := fnName[:idx+1]
	if len(lst.Elems) == 0 {
		repl := prefix + "empty"
		a.emit("PERF192", app.Span,
			fmt.Sprintf("`%s [ ]` runs list-folding fileset machinery for an empty fileset.", fnName),
			fmt.Sprintf("Replace with `%s`.", repl),
			&Fix{
				Title: "Replace empty `fileset.unions [ ]` with `fileset.empty`",
				Safe:  true,
				Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
			})
		return
	}
	if lst.Elems[0] == nil || lst.Elems[1] == nil {
		return
	}
	repl := a.maybeWrapExpr(fmt.Sprintf("%sunion %s %s", prefix, formatAsArg(a.file, lst.Elems[0]), formatAsArg(a.file, lst.Elems[1])))
	a.emit("PERF192", app.Span,
		fmt.Sprintf("`%s [ a b ]` allocates a temporary list and runs `foldl'` wrapper overhead instead of binary `%sunion`.", fnName, prefix),
		fmt.Sprintf("Replace with `%s`.", repl),
		&Fix{
			Title: "Replace 2-element `fileset.unions` with `fileset.union`",
			Safe:  true,
			Edits: []TextEdit{{Start: app.Span.Start, End: app.Span.End, Replacement: repl}},
		})
}

// PERF210: Unlocked remote `builtins.getFlake` and `builtins.trace` / `lib.traceVal*` inside traversal loops.
func (a *analyzer) checkUnpinnedGetFlake(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	s, ok := staticDoubleQuotedString(arg)
	if !ok {
		return
	}
	isRemote := strings.HasPrefix(s, "github:") ||
		strings.HasPrefix(s, "gitlab:") ||
		strings.HasPrefix(s, "sourcehut:") ||
		strings.HasPrefix(s, "git+http://") ||
		strings.HasPrefix(s, "git+https://") ||
		strings.HasPrefix(s, "https://") ||
		strings.HasPrefix(s, "http://") ||
		strings.HasPrefix(s, "flake:")
	if !isRemote {
		return
	}
	if strings.Contains(s, "rev=") || strings.Contains(s, "narHash=") {
		return
	}
	a.emit("PERF210", app.Span,
		fmt.Sprintf("`%s %q` fetches an unpinned remote flake during evaluation, bypassing `flake.lock` and eval caching.", fnName, s),
		"Pass the flake as a pinned `inputs` entry in `flake.nix`, or include an immutable `?rev=...&narHash=...` lock parameter.",
		nil)
}

// PERF065: repeated `builtins.readFile` / `builtins.readDir` / `lib.importJSON` / `lib.importTOML`
// on the exact same static path in one file.
func (a *analyzer) checkRepeatedReadFile(app *nixparse.AppExpr, fnName string, pathArg nixparse.Expr) {
	p, ok := nixparse.UnwrapParen(pathArg).(*nixparse.PathExpr)
	if !ok {
		return
	}
	lit, static := p.StaticPath()
	if !static {
		return
	}
	if a.staticReadFiles == nil {
		a.staticReadFiles = make(map[string]int)
	}
	key := shortFnName(fnName) + ":" + lit
	a.staticReadFiles[key]++
	if a.staticReadFiles[key] >= 2 {
		a.emit("PERF065", app.Span,
			fmt.Sprintf("`%s %s` is called multiple times on the same static path in this file.", fnName, lit),
			fmt.Sprintf("Hoist `%s %s` into a shared `let` binding.", fnName, lit),
			nil)
	}
}

// PERF016 enhancement: `builtins.path { path = ./.; ... }` without a `filter` binding.
func (a *analyzer) checkBuiltinsPathUnfilteredRoot(app *nixparse.AppExpr, arg nixparse.Expr) {
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok {
		return
	}
	hasRoot, hasFilter := false, false
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) == 1 && !nb.Path[0].IsDynamic {
				if nb.Path[0].Static == "path" {
					if pe, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
						if lit, static := pe.StaticPath(); static && isRootOrParentPath(lit) {
							hasRoot = true
						}
					}
				} else if nb.Path[0].Static == "filter" {
					hasFilter = true
				}
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == "filter" {
					hasFilter = true
				}
			}
		}
	}
	if hasRoot && !hasFilter {
		a.emit("PERF016", app.Span,
			"`builtins.path { path = ./. }` without a `filter` copies the entire working tree into the Nix store.",
			"Add a `filter = ...;` predicate or use `lib.fileset.toSource` / `lib.cleanSource ./.`.",
			nil)
	}
}

// PERF229: Repeated identical pure parsing call (`fromJSON`/`fromTOML`/`importJSON`/`importTOML`)
// on the same variable/select path within the same file.
func (a *analyzer) checkRepeatedParseCallInFile(app *nixparse.AppExpr, fnName string, arg nixparse.Expr) {
	sh := shortFnName(fnName)
	switch sh {
	case "fromJSON", "fromTOML", "importJSON", "importTOML":
	default:
		return
	}
	if !(strings.HasPrefix(fnName, "builtins.") || strings.HasPrefix(fnName, "lib.") ||
		sh == "fromJSON" || sh == "fromTOML" || sh == "importJSON" || sh == "importTOML") {
		return
	}
	// Extract a canonical key for simple path / select / PathExpr arguments,
	// including the lexical binding scope ID so unrelated lambdas with the same
	// parameter name (e.g. `value:`) are never conflated.
	var argKey string
	scopeID := 0
	rootOfPath := func(cp string) string {
		if dot := strings.IndexByte(cp, '.'); dot >= 0 {
			return cp[:dot]
		}
		return cp
	}
	u := nixparse.UnwrapParen(arg)
	if cp, ok := nixparse.StaticCallPath(u); ok {
		argKey = cp
		scopeID = a.bindingScopeID(rootOfPath(cp))
	} else if pe, ok := u.(*nixparse.PathExpr); ok {
		if lit, static := pe.StaticPath(); static {
			argKey = lit
		}
	} else if innerApp, ok := u.(*nixparse.AppExpr); ok {
		// e.g. `builtins.fromJSON (builtins.readFile ./data.json)` — key on inner readFile path
		if _, rfArgs, ok := a.matchCall(innerApp, "readFile"); ok && len(rfArgs) == 1 {
			if cp, ok := nixparse.StaticCallPath(rfArgs[0]); ok {
				argKey = "readFile:" + cp
				scopeID = a.bindingScopeID(rootOfPath(cp))
			}
		}
	}
	if argKey == "" {
		return
	}
	if a.repeatedParseCalls == nil {
		a.repeatedParseCalls = make(map[string]int)
	}
	key := fmt.Sprintf("%s:%d:%s", sh, scopeID, argKey)
	a.repeatedParseCalls[key]++
	if a.repeatedParseCalls[key] == 2 {
		a.emit("PERF229", app.Span,
			fmt.Sprintf("`%s` is called multiple times on the same input (`%s`) in this file; Nix does not memoize separate parse calls.", fnName, argKey),
			fmt.Sprintf("Bind `parsed = %s %s;` once in a shared `let` and reuse the binding.", fnName, strings.TrimSpace(a.file.Slice(arg.GetSpan()))),
			nil)
	}
}

// PERF077: `builtins.fetchTarball` without `sha256` / `hash`.
func (a *analyzer) checkUnpinnedFetchTarball(app *nixparse.AppExpr, arg nixparse.Expr) {
	u := nixparse.UnwrapParen(arg)
	if _, isStr := u.(*nixparse.StringExpr); isStr {
		a.emit("PERF077", app.Span,
			"`builtins.fetchTarball` with a plain URL (no `sha256`) re-downloads on `tarball-ttl` expiry during evaluation.",
			"Pin a `sha256` in `builtins.fetchTarball { url = ...; sha256 = ...; }` or move to flake inputs.",
			nil)
		return
	}
	if as, ok := u.(*nixparse.AttrSetExpr); ok && len(as.Bindings) > 0 {
		hasHash := false
		for _, b := range as.Bindings {
			switch nb := b.(type) {
			case *nixparse.AttrBinding:
				if len(nb.Path) == 1 && !nb.Path[0].IsDynamic && (nb.Path[0].Static == "sha256" || nb.Path[0].Static == "hash") {
					hasHash = true
				}
			case *nixparse.InheritBinding:
				for _, seg := range nb.Attrs {
					if !seg.IsDynamic && (seg.Static == "sha256" || seg.Static == "hash") {
						hasHash = true
					}
				}
			}
		}
		if !hasHash {
			a.emit("PERF077", app.Span,
				"`builtins.fetchTarball { ... }` without `sha256` re-downloads on `tarball-ttl` expiry during evaluation.",
				"Add `sha256 = ...;` or move the dependency to a flake input.",
				nil)
		}
	}
}

// PERF100: `builtins.fetchGit { url = "https://..."; ... }` without `shallow = true;` clones full Git history during eval.
func (a *analyzer) checkNonShallowFetchGit(app *nixparse.AppExpr, arg nixparse.Expr) {
	as, ok := nixparse.UnwrapParen(arg).(*nixparse.AttrSetExpr)
	if !ok || len(as.Bindings) == 0 {
		return
	}
	hasRemoteURL := false
	hasShallow := false
	for _, b := range as.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) != 1 || nb.Path[0].IsDynamic {
				continue
			}
			switch nb.Path[0].Static {
			case "url":
				if se, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.StringExpr); ok {
					if lit, static := se.StaticString(); static {
						if strings.HasPrefix(lit, "http://") || strings.HasPrefix(lit, "https://") ||
							strings.HasPrefix(lit, "ssh://") || strings.HasPrefix(lit, "git://") ||
							strings.HasPrefix(lit, "git@") {
							hasRemoteURL = true
						}
					}
				}
			case "shallow":
				hasShallow = true
			}
		case *nixparse.InheritBinding:
			for _, seg := range nb.Attrs {
				if !seg.IsDynamic && seg.Static == "shallow" {
					hasShallow = true
				}
			}
		}
	}
	if hasRemoteURL && !hasShallow {
		a.emit("PERF100", app.Span,
			"`builtins.fetchGit` with a remote URL and no `shallow = true;` clones the full Git commit history during evaluation.",
			"Add `shallow = true;` (when git history is not needed) or move the dependency to a flake input.",
			nil)
	}
}

// PERF108: `builtins.scopedImport` bypasses `fileEvalCache` and leaks parsed ASTs.
func (a *analyzer) checkScopedImport(app *nixparse.AppExpr) {
	a.emit("PERF108", app.Span,
		"`builtins.scopedImport` bypasses Nix's `fileEvalCache` and `importResolutionCache`, re-parsing the file and permanently leaking AST nodes into `mem.exprs` per call.",
		"Use `import ./file.nix` returning a function `scope: ...` so Nix caches parsing and evaluation across calls.",
		nil)
}

// PERF110: `stringLength`/`substring`/`unsafeDiscardStringContext` called on a path literal silently copies to `/nix/store`.
func (a *analyzer) checkPathInStringPrimop(app *nixparse.AppExpr, short string, args []nixparse.Expr) {
	var target nixparse.Expr
	switch short {
	case "stringLength", "unsafeDiscardStringContext":
		if len(args) != 1 {
			return
		}
		target = args[0]
	case "substring":
		if len(args) != 3 {
			return
		}
		target = args[2]
	default:
		return
	}
	p, ok := nixparse.UnwrapParen(target).(*nixparse.PathExpr)
	if !ok {
		return
	}
	a.emit("PERF110", app.Span,
		fmt.Sprintf("`builtins.%s` on path literal `%s` calls `coerceToString` with `copyToStore = true`, silently NAR-hashing and copying the path into `/nix/store` during evaluation.", short, strings.TrimSpace(a.file.Slice(p.Span))),
		"Convert with `builtins.toString` if you only need the source path string, or filter first with `lib.fileset` if a store path is intended.",
		nil)
}

// PERF122: Legacy regex/glob source filters (`sourceByRegex`, `sourceByGlobs`, `sourceFilesBySuffices`, stacked `filterSource`/`cleanSourceWith`).
func (a *analyzer) checkLegacySourceFilter(app *nixparse.AppExpr, short string, args []nixparse.Expr) {
	switch short {
	case "sourceByRegex", "sourceByGlobs", "sourceFilesBySuffices":
		if len(args) < 2 {
			return
		}
		a.emit("PERF122", app.Span,
			fmt.Sprintf("`lib.%s` runs pure-Nix per-file regex/glob filtering across the entire tree (including `.git` / build dirs) during evaluation.", short),
			"Migrate to `lib.fileset.toSource` for declarative single-pass source filtering with zero per-file regex overhead.",
			nil)
	case "filterSource", "cleanSourceWith":
		if len(args) < 1 {
			return
		}
		last := args[len(args)-1]
		if _, _, ok := matchCall(last, "filterSource"); ok {
			a.emit("PERF122", app.Span,
				"Stacked `filterSource` calls walk and copy the source tree into `/nix/store` multiple times.",
				"Combine filter predicates into one pass or use `lib.fileset.toSource`.",
				nil)
		} else if _, _, ok := matchCall(last, "cleanSourceWith"); ok {
			a.emit("PERF122", app.Span,
				"Stacked `lib.cleanSourceWith` calls layer pure-Nix filter closures per file across the source tree.",
				"Combine filters into a single `lib.fileset.toSource` call.",
				nil)
		}
	}
}
