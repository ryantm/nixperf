package absint

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// KnownLibSummaries seeds empirically and statically proven superlinear nixpkgs/lib
// functions so callers invoking them inside loops receive inter-procedural cost
// propagation even when nixpkgs/lib itself is not part of the scanned target paths.
var KnownLibSummaries = map[string]FunctionSummary{
	"lib.unique": {
		Name:           "unique",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          1,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:unique"},
	},
	"lib.lists.unique": {
		Name:           "unique",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          1,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:unique"},
	},
	"lib.allUnique": {
		Name:           "allUnique",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          1,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:allUnique"},
	},
	"lib.lists.allUnique": {
		Name:           "allUnique",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          1,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:allUnique"},
	},
	"lib.intersectLists": {
		Name:           "intersectLists",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:intersectLists"},
	},
	"lib.lists.intersectLists": {
		Name:           "intersectLists",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:intersectLists"},
	},
	"lib.subtractLists": {
		Name:           "subtractLists",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:subtractLists"},
	},
	"lib.lists.subtractLists": {
		Name:           "subtractLists",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:subtractLists"},
	},
	"lib.mutuallyExclusive": {
		Name:           "mutuallyExclusive",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:mutuallyExclusive"},
	},
	"lib.lists.mutuallyExclusive": {
		Name:           "mutuallyExclusive",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:mutuallyExclusive"},
	},
	"lib.toposort": {
		Name:           "toposort",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:toposort"},
	},
	"lib.lists.toposort": {
		Name:           "toposort",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:toposort"},
	},
	"lib.listDfs": {
		Name:           "listDfs",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          3,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:listDfs"},
	},
	"lib.lists.listDfs": {
		Name:           "listDfs",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          3,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:listDfs"},
	},
	"lib.levenshtein": {
		Name:           "levenshtein",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:levenshtein"},
	},
	"lib.strings.levenshtein": {
		Name:           "levenshtein",
		File:           "nixpkgs/lib",
		BigO:           "O(N^2)",
		Polynomial:     PolyN2(1).String(),
		Cost:           PolyN2(1),
		Arity:          2,
		ParamSensitive: true,
		CallChain:      []string{"nixpkgs/lib:levenshtein"},
	},
}

// FileExport represents either an exported function summary or a nested attrset of exports.
type FileExport struct {
	Summary  *FunctionSummary
	Children map[string]*FileExport
}

// FileSummary holds the exported function summaries for an analyzed Nix file.
type FileSummary struct {
	File        string
	DisplayPath string
	IsFactory   bool
	RootFunc    *FunctionSummary
	Exports     map[string]*FileExport
}

// resolveKnownLibSummary resolves dotted paths like `lib.unique`, `lib.lists.unique`,
// `pkgs.lib.unique`, or `l.unique` to a seeded FunctionSummary.
func resolveKnownLibSummary(path string) (*FunctionSummary, bool) {
	if s, ok := KnownLibSummaries[path]; ok {
		cp := s
		return &cp, true
	}
	// Strip leading `pkgs.` or `<x>.` before `lib.` or map `l.<fn>` -> `lib.<fn>`.
	if strings.HasPrefix(path, "pkgs.lib.") {
		if s, ok := KnownLibSummaries[path[len("pkgs."):]]; ok {
			cp := s
			return &cp, true
		}
	}
	if strings.HasPrefix(path, "l.") {
		if s, ok := KnownLibSummaries["lib."+path[len("l."):]]; ok {
			cp := s
			return &cp, true
		}
	}
	if idx := strings.Index(path, ".lib."); idx >= 0 {
		if s, ok := KnownLibSummaries[path[idx+1:]]; ok {
			cp := s
			return &cp, true
		}
	}
	return nil, false
}

func lookupKnownLibByShortName(name string) (*FunctionSummary, bool) {
	if s, ok := KnownLibSummaries["lib."+name]; ok {
		cp := s
		return &cp, true
	}
	return nil, false
}

func makeSummaryClosure(sum *FunctionSummary) AbsVal {
	if sum == nil {
		return AbsUnknown()
	}
	return AbsVal{
		Kind:     KindClosure,
		SelfName: sum.Name,
		Summary:  sum,
	}
}

