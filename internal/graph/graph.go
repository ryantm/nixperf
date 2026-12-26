package graph

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/report"
)

// NodeKind classifies the architectural role of a .nix file in a repository.
type NodeKind string

const (
	NodeFlake       NodeKind = "flake"
	NodeNixOSModule NodeKind = "nixos-module"
	NodeOverlay     NodeKind = "overlay"
	NodePackage     NodeKind = "package"
	NodeLib         NodeKind = "lib"
	NodeDataLoader  NodeKind = "data-loader"
	NodeOther       NodeKind = "other"
)

// EdgeKind classifies how one .nix file references another.
type EdgeKind string

const (
	EdgeImport       EdgeKind = "import"
	EdgeImportParam  EdgeKind = "import-param"
	EdgeCallPackage  EdgeKind = "call-package"
	EdgeModuleImport EdgeKind = "module-import"
	EdgeDirLoad      EdgeKind = "dir-load"
	EdgeOverlay      EdgeKind = "overlay"
	EdgePathRef      EdgeKind = "path-ref"
)

// BuildOptions controls repository scanning and graph construction.
type BuildOptions struct {
	Excludes    []string
	Workers     int
	MaxFiles    int
	Entrypoints []string // Optional explicit entrypoints (repo-relative or absolute paths)
}

// NodeMetrics holds static AST and evaluation-heaviness metrics for a .nix file.
type NodeMetrics struct {
	Bytes              int      `json:"bytes"`
	Lines              int      `json:"lines"`
	ASTNodes           int      `json:"ast_nodes"`
	ParseErrors        int      `json:"parse_errors"`
	IOCalls            int      `json:"io_calls"`
	ReadFileCalls      int      `json:"read_file_calls"`
	ReadDirCalls       int      `json:"read_dir_calls"`
	FromJSONCalls      int      `json:"from_json_calls"`
	ImportNixpkgsCalls int      `json:"import_nixpkgs_calls"`
	OverlayExtendCalls int      `json:"overlay_extend_calls"`
	OverlayStackCount  int      `json:"overlay_stack_count"`
	DynamicImports     int      `json:"dynamic_imports"`
	EagerIOInImports   bool     `json:"eager_io_in_imports"`
	WeightScore        int      `json:"weight_score"`
	HeavyReasons       []string `json:"heavy_reasons,omitempty"`
}

// IsHeavy returns true if the node performs notable evaluation-time work.
func (m NodeMetrics) IsHeavy() bool {
	return len(m.HeavyReasons) > 0
}

// FlakeInput describes a declared input in a flake.nix file.
type FlakeInput struct {
	Name    string   `json:"name"`
	URL     string   `json:"url,omitempty"`
	Follows []string `json:"follows,omitempty"`
	Line    int      `json:"line"`
}

// FlakeLockDup describes a duplicate locked nixpkgs instance in flake.lock.
type FlakeLockDup struct {
	FlakeFile   string `json:"flake_file"`
	DirectInput string `json:"direct_input"`
	FollowsPath string `json:"follows_path"`
	TargetNode  string `json:"target_node"`
	RevShort    string `json:"rev_short"`
}

// NixpkgsSite records a direct `import <nixpkgs>` / `import nixpkgs` instantiation.
type NixpkgsSite struct {
	File   string   `json:"file"`
	Line   int      `json:"line"`
	Col    int      `json:"col"`
	Target string   `json:"target"`
	Chain  []string `json:"chain,omitempty"`
}

// Node represents a single .nix file in the repository dependency graph.
type Node struct {
	Path         string        `json:"path"` // Repo-relative slash-normalized path
	AbsPath      string        `json:"-"`
	Kind         NodeKind      `json:"kind"`
	Metrics      NodeMetrics   `json:"metrics"`
	FlakeInputs  []FlakeInput  `json:"flake_inputs,omitempty"`
	NixpkgsSites []NixpkgsSite `json:"nixpkgs_sites,omitempty"`
	InDegree     int           `json:"in_degree"`
	OutDegree    int           `json:"out_degree"`
}

// Edge represents a static directed dependency from one .nix file to another.
type Edge struct {
	From          string   `json:"from"`
	To            string   `json:"to"`
	Kind          EdgeKind `json:"kind"`
	Line          int      `json:"line"`
	Col           int      `json:"col"`
	Parameterized bool     `json:"parameterized,omitempty"`
	RawRef        string   `json:"raw_ref,omitempty"`
}

// Graph is the whole-program static dependency graph of a Nix repository.
type Graph struct {
	RootDir         string            `json:"root_dir"`
	Duration        time.Duration     `json:"duration_ns"`
	Nodes           map[string]*Node  `json:"nodes"`
	NodeOrder       []string          `json:"-"` // Deterministic sorted node paths
	Edges           []Edge            `json:"edges"`
	OutEdges        map[string][]Edge `json:"-"`
	InEdges         map[string][]Edge `json:"-"`
	FlakeLockDups   []FlakeLockDup    `json:"flake_lock_dups,omitempty"`
	ExplicitEntries []string          `json:"-"`
}

// rawEdge is collected per file before resolving paths against the repository file index.
type rawEdge struct {
	Kind          EdgeKind
	RawRef        string
	TargetAbs     string // Resolved absolute path (file or directory)
	IsDirScan     bool   // True for readDir / packagesFromDirectoryRecursive / listFilesRecursive
	Recursive     bool   // True for packagesFromDirectoryRecursive / listFilesRecursive
	PkgDirMode    bool   // True for packagesFromDirectoryRecursive semantics
	Parameterized bool
	Line          int
	Col           int
}

type parsedFileFacts struct {
	RelPath       string
	AbsPath       string
	Node          *Node
	RawEdges      []rawEdge
	FlakeLockDups []FlakeLockDup
}