func fileSummaryToAbsVal(fs *FileSummary, unwrapFactory bool) AbsVal {
	if fs == nil {
		return AbsUnknown()
	}
	if fs.IsFactory && !unwrapFactory {
		return AbsVal{
			Kind:          KindClosure,
			ModuleFactory: fs,
		}
	}
	if len(fs.Exports) > 0 {
		return exportMapToAbsVal(fs.Exports, 0)
	}
	if fs.RootFunc != nil {
		return makeSummaryClosure(fs.RootFunc)
	}
	return AbsUnknown()
}

func exportMapToAbsVal(exports map[string]*FileExport, depth int) AbsVal {
	if depth > 4 || len(exports) == 0 {
		return AbsAttrSet(PolyConst(0), nil)
	}
	keys := make(map[string]AbsVal, len(exports))
	for k, ex := range exports {
		if ex == nil {
			continue
		}
		if ex.Summary != nil {
			keys[k] = makeSummaryClosure(ex.Summary)
		} else if len(ex.Children) > 0 {
			keys[k] = exportMapToAbsVal(ex.Children, depth+1)
		}
	}
	return AbsAttrSet(PolyConst(int64(len(keys))), keys)
}

func normalizeFileKey(p string) string {
	if p == "" || p == "<expr>" {
		return p
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}

func computeCommonBaseDir(normPaths []string) string {
	if len(normPaths) == 0 {
		return ""
	}
	dir := filepath.Dir(normPaths[0])
	for _, p := range normPaths[1:] {
		pdir := filepath.Dir(p)
		for dir != "" && dir != string(filepath.Separator) && dir != "." {
			if pdir == dir || strings.HasPrefix(pdir, dir+string(filepath.Separator)) {
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return dir
}

func displayPathFor(normPath, baseDir string) string {
	if normPath == "" || normPath == "<expr>" {
		return "<expr>"
	}
	if baseDir != "" {
		if rel, err := filepath.Rel(baseDir, normPath); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Base(normPath)
}

func formatCallSite(fileLabel, fnName string) string {
	if fileLabel == "" {
		fileLabel = "<expr>"
	}
	if fnName == "" {
		fnName = "<top-level>"
	}
	return fileLabel + ":" + fnName
}

// extractStaticRelPath returns a relative path string if e is a static path expression
// (e.g. `./foo.nix`, `../dir`, `./dir + "/foo.nix"`, or `"${./dir}/foo.nix"`).
func extractStaticRelPath(e nixparse.Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	u := nixparse.UnwrapParen(e)
	switch n := u.(type) {
	case *nixparse.PathExpr:
		p, ok := n.StaticPath()
		if ok && p != "" {
			return p, true
		}
	case *nixparse.BinaryExpr:
		if n.Op == nixparse.TokPlus {
			if lp, ok := extractStaticRelPath(n.Left); ok {
				if rs, ok := nixparse.StaticString(n.Right); ok {
					return lp + rs, true
				}
			}
		}
	case *nixparse.StringExpr:
		if len(n.Parts) >= 1 && n.Parts[0].IsExpr {
			if lp, ok := extractStaticRelPath(n.Parts[0].Expr); ok {
				var sb strings.Builder
				sb.WriteString(lp)
				allStatic := true
				for _, part := range n.Parts[1:] {
					if part.IsExpr {
						allStatic = false
						break
					}
					sb.WriteString(part.Text)
				}
				if allStatic {
					return sb.String(), true
				}
			}
		}
	}
	return "", false
}

// resolveImportTarget resolves a relative import path from srcNormFile against knownFiles
// (or optionally the filesystem if allowDisk is true).
func resolveImportTarget(srcNormFile, relPath string, knownFiles map[string]bool, allowDisk bool) (string, bool) {
	if srcNormFile == "" || srcNormFile == "<expr>" || relPath == "" {
		return "", false
	}
	var cand string
	if filepath.IsAbs(relPath) {
		cand = filepath.Clean(relPath)
	} else {
		cand = filepath.Clean(filepath.Join(filepath.Dir(srcNormFile), relPath))
	}

	candidates := []string{
		cand,
		filepath.Join(cand, "default.nix"),
	}
	if !strings.HasSuffix(cand, ".nix") {
		candidates = append(candidates, cand+".nix")
	}

	for _, c := range candidates {
		if knownFiles[c] {
			return c, true
		}
	}
	if !allowDisk {
		return "", false
	}
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err == nil && !info.IsDir() && filepath.Ext(c) == ".nix" {
			return c, true
		}
	}
	return "", false
}

// extractFileImportPaths walks a parsed file AST and returns all statically resolvable
// relative import / callPackage target path strings (raw relative paths).
func extractFileImportPaths(f *nixparse.File) []string {
	if f == nil || f.Root == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	addPath := func(e nixparse.Expr) {
		if rel, ok := extractStaticRelPath(e); ok && !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}

	nixparse.Walk(f.Root, func(cur nixparse.Expr) bool {
		app, ok := cur.(*nixparse.AppExpr)
		if !ok {
			return true
		}
		fn, args := nixparse.FlattenApp(app)
		cp, ok := nixparse.StaticCallPath(fn)
		if !ok {
			return true
		}
		switch {
		case (cp == "import" || cp == "builtins.import") && len(args) >= 1:
			addPath(args[0])
		case (cp == "callPackage" || strings.HasSuffix(cp, ".callPackage")) && len(args) >= 1:
			addPath(args[0])
		case (cp == "callPackageWith" || strings.HasSuffix(cp, ".callPackageWith")) && len(args) >= 2:
			addPath(args[1])
		}
		return true
	})
	sort.Strings(out)
	return out
}

// tarjanSCC computes strongly connected components of a directed graph adj (0..n-1)
// in reverse topological order (callees before callers) deterministically.
func tarjanSCC(adj [][]int) [][]int {
	n := len(adj)
	index := 0
	indices := make([]int, n)
	lowlink := make([]int, n)
	onStack := make([]bool, n)
	for i := range indices {
		indices[i] = -1
	}
	var stack []int
	var sccs [][]int

	// Iterative Tarjan to avoid Go stack overflow on huge dependency chains.
	type frame struct {
		v    int
		next int
	}
	for start := 0; start < n; start++ {
		if indices[start] != -1 {
			continue
		}
		indices[start] = index
		lowlink[start] = index
		index++
		stack = append(stack, start)
		onStack[start] = true
		callStack := []frame{{v: start, next: 0}}

		for len(callStack) > 0 {
			top := &callStack[len(callStack)-1]
			v := top.v
			if top.next < len(adj[v]) {
				w := adj[v][top.next]
				top.next++
				if indices[w] == -1 {
					indices[w] = index
					lowlink[w] = index
					index++
					stack = append(stack, w)
					onStack[w] = true
					callStack = append(callStack, frame{v: w, next: 0})
				} else if onStack[w] && indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
				continue
			}

			// Finished exploring v's outgoing edges.
			if lowlink[v] == indices[v] {
				var comp []int
				for {
					w := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					onStack[w] = false
					comp = append(comp, w)
					if w == v {
						break
					}
				}
				sort.Ints(comp)
				sccs = append(sccs, comp)
			}
			callStack = callStack[:len(callStack)-1]
			if len(callStack) > 0 {
				parent := callStack[len(callStack)-1].v
				if lowlink[v] < lowlink[parent] {
					lowlink[parent] = lowlink[v]
				}
			}
		}
	}
	return sccs
}

type parsedUnit struct {
	origPath string
	normPath string
	parsed   *nixparse.File
	bytes    int64
	readErr  bool
	inScope  bool // true for user-requested target files; false for on-demand dependency-only files
	rawImps  []string
}

// AnalyzeRepo discovers all .nix files under paths (honoring excludes) and performs
// whole-repository inter-procedural cross-file symbolic cost propagation and NixOS
// module static analysis in dependency-respecting bottom-up wavefront order.
func AnalyzeRepo(paths []string, excludes []string) (*Report, error) {
	start := time.Now()
	files, err := collectNixFiles(paths, excludes)
	if err != nil {
		return nil, err
	}

	if len(files) == 0 {
		return &Report{
			FilesScanned: 0,
			Duration:     time.Since(start),
			Files:        []FileCostReport{},
			Findings:     []Finding{},
		}, nil
	}

	// Step 1: Read and parse all target files in parallel.
	units := make([]parsedUnit, len(files))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(files) {
		workers = len(files)
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan int, len(files))
	for i := range files {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				p := files[idx]
				norm := normalizeFileKey(p)
				src, readErr := os.ReadFile(p)
				if readErr != nil {
					units[idx] = parsedUnit{
						origPath: p,
						normPath: norm,
						readErr:  true,
						inScope:  true,
					}
					continue
				}
				parsed := nixparse.ParseBytes(p, src)
				units[idx] = parsedUnit{
					origPath: p,
					normPath: norm,
					parsed:   parsed,
					bytes:    int64(len(src)),
					inScope:  true,
					rawImps:  extractFileImportPaths(parsed),
				}
			}
		}()
	}
	wg.Wait()

	// Build map of known normalized paths and optionally load immediate relative
	// dependencies outside the explicit file list (e.g., AnalyzeRepo([]string{"b.nix"}, nil))
	// while respecting excludes and capping extra loads.
	knownFiles := make(map[string]bool, len(units))
	normToIdx := make(map[string]int, len(units))
	for i := range units {
		knownFiles[units[i].normPath] = true
		normToIdx[units[i].normPath] = i
	}

	const maxOnDemandDeps = 64
	extraLoaded := 0
	queue := make([]int, 0, len(units))
	for i := range units {
		queue = append(queue, i)
	}
	for qi := 0; qi < len(queue) && extraLoaded < maxOnDemandDeps; qi++ {
		u := units[queue[qi]]
		if u.readErr || len(u.rawImps) == 0 {
			continue
		}
		for _, rel := range u.rawImps {
			if _, ok := resolveImportTarget(u.normPath, rel, knownFiles, false); ok {
				continue
			}
			target, ok := resolveImportTarget(u.normPath, rel, knownFiles, true)
			if !ok || knownFiles[target] {
				continue
			}
			if isPathExcluded(target, excludes) {
				continue
			}
			src, err := os.ReadFile(target)
			if err != nil {
				continue
			}
			parsed := nixparse.ParseBytes(target, src)
			idx := len(units)
			units = append(units, parsedUnit{
				origPath: target,
				normPath: target,
				parsed:   parsed,
				bytes:    int64(len(src)),
				inScope:  false,
				rawImps:  extractFileImportPaths(parsed),
			})
			knownFiles[target] = true
			normToIdx[target] = idx
			queue = append(queue, idx)
			extraLoaded++
			if extraLoaded >= maxOnDemandDeps {
				break
			}
		}
	}

	// Step 2: Build directed import dependency graph (caller -> callee).
	n := len(units)
	adj := make([][]int, n)
	hasSelfLoop := make([]bool, n)
	allNormPaths := make([]string, n)
	for i := range units {
		allNormPaths[i] = units[i].normPath
	}
	baseDir := computeCommonBaseDir(allNormPaths)

	for i := range units {
		if units[i].readErr || len(units[i].rawImps) == 0 {
			continue
		}
		edgeSeen := make(map[int]bool)
		for _, rel := range units[i].rawImps {
			target, ok := resolveImportTarget(units[i].normPath, rel, knownFiles, false)
			if !ok {
				continue
			}
			j, ok := normToIdx[target]
			if !ok {
				continue
			}
			if j == i {
				hasSelfLoop[i] = true
				continue
			}
			if !edgeSeen[j] {
				edgeSeen[j] = true
				adj[i] = append(adj[i], j)
			}
		}
		sort.Ints(adj[i])
	}

	// Step 3: Compute SCCs in bottom-up topological order and group into wavefront levels.
	sccs := tarjanSCC(adj)
	nodeToSCC := make([]int, n)
	for sIdx, comp := range sccs {
		for _, v := range comp {
			nodeToSCC[v] = sIdx
		}
	}

	sccLevel := make([]int, len(sccs))
	maxLevel := 0
	for sIdx, comp := range sccs {
		lvl := 0
		for _, v := range comp {
			for _, dep := range adj[v] {
				depSCC := nodeToSCC[dep]
				if depSCC != sIdx && sccLevel[depSCC]+1 > lvl {
					lvl = sccLevel[depSCC] + 1
				}
			}
		}
		sccLevel[sIdx] = lvl
		if lvl > maxLevel {
			maxLevel = lvl
		}
	}

	levelSCCs := make([][]int, maxLevel+1)
	for sIdx, lvl := range sccLevel {
		levelSCCs[lvl] = append(levelSCCs[lvl], sIdx)
	}

	// Step 4: Evaluate wavefront-by-wavefront bottom-up (parallel within each wavefront).
	summaries := make(map[string]*FileSummary, n)
	reports := make([]FileCostReport, n)

	for lvl := 0; lvl <= maxLevel; lvl++ {
		comps := levelSCCs[lvl]
		if len(comps) == 0 {
			continue
		}

		// Snapshot read-only summaries from strictly lower levels.
		levelSnap := make(map[string]*FileSummary, len(summaries))
		for k, v := range summaries {
			levelSnap[k] = v
		}

		type sccOut struct {
			idx     int
			report  FileCostReport
			summary *FileSummary
		}
		outCh := make(chan []sccOut, len(comps))

		lvlWorkers := runtime.GOMAXPROCS(0)
		if lvlWorkers > len(comps) {
			lvlWorkers = len(comps)
		}
		if lvlWorkers < 1 {
			lvlWorkers = 1
		}
		sccJobs := make(chan int, len(comps))
		for _, sIdx := range comps {
			sccJobs <- sIdx
		}
		close(sccJobs)

		var lwg sync.WaitGroup
		lwg.Add(lvlWorkers)
		for w := 0; w < lvlWorkers; w++ {
			go func() {
				defer lwg.Done()
				for sIdx := range sccJobs {
					comp := sccs[sIdx]
					isCyclic := len(comp) > 1 || (len(comp) == 1 && hasSelfLoop[comp[0]])
					var batch []sccOut

					if !isCyclic {
						idx := comp[0]
						rep, sum := analyzeUnitWithSummaries(&units[idx], levelSnap, baseDir)
						batch = append(batch, sccOut{idx: idx, report: rep, summary: sum})
					} else {
						// Cycle-safe bounded 2-pass analysis for cyclic SCCs.
						pass1Sums := make(map[string]*FileSummary, len(comp))
						for _, idx := range comp {
							_, sum := analyzeUnitWithSummaries(&units[idx], levelSnap, baseDir)
							if sum != nil {
								pass1Sums[units[idx].normPath] = sum
							}
						}
						// Pass 2: each member sees lower-level summaries + pass-1 peer summaries (excluding self).
						for _, idx := range comp {
							peerSnap := make(map[string]*FileSummary, len(levelSnap)+len(pass1Sums))
							for k, v := range levelSnap {
								peerSnap[k] = v
							}
							for k, v := range pass1Sums {
								if k != units[idx].normPath {
									peerSnap[k] = v
								}
							}
							rep, sum := analyzeUnitWithSummaries(&units[idx], peerSnap, baseDir)
							batch = append(batch, sccOut{idx: idx, report: rep, summary: sum})
						}
					}
					outCh <- batch
				}
			}()
		}
		lwg.Wait()
		close(outCh)

		for batch := range outCh {
			for _, item := range batch {
				reports[item.idx] = item.report
				if item.summary != nil {
					summaries[units[item.idx].normPath] = item.summary
				}
			}
		}
	}

	// Step 5: Assemble final Report for in-scope user-requested files.
	rep := &Report{
		FilesScanned: len(files),
		Duration:     time.Since(start),
		Files:        make([]FileCostReport, 0, len(files)),
		Findings:     []Finding{},
	}
	for i := 0; i < len(files); i++ {
		rep.BytesScanned += units[i].bytes
		rep.ParseErrors += reports[i].ParseErrors
		rep.Files = append(rep.Files, reports[i])
		rep.Findings = append(rep.Findings, reports[i].Findings...)
	}

	sort.Slice(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.FunctionName < b.FunctionName
	})

	return rep, nil
}

func analyzeUnitWithSummaries(u *parsedUnit, repoSums map[string]*FileSummary, baseDir string) (FileCostReport, *FileSummary) {
	if u.readErr || u.parsed == nil {
		return FileCostReport{
			File:        u.origPath,
			ParseErrors: 1,
			BigO:        "O(1)",
			Polynomial:  "0",
			Findings:    []Finding{},
		}, nil
	}
	disp := displayPathFor(u.normPath, baseDir)
	fr, sum := analyzeFileInternal(u.parsed, repoSums, u.normPath, disp)
	return *fr, sum
}

func isPathExcluded(fullPath string, extraExcludes []string) bool {
	parts := strings.Split(filepath.Clean(fullPath), string(filepath.Separator))
	for _, part := range parts {
		if defaultExcludeDirs[part] || strings.HasPrefix(part, "result-") {
			return true
		}
	}
	base := filepath.Base(fullPath)
	for _, ex := range extraExcludes {
		if ex == "" {
			continue
		}
		if ok, _ := filepath.Match(ex, base); ok {
			return true
		}
		if strings.Contains(fullPath, ex) {
			return true
		}
	}
	return false
}