// Build scans rootDir in parallel, parses all .nix files, and constructs the dependency graph.
func Build(rootDir string, opts BuildOptions) (*Graph, error) {
	start := time.Now()
	if rootDir == "" {
		rootDir = "."
	}
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, fmt.Errorf("resolve root dir: %w", err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("stat root dir: %w", err)
	}
	if !info.IsDir() {
		absRoot = filepath.Dir(absRoot)
	}

	files, err := lint.CollectNixFiles([]string{absRoot}, opts.Excludes, opts.MaxFiles)
	if err != nil {
		return nil, fmt.Errorf("collect nix files: %w", err)
	}

	// Build canonical absolute -> repo-relative index.
	absToRel := make(map[string]string, len(files))
	relToAbs := make(map[string]string, len(files))
	relPaths := make([]string, 0, len(files))
	for _, f := range files {
		absFile, err := filepath.Abs(filepath.Clean(f))
		if err != nil {
			absFile = filepath.Clean(f)
		}
		rel, err := filepath.Rel(absRoot, absFile)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = report.CleanRelPath(rel)
		if rel == "" {
			continue
		}
		if _, exists := relToAbs[rel]; exists {
			continue
		}
		absToRel[absFile] = rel
		relToAbs[rel] = absFile
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)

	// Parallel parse and per-file fact extraction.
	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > len(relPaths) && len(relPaths) > 0 {
		workers = len(relPaths)
	}
	if workers < 1 {
		workers = 1
	}

	facts := make([]parsedFileFacts, len(relPaths))
	jobs := make(chan int, len(relPaths))
	for i := range relPaths {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				rel := relPaths[idx]
				abs := relToAbs[rel]
				facts[idx] = extractFileFacts(rel, abs)
			}
		}()
	}
	wg.Wait()

	g := &Graph{
		RootDir:   absRoot,
		Nodes:     make(map[string]*Node, len(relPaths)),
		NodeOrder: relPaths,
		OutEdges:  make(map[string][]Edge, len(relPaths)),
		InEdges:   make(map[string][]Edge, len(relPaths)),
	}

	// Normalize optional explicit entrypoints.
	for _, ep := range opts.Entrypoints {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		cand := ep
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(absRoot, cand)
		}
		if absCand, err := filepath.Abs(filepath.Clean(cand)); err == nil {
			if rel, ok := absToRel[absCand]; ok {
				g.ExplicitEntries = append(g.ExplicitEntries, rel)
			}
		}
	}

	// Register nodes and flake.lock duplicates.
	for _, ff := range facts {
		g.Nodes[ff.RelPath] = ff.Node
		g.FlakeLockDups = append(g.FlakeLockDups, ff.FlakeLockDups...)
	}

	// Build directory -> child .nix index to resolve readDir / packagesFromDirectoryRecursive quickly.
	dirIndex := buildDirIndex(relPaths, absRoot)

	// Resolve all raw edges against known repository nodes.
	type edgeKey struct {
		from string
		to   string
		kind EdgeKind
		line int
		col  int
	}
	seenEdges := make(map[edgeKey]bool)

	addEdge := func(e Edge) {
		k := edgeKey{from: e.From, to: e.To, kind: e.Kind, line: e.Line, col: e.Col}
		if seenEdges[k] {
			return
		}
		seenEdges[k] = true
		g.Edges = append(g.Edges, e)
		g.OutEdges[e.From] = append(g.OutEdges[e.From], e)
		g.InEdges[e.To] = append(g.InEdges[e.To], e)
	}

	for _, ff := range facts {
		for _, re := range ff.RawEdges {
			if re.IsDirScan {
				targets := resolveDirScanTargets(re, ff.RelPath, absRoot, dirIndex)
				for _, targetRel := range targets {
					addEdge(Edge{
						From:          ff.RelPath,
						To:            targetRel,
						Kind:          re.Kind,
						Line:          re.Line,
						Col:           re.Col,
						Parameterized: re.Parameterized,
						RawRef:        re.RawRef,
					})
				}
				continue
			}
			targetRel := resolveTargetFile(re.TargetAbs, absToRel)
			if targetRel == "" {
				continue
			}
			// Bare path references (e.g. `src = ./.` or `source = ./.`) in a `default.nix`
			// refer to the directory as a source tree, not a recursive self-import.
			if re.Kind == EdgePathRef && targetRel == ff.RelPath {
				continue
			}
			addEdge(Edge{
				From:          ff.RelPath,
				To:            targetRel,
				Kind:          re.Kind,
				Line:          re.Line,
				Col:           re.Col,
				Parameterized: re.Parameterized,
				RawRef:        re.RawRef,
			})
		}
	}

	// Sort edges deterministically.
	sort.Slice(g.Edges, func(i, j int) bool {
		return compareEdge(g.Edges[i], g.Edges[j])
	})
	for _, rel := range g.NodeOrder {
		sort.Slice(g.OutEdges[rel], func(i, j int) bool {
			return compareEdge(g.OutEdges[rel][i], g.OutEdges[rel][j])
		})
		sort.Slice(g.InEdges[rel], func(i, j int) bool {
			return compareEdge(g.InEdges[rel][i], g.InEdges[rel][j])
		})
		n := g.Nodes[rel]
		n.OutDegree = len(g.OutEdges[rel])
		n.InDegree = len(g.InEdges[rel])
	}

	// Refine node classifications using incoming edge context for ambiguous `other` nodes.
	refineNodeKinds(g)

	g.Duration = time.Since(start)
	return g, nil
}

func compareEdge(a, b Edge) bool {
	if a.From != b.From {
		return a.From < b.From
	}
	if a.To != b.To {
		return a.To < b.To
	}
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.Col != b.Col {
		return a.Col < b.Col
	}
	return a.Kind < b.Kind
}

func resolveTargetFile(targetAbs string, absToRel map[string]string) string {
	clean := filepath.Clean(targetAbs)
	if rel, ok := absToRel[clean]; ok {
		return rel
	}
	// Nix resolves directory imports to <dir>/default.nix (or flake.nix for path:./subflake).
	def := filepath.Join(clean, "default.nix")
	if rel, ok := absToRel[def]; ok {
		return rel
	}
	flk := filepath.Join(clean, "flake.nix")
	if rel, ok := absToRel[flk]; ok {
		return rel
	}
	return ""
}

type dirIndexEntry struct {
	directFiles []string // direct *.nix files in this dir (repo-relative)
	subDefault  []string // direct <subdir>/default.nix files (repo-relative)
	subDirs     []string // direct child dir keys (repo-relative, "" for root)
	hasPkgNix   bool     // true if package.nix exists directly in this dir
	pkgNixRel   string
}

func buildDirIndex(relPaths []string, absRoot string) map[string]*dirIndexEntry {
	_ = absRoot
	idx := make(map[string]*dirIndexEntry)
	ensure := func(dir string) *dirIndexEntry {
		if e, ok := idx[dir]; ok {
			return e
		}
		e := &dirIndexEntry{}
		idx[dir] = e
		return e
	}
	subDirSeen := make(map[string]map[string]bool)
	addSubDir := func(parent, child string) {
		if subDirSeen[parent] == nil {
			subDirSeen[parent] = make(map[string]bool)
		}
		if !subDirSeen[parent][child] {
			subDirSeen[parent][child] = true
			ensure(parent).subDirs = append(ensure(parent).subDirs, child)
		}
	}

	for _, rel := range relPaths {
		dir := pathDir(rel)
		base := filepath.Base(rel)
		entry := ensure(dir)
		entry.directFiles = append(entry.directFiles, rel)
		if base == "package.nix" {
			entry.hasPkgNix = true
			entry.pkgNixRel = rel
		}
		if base == "default.nix" && dir != "" {
			parent := pathDir(dir)
			ensure(parent).subDefault = append(ensure(parent).subDefault, rel)
		}
		// Register ancestor chain for recursive traversals.
		cur := dir
		for cur != "" {
			parent := pathDir(cur)
			addSubDir(parent, cur)
			cur = parent
		}
	}
	for _, e := range idx {
		sort.Strings(e.directFiles)
		sort.Strings(e.subDefault)
		sort.Strings(e.subDirs)
	}
	return idx
}

func pathDir(relSlash string) string {
	i := strings.LastIndexByte(relSlash, '/')
	if i < 0 {
		return ""
	}
	return relSlash[:i]
}

func resolveDirScanTargets(re rawEdge, fromRel, absRoot string, dirIdx map[string]*dirIndexEntry) []string {
	relDir, err := filepath.Rel(absRoot, filepath.Clean(re.TargetAbs))
	if err != nil || strings.HasPrefix(relDir, "..") {
		return nil
	}
	relDir = report.CleanRelPath(relDir)

	var out []string
	seen := make(map[string]bool)
	add := func(r string) {
		if r == "" || r == fromRel || seen[r] {
			return
		}
		seen[r] = true
		out = append(out, r)
	}

	if re.PkgDirMode {
		// packagesFromDirectoryRecursive semantics:
		// For each subdir: if it has package.nix, import only package.nix;
		// otherwise import all direct *.nix files and recurse into subdirs.
		var walkPkg func(dir string, isRoot bool)
		walkPkg = func(dir string, isRoot bool) {
			entry, ok := dirIdx[dir]
			if !ok {
				return
			}
			if !isRoot && entry.hasPkgNix {
				add(entry.pkgNixRel)
				return
			}
			for _, f := range entry.directFiles {
				add(f)
			}
			for _, sub := range entry.subDirs {
				walkPkg(sub, false)
			}
		}
		walkPkg(relDir, true)
	} else if re.Recursive {
		var walkAll func(dir string)
		walkAll = func(dir string) {
			entry, ok := dirIdx[dir]
			if !ok {
				return
			}
			for _, f := range entry.directFiles {
				add(f)
			}
			for _, sub := range entry.subDirs {
				walkAll(sub)
			}
		}
		walkAll(relDir)
	} else {
		// Direct readDir: direct *.nix files and direct <subdir>/default.nix (excluding self).
		if entry, ok := dirIdx[relDir]; ok {
			for _, f := range entry.directFiles {
				add(f)
			}
			for _, d := range entry.subDefault {
				add(d)
			}
		}
	}

	sort.Strings(out)
	return out
}

func extractFileFacts(relPath, absPath string) parsedFileFacts {
	src, err := os.ReadFile(absPath)
	node := &Node{
		Path:    relPath,
		AbsPath: absPath,
		Kind:    NodeOther,
	}
	ff := parsedFileFacts{
		RelPath: relPath,
		AbsPath: absPath,
		Node:    node,
	}
	if err != nil {
		node.Metrics.ParseErrors = 1
		return ff
	}

	parsed := nixparse.ParseBytes(absPath, src)
	node.Metrics.Bytes = len(src)
	node.Metrics.Lines = parsed.Lines.LineCount()
	node.Metrics.ParseErrors = len(parsed.Errors)

	if parsed.Root == nil {
		if filepath.Base(relPath) == "flake.nix" {
			node.Kind = NodeFlake
		}
		return ff
	}

	baseDir := filepath.Dir(absPath)
	ext := &fileExtractor{
		relPath:       relPath,
		absPath:       absPath,
		baseDir:       baseDir,
		file:          parsed,
		node:          node,
		visitedApps:   make(map[*nixparse.AppExpr]bool),
		consumedPaths: make(map[*nixparse.PathExpr]bool),
	}

	// Collect static path bindings from top-level and nested let expressions.
	ext.walkExpr(parsed.Root, nil)

	// Extract flake.nix inputs and inspect sibling flake.lock.
	if filepath.Base(relPath) == "flake.nix" {
		node.Kind = NodeFlake
		node.FlakeInputs = extractFlakeInputs(parsed, &ext.rawEdges, baseDir)
		ff.FlakeLockDups = inspectSiblingFlakeLock(relPath, absPath)
	} else {
		node.Kind = classifyNodeAST(relPath, parsed.Root, &node.Metrics)
	}

	// Compute composite weight score and heavy reasons.
	computeNodeWeight(node)

	ff.RawEdges = ext.rawEdges
	return ff
}

type fileExtractor struct {
	relPath       string
	absPath       string
	baseDir       string
	file          *nixparse.File
	node          *Node
	rawEdges      []rawEdge
	visitedApps   map[*nixparse.AppExpr]bool
	consumedPaths map[*nixparse.PathExpr]bool
}

func (e *fileExtractor) pos(sp nixparse.Span) nixparse.Pos {
	return e.file.Lines.LineCol(sp.Start)
}

func (e *fileExtractor) addRawEdge(kind EdgeKind, rawRef, targetAbs string, param bool, sp nixparse.Span) {
	p := e.pos(sp)
	e.rawEdges = append(e.rawEdges, rawEdge{
		Kind:          kind,
		RawRef:        rawRef,
		TargetAbs:     targetAbs,
		Parameterized: param,
		Line:          p.Line,
		Col:           p.Col,
	})
}

func (e *fileExtractor) addDirEdge(rawRef, dirAbs string, recursive, pkgDir bool, sp nixparse.Span) {
	p := e.pos(sp)
	e.rawEdges = append(e.rawEdges, rawEdge{
		Kind:       EdgeDirLoad,
		RawRef:     rawRef,
		TargetAbs:  dirAbs,
		IsDirScan:  true,
		Recursive:  recursive,
		PkgDirMode: pkgDir,
		Line:       p.Line,
		Col:        p.Col,
	})
}

func (e *fileExtractor) markConsumed(expr nixparse.Expr) {
	if expr == nil {
		return
	}
	nixparse.Walk(expr, func(n nixparse.Expr) bool {
		if pe, ok := n.(*nixparse.PathExpr); ok {
			e.consumedPaths[pe] = true
		}
		return true
	})
}

// resolveExprStaticPath attempts to resolve a static local path expression, supporting:
// - ./foo.nix, ../bar
// - ./dir + "/foo.nix"
// - identifier bound to a static path in a enclosing `let`
func (e *fileExtractor) resolveExprStaticPath(expr nixparse.Expr, pathEnv map[string]string) (raw string, absPath string, ok bool) {
	u := nixparse.UnwrapParen(expr)
	switch n := u.(type) {
	case *nixparse.PathExpr:
		lit, static := n.StaticPath()
		if !static || lit == "" {
			return "", "", false
		}
		if filepath.IsAbs(lit) {
			return lit, filepath.Clean(lit), true
		}
		return lit, filepath.Clean(filepath.Join(e.baseDir, lit)), true
	case *nixparse.Ident:
		if bound, exists := pathEnv[n.Name]; exists {
			return n.Name, bound, true
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokPlus {
			lRaw, lAbs, lOK := e.resolveExprStaticPath(n.Left, pathEnv)
			if lOK {
				if rs, ok := nixparse.UnwrapParen(n.Right).(*nixparse.StringExpr); ok {
					if suffix, static := rs.StaticString(); static {
						joined := filepath.Clean(filepath.Join(lAbs, strings.TrimPrefix(suffix, "/")))
						return lRaw + suffix, joined, true
					}
				}
			}
		}
	}
	return "", "", false
}

func (e *fileExtractor) walkExpr(expr nixparse.Expr, pathEnv map[string]string) {
	if expr == nil {
		return
	}
	e.node.Metrics.ASTNodes++

	switch n := expr.(type) {
	case *nixparse.LetExpr:
		nextEnv := copyMap(pathEnv)
		// Pass 1: record static path bindings in `let`.
		for _, b := range n.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) != 1 || ab.Path[0].IsDynamic {
				continue
			}
			if _, absP, ok := e.resolveExprStaticPath(ab.Value, nextEnv); ok {
				nextEnv[ab.Path[0].Static] = absP
			}
		}
		// Pass 2: walk bindings and body.
		for _, b := range n.Bindings {
			e.walkBinding(b, nextEnv)
		}
		e.walkExpr(n.Body, nextEnv)

	case *nixparse.AttrSetExpr:
		for _, b := range n.Bindings {
			e.walkBinding(b, pathEnv)
		}

	case *nixparse.AppExpr:
		if !e.visitedApps[n] {
			e.markAppChainVisited(n)
			e.inspectApp(n, pathEnv)
		}
		e.walkExpr(n.Fn, pathEnv)
		e.walkExpr(n.Arg, pathEnv)

	case *nixparse.PathExpr:
		if !e.consumedPaths[n] {
			if lit, static := n.StaticPath(); static && lit != "" && lit != "./." && lit != "." && lit != ".." {
				absTarget := lit
				if !filepath.IsAbs(absTarget) {
					absTarget = filepath.Clean(filepath.Join(e.baseDir, lit))
				}
				e.addRawEdge(EdgePathRef, lit, absTarget, false, n.Span)
			}
		}
		for _, p := range n.Parts {
			if p.IsExpr {
				e.walkExpr(p.Expr, pathEnv)
			}
		}

	case *nixparse.StringExpr:
		for _, p := range n.Parts {
			if p.IsExpr {
				e.walkExpr(p.Expr, pathEnv)
			}
		}
	case *nixparse.ListExpr:
		for _, el := range n.Elems {
			e.walkExpr(el, pathEnv)
		}
	case *nixparse.IfExpr:
		e.walkExpr(n.Cond, pathEnv)
		e.walkExpr(n.Then, pathEnv)
		e.walkExpr(n.Else, pathEnv)
	case *nixparse.WithExpr:
		e.walkExpr(n.Namespace, pathEnv)
		e.walkExpr(n.Body, pathEnv)
	case *nixparse.AssertExpr:
		e.walkExpr(n.Cond, pathEnv)
		e.walkExpr(n.Body, pathEnv)
	case *nixparse.LambdaExpr:
		for _, f := range n.Formals {
			if f.Default != nil {
				e.walkExpr(f.Default, pathEnv)
			}
		}
		e.walkExpr(n.Body, pathEnv)
	case *nixparse.SelectExpr:
		e.walkExpr(n.Target, pathEnv)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				e.walkExpr(seg.Dynamic, pathEnv)
			}
		}
		if n.Default != nil {
			e.walkExpr(n.Default, pathEnv)
		}
	case *nixparse.HasAttrExpr:
		e.walkExpr(n.Target, pathEnv)
		for _, seg := range n.Path {
			if seg.IsDynamic {
				e.walkExpr(seg.Dynamic, pathEnv)
			}
		}
	case *nixparse.UnaryExpr:
		e.walkExpr(n.Expr, pathEnv)
	case *nixparse.BinaryExpr:
		e.walkExpr(n.Left, pathEnv)
		e.walkExpr(n.Right, pathEnv)
	case *nixparse.ParenExpr:
		e.walkExpr(n.Expr, pathEnv)
	}
}

func (e *fileExtractor) walkBinding(b nixparse.Binding, pathEnv map[string]string) {
	switch nb := b.(type) {
	case *nixparse.AttrBinding:
		for _, seg := range nb.Path {
			if seg.IsDynamic {
				e.walkExpr(seg.Dynamic, pathEnv)
			}
		}
		// Inspect special NixOS/Flake bindings before walking value.
		attrPath := staticAttrPath(nb.Path)
		switch {
		case attrPath == "imports" || attrPath == "modules":
			e.inspectModuleImportsExpr(nb.Value, pathEnv)
		case attrPath == "overlays" || attrPath == "nixpkgs.overlays" || strings.HasSuffix(attrPath, ".overlays"):
			e.inspectOverlaysExpr(nb.Value, attrPath == "nixpkgs.overlays", pathEnv)
		case attrPath == "src" || attrPath == "source" || attrPath == "root" || strings.HasSuffix(attrPath, ".src") || strings.HasSuffix(attrPath, ".source"):
			// Bare directory path in `src = ./dir;` / `source = ./.;` is a build/file source tree, not a Nix import.
			if pe, ok := nixparse.UnwrapParen(nb.Value).(*nixparse.PathExpr); ok {
				if lit, static := pe.StaticPath(); static && !strings.HasSuffix(lit, ".nix") {
					e.consumedPaths[pe] = true
				}
			}
		}
		e.walkExpr(nb.Value, pathEnv)
	case *nixparse.InheritBinding:
		if nb.From != nil {
			e.walkExpr(nb.From, pathEnv)
		}
		for _, seg := range nb.Attrs {
			if seg.IsDynamic {
				e.walkExpr(seg.Dynamic, pathEnv)
			}
		}
	}
}

func (e *fileExtractor) markAppChainVisited(app *nixparse.AppExpr) {
	cur := nixparse.Expr(app)
	for {
		a, ok := nixparse.UnwrapParen(cur).(*nixparse.AppExpr)
		if !ok {
			break
		}
		e.visitedApps[a] = true
		cur = a.Fn
	}
}

func (e *fileExtractor) inspectApp(app *nixparse.AppExpr, pathEnv map[string]string) {
	fn, args := nixparse.FlattenApp(app)
	fnName, ok := nixparse.StaticCallPath(fn)
	if !ok {
		return
	}
	sh := shortName(fnName)

	// 1. `import` / `builtins.import`
	if fnName == "import" || fnName == "builtins.import" {
		if len(args) == 0 {
			return
		}
		targetArg := nixparse.UnwrapParen(args[0])
		isParam := len(args) >= 2

		// Case A: nixpkgs import (`import <nixpkgs>`, `import nixpkgs`, `import inputs.nixpkgs`, `import pkgs.path`)
		if isNixpkgsImportTarget(targetArg) {
			e.node.Metrics.ImportNixpkgsCalls++
			p := e.pos(app.Span)
			e.node.NixpkgsSites = append(e.node.NixpkgsSites, NixpkgsSite{
				File:   e.relPath,
				Line:   p.Line,
				Col:    p.Col,
				Target: exprTargetDisplay(targetArg),
			})
			// If `import nixpkgs { overlays = [ ... ]; }`, overlays binding will be inspected by walkBinding.
			return
		}

		// Case B: static local path (`import ./foo.nix`, `import ./dir`, `import ./helper.nix { ... }`)
		if rawRef, absTarget, resolved := e.resolveExprStaticPath(targetArg, pathEnv); resolved {
			kind := EdgeImport
			if isParam {
				kind = EdgeImportParam
			}
			e.markConsumed(targetArg)
			e.addRawEdge(kind, rawRef, absTarget, isParam, app.Span)
			return
		}

		// Case C: dynamic import (ignore clearly external flake input subpaths like `import "${inputs.foo}/..."`?)
		// Count dynamic imports for non-static expressions that aren't plain external input refs.
		if !isExternalInputRef(targetArg) {
			e.node.Metrics.DynamicImports++
		}
		return
	}

	// 2. `callPackage` / `pkgs.callPackage` / `self.callPackage` / `lib.callPackageWith`
	if sh == "callPackage" && len(args) >= 1 {
		if rawRef, absTarget, resolved := e.resolveExprStaticPath(args[0], pathEnv); resolved {
			e.markConsumed(args[0])
			e.addRawEdge(EdgeCallPackage, rawRef, absTarget, false, app.Span)
		}
		return
	}
	if sh == "callPackageWith" && len(args) >= 2 {
		if rawRef, absTarget, resolved := e.resolveExprStaticPath(args[1], pathEnv); resolved {
			e.markConsumed(args[1])
			e.addRawEdge(EdgeCallPackage, rawRef, absTarget, false, app.Span)
		}
		return
	}

	// 3. `lib.filesystem.packagesFromDirectoryRecursive` / `packagesFromDirectoryRecursive`
	if sh == "packagesFromDirectoryRecursive" && len(args) >= 1 {
		e.node.Metrics.ReadDirCalls++
		e.node.Metrics.IOCalls++
		if as, ok := nixparse.UnwrapParen(args[0]).(*nixparse.AttrSetExpr); ok {
			for _, b := range as.Bindings {
				ab, ok := b.(*nixparse.AttrBinding)
				if !ok || staticAttrPath(ab.Path) != "directory" {
					continue
				}
				if rawRef, dirAbs, resolved := e.resolveExprStaticPath(ab.Value, pathEnv); resolved {
					e.markConsumed(ab.Value)
					e.addDirEdge(rawRef, dirAbs, true, true, app.Span)
				}
			}
		}
		return
	}

	// 4. `lib.filesystem.listFilesRecursive`
	if sh == "listFilesRecursive" && len(args) >= 1 {
		e.node.Metrics.ReadDirCalls++
		e.node.Metrics.IOCalls++
		if rawRef, dirAbs, resolved := e.resolveExprStaticPath(args[0], pathEnv); resolved {
			e.markConsumed(args[0])
			e.addDirEdge(rawRef, dirAbs, true, false, app.Span)
		}
		return
	}

	// 5. Eval-time I/O primitives
	switch sh {
	case "readDir":
		e.node.Metrics.ReadDirCalls++
		e.node.Metrics.IOCalls++
		if len(args) >= 1 {
			if rawRef, dirAbs, resolved := e.resolveExprStaticPath(args[0], pathEnv); resolved {
				e.markConsumed(args[0])
				e.addDirEdge(rawRef, dirAbs, false, false, app.Span)
			}
		}
		return
	case "readFile":
		e.node.Metrics.ReadFileCalls++
		e.node.Metrics.IOCalls++
		return
	case "fromJSON", "fromTOML":
		e.node.Metrics.FromJSONCalls++
		e.node.Metrics.IOCalls++
		return
	case "importJSON", "importTOML":
		e.node.Metrics.FromJSONCalls++
		e.node.Metrics.IOCalls++
		return
	case "pathExists", "readFileType", "hashFile":
		e.node.Metrics.IOCalls++
		return
	}

	// 6. Overlay extension calls: `pkgs.extend`, `prev.extend`, `pkgs.appendOverlays`
	if sh == "appendOverlays" {
		e.node.Metrics.OverlayExtendCalls++
		if len(args) >= 1 {
			e.inspectOverlaysExpr(args[0], false, pathEnv)
		}
		return
	}
	if sh == "extend" && isOverlayExtendReceiver(fnName) {
		e.node.Metrics.OverlayExtendCalls++
		e.node.Metrics.OverlayStackCount++
		if len(args) >= 1 {
			e.extractOverlayTarget(args[0], pathEnv)
		}
		return
	}
	if sh == "composeManyExtensions" || sh == "composeExtensions" {
		e.node.Metrics.OverlayExtendCalls++
		for _, arg := range args {
			e.inspectOverlaysExpr(arg, false, pathEnv)
		}
		return
	}
}

func (e *fileExtractor) inspectModuleImportsExpr(val nixparse.Expr, pathEnv map[string]string) {
	if val == nil {
		return
	}
	// Walk the `imports = ...` RHS to find direct static module paths, eager I/O, and dynamic patterns.
	nixparse.Walk(val, func(n nixparse.Expr) bool {
		switch x := n.(type) {
		case *nixparse.PathExpr:
			// Skip if this path is inside an `import ./foo` or `readDir ./dir` call; let inspectApp handle that,
			// EXCEPT if it's a direct path inside `imports = [ ./foo.nix ]`.
			// We detect direct paths inside list/concat/optionals cleanly below, so return true here.
			_ = x
		case *nixparse.AppExpr:
			if e.visitedApps[x] {
				return true
			}
			fn, args := nixparse.FlattenApp(x)
			if fnName, ok := nixparse.StaticCallPath(fn); ok {
				sh := shortName(fnName)
				switch sh {
				case "readDir", "readFile", "fromJSON", "fromTOML", "importJSON", "importTOML", "listFilesRecursive", "pathExists":
					e.node.Metrics.EagerIOInImports = true
					if sh == "readDir" || sh == "listFilesRecursive" {
						e.node.Metrics.DynamicImports++
					}
				case "import":
					if len(args) >= 1 {
						if rawRef, absTarget, resolved := e.resolveExprStaticPath(args[0], pathEnv); resolved {
							e.markConsumed(args[0])
							kind := EdgeModuleImport
							if len(args) >= 2 {
								kind = EdgeImportParam
							}
							e.addRawEdge(kind, rawRef, absTarget, len(args) >= 2, x.Span)
							e.markAppChainVisited(x)
						}
					}
				}
			}
		}
		return true
	})

	// Extract direct path elements from lists, `++`, `lib.optionals`, `if/then/else`.
	var collectModuleElems func(expr nixparse.Expr)
	collectModuleElems = func(expr nixparse.Expr) {
		if expr == nil {
			return
		}
		u := nixparse.UnwrapParen(expr)
		switch x := u.(type) {
		case *nixparse.ListExpr:
			for _, el := range x.Elems {
				collectModuleElems(el)
			}
		case *nixparse.BinaryExpr:
			if x.Op == nixparse.TokConcat {
				collectModuleElems(x.Left)
				collectModuleElems(x.Right)
			} else if x.Op == nixparse.TokPlus {
				if rawRef, absTarget, resolved := e.resolveExprStaticPath(x, pathEnv); resolved {
					e.markConsumed(x)
					e.addRawEdge(EdgeModuleImport, rawRef, absTarget, false, x.Span)
				}
			}
		case *nixparse.IfExpr:
			collectModuleElems(x.Then)
			collectModuleElems(x.Else)
		case *nixparse.PathExpr:
			if rawRef, absTarget, resolved := e.resolveExprStaticPath(x, pathEnv); resolved {
				e.markConsumed(x)
				e.addRawEdge(EdgeModuleImport, rawRef, absTarget, false, x.Span)
			}
		case *nixparse.Ident:
			if rawRef, absTarget, resolved := e.resolveExprStaticPath(x, pathEnv); resolved {
				e.addRawEdge(EdgeModuleImport, rawRef, absTarget, false, x.Span)
			}
		case *nixparse.AppExpr:
			fn, args := nixparse.FlattenApp(x)
			if fnName, ok := nixparse.StaticCallPath(fn); ok {
				sh := shortName(fnName)
				if (sh == "optionals" || sh == "optional") && len(args) >= 2 {
					collectModuleElems(args[1])
				}
			}
		}
	}
	collectModuleElems(val)
}

func (e *fileExtractor) inspectOverlaysExpr(val nixparse.Expr, isNixpkgsModuleOverlays bool, pathEnv map[string]string) {
	if val == nil {
		return
	}
	if isNixpkgsModuleOverlays {
		e.node.Metrics.OverlayExtendCalls++
	}
	var walkOverlayList func(expr nixparse.Expr)
	walkOverlayList = func(expr nixparse.Expr) {
		if expr == nil {
			return
		}
		u := nixparse.UnwrapParen(expr)
		switch x := u.(type) {
		case *nixparse.ListExpr:
			e.node.Metrics.OverlayStackCount += len(x.Elems)
			for _, el := range x.Elems {
				e.extractOverlayTarget(el, pathEnv)
			}
		case *nixparse.BinaryExpr:
			if x.Op == nixparse.TokConcat {
				walkOverlayList(x.Left)
				walkOverlayList(x.Right)
			}
		case *nixparse.IfExpr:
			walkOverlayList(x.Then)
			walkOverlayList(x.Else)
		default:
			e.extractOverlayTarget(u, pathEnv)
		}
	}
	walkOverlayList(val)
}

func (e *fileExtractor) extractOverlayTarget(expr nixparse.Expr, pathEnv map[string]string) {
	u := nixparse.UnwrapParen(expr)
	if rawRef, absTarget, resolved := e.resolveExprStaticPath(u, pathEnv); resolved {
		e.markConsumed(u)
		e.addRawEdge(EdgeOverlay, rawRef, absTarget, false, u.GetSpan())
		return
	}
	if app, ok := u.(*nixparse.AppExpr); ok {
		fn, args := nixparse.FlattenApp(app)
		if fnName, ok := nixparse.StaticCallPath(fn); ok && (fnName == "import" || fnName == "builtins.import") && len(args) >= 1 {
			if rawRef, absTarget, resolved := e.resolveExprStaticPath(args[0], pathEnv); resolved {
				e.markConsumed(args[0])
				e.markAppChainVisited(app)
				e.addRawEdge(EdgeOverlay, rawRef, absTarget, len(args) >= 2, app.Span)
			}
		}
	}
}

func extractFlakeInputs(f *nixparse.File, rawEdges *[]rawEdge, baseDir string) []FlakeInput {
	as, ok := nixparse.UnwrapParen(f.Root).(*nixparse.AttrSetExpr)
	if !ok {
		return nil
	}
	byName := make(map[string]*FlakeInput)
	ensure := func(name string, sp nixparse.Span) *FlakeInput {
		if fi, ok := byName[name]; ok {
			return fi
		}
		fi := &FlakeInput{
			Name: name,
			Line: f.Lines.LineCol(sp.Start).Line,
		}
		byName[name] = fi
		return fi
	}

	recordURL := func(fi *FlakeInput, val nixparse.Expr, sp nixparse.Span) {
		if s, ok := nixparse.UnwrapParen(val).(*nixparse.StringExpr); ok {
			if lit, static := s.StaticString(); static {
				fi.URL = lit
				// Support local subflake `path:./sub` references as graph edges.
				if strings.HasPrefix(lit, "path:") {
					sub := strings.TrimPrefix(lit, "path:")
					if !filepath.IsAbs(sub) {
						sub = filepath.Clean(filepath.Join(baseDir, sub))
					}
					p := f.Lines.LineCol(sp.Start)
					*rawEdges = append(*rawEdges, rawEdge{
						Kind:      EdgePathRef,
						RawRef:    lit,
						TargetAbs: sub,
						Line:      p.Line,
						Col:       p.Col,
					})
				}
			}
		}
	}

	var inspectInputAttrSet func(name string, sub *nixparse.AttrSetExpr, sp nixparse.Span)
	inspectInputAttrSet = func(name string, sub *nixparse.AttrSetExpr, sp nixparse.Span) {
		fi := ensure(name, sp)
		for _, b := range sub.Bindings {
			ab, ok := b.(*nixparse.AttrBinding)
			if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic {
				continue
			}
			p := staticAttrPath(ab.Path)
			if p == "url" {
				recordURL(fi, ab.Value, ab.Span)
			} else if strings.HasSuffix(p, ".follows") || p == "follows" {
				if s, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.StringExpr); ok {
					if lit, static := s.StaticString(); static {
						fi.Follows = append(fi.Follows, p+"="+lit)
					}
				}
			}
		}
	}

	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic || ab.Path[0].Static != "inputs" {
			continue
		}
		if len(ab.Path) == 1 {
			if inner, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.AttrSetExpr); ok {
				for _, ib := range inner.Bindings {
					iab, ok := ib.(*nixparse.AttrBinding)
					if !ok || len(iab.Path) == 0 || iab.Path[0].IsDynamic {
						continue
					}
					inName := iab.Path[0].Static
					fi := ensure(inName, iab.Span)
					if len(iab.Path) == 1 {
						if subAS, ok := nixparse.UnwrapParen(iab.Value).(*nixparse.AttrSetExpr); ok {
							inspectInputAttrSet(inName, subAS, iab.Span)
						}
					} else {
						rest := staticAttrPath(iab.Path[1:])
						if rest == "url" {
							recordURL(fi, iab.Value, iab.Span)
						} else if strings.HasSuffix(rest, ".follows") || rest == "follows" {
							if s, ok := nixparse.UnwrapParen(iab.Value).(*nixparse.StringExpr); ok {
								if lit, static := s.StaticString(); static {
									fi.Follows = append(fi.Follows, rest+"="+lit)
								}
							}
						}
					}
				}
			}
			continue
		}
		if !ab.Path[1].IsDynamic {
			inName := ab.Path[1].Static
			fi := ensure(inName, ab.Span)
			if len(ab.Path) == 2 {
				if subAS, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.AttrSetExpr); ok {
					inspectInputAttrSet(inName, subAS, ab.Span)
				}
			} else {
				rest := staticAttrPath(ab.Path[2:])
				if rest == "url" {
					recordURL(fi, ab.Value, ab.Span)
				} else if strings.HasSuffix(rest, ".follows") || rest == "follows" {
					if s, ok := nixparse.UnwrapParen(ab.Value).(*nixparse.StringExpr); ok {
						if lit, static := s.StaticString(); static {
							fi.Follows = append(fi.Follows, rest+"="+lit)
						}
					}
				}
			}
		}
	}

	if len(byName) == 0 {
		return nil
	}
	names := make([]string, 0, len(byName))
	for k := range byName {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]FlakeInput, 0, len(names))
	for _, k := range names {
		fi := byName[k]
		sort.Strings(fi.Follows)
		out = append(out, *fi)
	}
	return out
}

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

func inspectSiblingFlakeLock(flakeRel, flakeAbs string) []FlakeLockDup {
	lockPath := filepath.Join(filepath.Dir(flakeAbs), "flake.lock")
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return nil
	}
	var lock flakeLockFile
	if err := json.Unmarshal(data, &lock); err != nil || len(lock.Nodes) == 0 {
		return nil
	}
	rootKey := lock.Root
	if rootKey == "" {
		rootKey = "root"
	}
	rootNode, ok := lock.Nodes[rootKey]
	if !ok {
		return nil
	}
	rawRootNixpkgs, ok := rootNode.Inputs["nixpkgs"]
	if !ok {
		return nil
	}
	rootNixpkgsNode := resolveLockInput(&lock, rawRootNixpkgs)
	if rootNixpkgsNode == "" {
		return nil
	}
	rootNixpkgsRev := ""
	if rn, ok := lock.Nodes[rootNixpkgsNode]; ok && rn.Locked != nil {
		rootNixpkgsRev = rn.Locked.Rev
	}

	directNames := make([]string, 0, len(rootNode.Inputs))
	for k := range rootNode.Inputs {
		directNames = append(directNames, k)
	}
	sort.Strings(directNames)

	var dups []FlakeLockDup
	for _, direct := range directNames {
		if direct == "nixpkgs" {
			continue
		}
		dNodeKey := resolveLockInput(&lock, rootNode.Inputs[direct])
		if dNodeKey == "" {
			continue
		}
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
					dups = append(dups, FlakeLockDup{
						FlakeFile:   flakeRel,
						DirectInput: direct,
						FollowsPath: strings.Join(nextPath, ".inputs."),
						TargetNode:  targetKey,
						RevShort:    revShort,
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
	return dups
}

func classifyNodeAST(relPath string, root nixparse.Expr, m *NodeMetrics) NodeKind {
	if filepath.Base(relPath) == "flake.nix" {
		return NodeFlake
	}

	top := unwrapLetAndParen(root)

	// 1. Overlay: curried 2-argument simple lambda `final: prev: ...` / `self: super: ...`
	if isOverlayLambda(top) {
		return NodeOverlay
	}

	// 2. Check formals & body of top-level lambda (if any).
	var formals map[string]bool
	body := top
	if lam, ok := top.(*nixparse.LambdaExpr); ok {
		if lam.HasFormals {
			formals = make(map[string]bool, len(lam.Formals))
			for _, f := range lam.Formals {
				formals[f.Name] = true
			}
		}
		body = unwrapLetAndParen(lam.Body)
	}

	// 3. NixOS / Home-Manager module signals.
	if hasNixOSModuleSignals(formals, body) {
		return NodeNixOSModule
	}

	// 4. Package builder signals (mkDerivation, buildRustPackage, buildGoModule, etc.)
	if hasPackageBuilderCall(root) {
		return NodePackage
	}

	// 5. Data-loader signals: primary role is reading/parsing JSON/TOML/files/dirs.
	if m.FromJSONCalls > 0 || m.ReadDirCalls > 0 || m.ReadFileCalls > 0 {
		// If it's a pure attrset of functions (lib), classify as lib instead.
		if !isLibAttrSet(relPath, formals, body) {
			return NodeDataLoader
		}
	}

	// 6. Lib signals: path hints or exports mostly functions.
	if isLibAttrSet(relPath, formals, body) {
		return NodeLib
	}

	// 7. Path hints for modules list (e.g. modules/default.nix returning [ ./a.nix ./b.nix ]).
	if le, ok := body.(*nixparse.ListExpr); ok && len(le.Elems) > 0 {
		pathElems := 0
		for _, el := range le.Elems {
			if _, ok := nixparse.UnwrapParen(el).(*nixparse.PathExpr); ok {
				pathElems++
			}
		}
		if pathElems == len(le.Elems) && (strings.Contains(relPath, "modules/") || strings.HasPrefix(relPath, "modules/")) {
			return NodeNixOSModule
		}
	}

	// Path-based fallback hints for overlays.
	lowerRel := strings.ToLower(relPath)
	if strings.Contains(lowerRel, "overlay") {
		if _, ok := top.(*nixparse.LambdaExpr); ok {
			return NodeOverlay
		}
	}

	return NodeOther
}

func refineNodeKinds(g *Graph) {
	for _, rel := range g.NodeOrder {
		n := g.Nodes[rel]
		if n.Kind != NodeOther {
			continue
		}
		hasOverlayIn := false
		hasCallPkgIn := false
		hasModuleIn := false
		for _, e := range g.InEdges[rel] {
			switch e.Kind {
			case EdgeOverlay:
				hasOverlayIn = true
			case EdgeCallPackage:
				hasCallPkgIn = true
			case EdgeModuleImport:
				hasModuleIn = true
			}
		}
		switch {
		case hasOverlayIn:
			n.Kind = NodeOverlay
		case hasCallPkgIn:
			n.Kind = NodePackage
		case hasModuleIn:
			n.Kind = NodeNixOSModule
		}
	}
}

func unwrapLetAndParen(e nixparse.Expr) nixparse.Expr {
	for {
		e = nixparse.UnwrapParen(e)
		switch x := e.(type) {
		case *nixparse.LetExpr:
			if x.Body != nil {
				e = x.Body
				continue
			}
		case *nixparse.WithExpr:
			if x.Body != nil {
				e = x.Body
				continue
			}
		}
		return e
	}
}

func isOverlayLambda(e nixparse.Expr) bool {
	lam1, ok := e.(*nixparse.LambdaExpr)
	if !ok || lam1.HasFormals || lam1.Param == "" {
		return false
	}
	lam2, ok := unwrapLetAndParen(lam1.Body).(*nixparse.LambdaExpr)
	if !ok || lam2.HasFormals || lam2.Param == "" {
		return false
	}
	p1 := strings.ToLower(strings.TrimLeft(lam1.Param, "_"))
	p2 := strings.ToLower(strings.TrimLeft(lam2.Param, "_"))
	switch {
	case (p1 == "final" || p1 == "self") && (p2 == "prev" || p2 == "super"):
		return true
	case p1 == "" && (p2 == "prev" || p2 == "super"):
		return true
	case (p1 == "final" || p1 == "self") && p2 == "":
		return true
	}
	return false
}

var nixosTopLevelAttrs = map[string]bool{
	"imports":         true,
	"options":         true,
	"config":          true,
	"services":        true,
	"programs":        true,
	"networking":      true,
	"boot":            true,
	"systemd":         true,
	"home":            true,
	"environment":     true,
	"users":           true,
	"security":        true,
	"hardware":        true,
	"nixpkgs":         true,
	"nix":             true,
	"system":          true,
	"virtualisation":  true,
	"xdg":             true,
	"fileSystems":     true,
	"swapDevices":     true,
	"time":            true,
	"i18n":            true,
	"console":         true,
	"fonts":           true,
	"age":             true,
	"sops":            true,
	"home-manager":    true,
	"powerManagement": true,
	"documentation":   true,
	"assertions":      true,
	"warnings":        true,
}

func hasNixOSModuleSignals(formals map[string]bool, body nixparse.Expr) bool {
	if formals != nil {
		if formals["config"] || formals["options"] || formals["modulesPath"] || formals["osConfig"] {
			return true
		}
	}
	as, ok := body.(*nixparse.AttrSetExpr)
	if !ok {
		return false
	}
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok || len(ab.Path) == 0 || ab.Path[0].IsDynamic {
			continue
		}
		first := ab.Path[0].Static
		if nixosTopLevelAttrs[first] {
			return true
		}
	}
	return false
}

var packageBuilderFuncs = map[string]bool{
	"mkDerivation":           true,
	"buildRustPackage":       true,
	"buildGoModule":          true,
	"buildGoPackage":         true,
	"buildPythonPackage":     true,
	"buildPythonApplication": true,
	"buildNpmPackage":        true,
	"buildDotnetModule":      true,
	"buildFHSEnv":            true,
	"buildEnv":               true,
	"writeShellApplication":  true,
	"writeShellScriptBin":    true,
	"writeShellScript":       true,
	"writeScriptBin":         true,
	"writeTextFile":          true,
	"runCommand":             true,
	"runCommandLocal":        true,
	"symlinkJoin":            true,
	"makeWrapper":            true,
	"mkShell":                true,
	"mkShellNoCC":            true,
	"overrideAttrs":          true,
}

func hasPackageBuilderCall(root nixparse.Expr) bool {
	found := false
	nixparse.Walk(root, func(n nixparse.Expr) bool {
		if found {
			return false
		}
		app, ok := n.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, _ := nixparse.FlattenApp(app)
		if fnName, ok := nixparse.StaticCallPath(fn); ok {
			if packageBuilderFuncs[shortName(fnName)] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func isLibAttrSet(relPath string, formals map[string]bool, body nixparse.Expr) bool {
	base := strings.ToLower(filepath.Base(relPath))
	if strings.HasPrefix(relPath, "lib/") || strings.Contains(relPath, "/lib/") ||
		base == "lib.nix" || base == "helpers.nix" || base == "utils.nix" {
		return true
	}
	if _, ok := body.(*nixparse.LambdaExpr); ok {
		return true
	}
	as, ok := body.(*nixparse.AttrSetExpr)
	if !ok || len(as.Bindings) == 0 {
		return false
	}
	fnCount := 0
	total := 0
	for _, b := range as.Bindings {
		ab, ok := b.(*nixparse.AttrBinding)
		if !ok {
			continue
		}
		total++
		if _, ok := unwrapLetAndParen(ab.Value).(*nixparse.LambdaExpr); ok {
			fnCount++
		}
	}
	if total > 0 && fnCount*2 >= total && fnCount >= 1 {
		return true
	}
	if formals != nil && formals["lib"] && len(formals) == 1 && total > 0 {
		return true
	}
	return false
}

func computeNodeWeight(n *Node) {
	m := &n.Metrics
	score := 0
	var reasons []string

	if m.ImportNixpkgsCalls > 0 {
		score += m.ImportNixpkgsCalls * 50
		reasons = append(reasons, fmt.Sprintf("import nixpkgs (%dx)", m.ImportNixpkgsCalls))
	}
	if m.EagerIOInImports {
		score += 40
		reasons = append(reasons, "eager I/O in imports")
	}
	if m.FromJSONCalls > 0 {
		score += m.FromJSONCalls * 25
		reasons = append(reasons, fmt.Sprintf("fromJSON/TOML (%dx)", m.FromJSONCalls))
	}
	if m.ReadDirCalls > 0 {
		score += m.ReadDirCalls * 20
		reasons = append(reasons, fmt.Sprintf("readDir/dir-scan (%dx)", m.ReadDirCalls))
	}
	if m.OverlayExtendCalls > 0 {
		score += m.OverlayExtendCalls * 20
		reasons = append(reasons, fmt.Sprintf("overlay extend/append (%dx)", m.OverlayExtendCalls))
	}
	if m.DynamicImports > 0 {
		score += m.DynamicImports * 15
		reasons = append(reasons, fmt.Sprintf("dynamic imports (%dx)", m.DynamicImports))
	}
	if m.ReadFileCalls > 0 {
		score += m.ReadFileCalls * 8
		reasons = append(reasons, fmt.Sprintf("readFile (%dx)", m.ReadFileCalls))
	}
	// Baseline AST complexity bonus (only flags as heavy reason if genuinely huge).
	score += m.ASTNodes / 100
	if m.ASTNodes >= 1000 {
		reasons = append(reasons, fmt.Sprintf("large AST (%d nodes)", m.ASTNodes))
	}

	m.WeightScore = score
	m.HeavyReasons = reasons
}

func staticAttrPath(segs []nixparse.AttrSegment) string {
	if len(segs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(segs))
	for _, s := range segs {
		if s.IsDynamic {
			return ""
		}
		parts = append(parts, s.Static)
	}
	return strings.Join(parts, ".")
}

func shortName(dotted string) string {
	if i := strings.LastIndexByte(dotted, '.'); i >= 0 {
		return dotted[i+1:]
	}
	return dotted
}

func isNixpkgsImportTarget(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if sp, ok := u.(*nixparse.SearchPath); ok {
		return sp.Raw == "<nixpkgs>"
	}
	if p, ok := nixparse.StaticCallPath(u); ok {
		if p == "nixpkgs" || p == "pkgs.path" || p == "inputs.nixpkgs" || p == "sources.nixpkgs" ||
			strings.HasSuffix(p, ".nixpkgs") || strings.HasSuffix(p, ".pkgs.path") {
			return true
		}
	}
	return false
}

func exprTargetDisplay(e nixparse.Expr) string {
	u := nixparse.UnwrapParen(e)
	if sp, ok := u.(*nixparse.SearchPath); ok {
		return sp.Raw
	}
	if p, ok := nixparse.StaticCallPath(u); ok {
		return p
	}
	return "<expr>"
}

func isExternalInputRef(e nixparse.Expr) bool {
	u := nixparse.UnwrapParen(e)
	if _, ok := u.(*nixparse.SearchPath); ok {
		return true
	}
	if p, ok := nixparse.StaticCallPath(u); ok {
		if strings.HasPrefix(p, "inputs.") || strings.HasPrefix(p, "sources.") ||
			strings.HasPrefix(p, "self.inputs.") || strings.HasPrefix(p, "pkgs.") {
			return true
		}
	}
	if se, ok := u.(*nixparse.StringExpr); ok {
		// e.g. "${modulesPath}/..." or "${inputs.foo}/..."
		for _, part := range se.Parts {
			if part.IsExpr {
				if p, ok := nixparse.StaticCallPath(part.Expr); ok {
					if p == "modulesPath" || strings.HasPrefix(p, "inputs.") {
						return true
					}
				}
			}
		}
	}
	return false
}

func isOverlayExtendReceiver(fnName string) bool {
	// Match pkgs.extend, prev.extend, final.extend, self.extend, super.extend, nixpkgs.*.extend, etc.
	if fnName == "extend" {
		return false
	}
	dot := strings.LastIndexByte(fnName, '.')
	if dot < 0 {
		return false
	}
	recv := strings.ToLower(fnName[:dot])
	return strings.Contains(recv, "pkgs") || recv == "prev" || recv == "final" ||
		recv == "self" || recv == "super" || strings.HasSuffix(recv, ".prev") ||
		strings.HasSuffix(recv, ".final") || strings.HasSuffix(recv, ".pkgs")
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+2)
	for k, v := range m {
		out[k] = v
	}
	return out
}
