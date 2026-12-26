package graph

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// BlameChain traces the shortest static dependency path from a repo entrypoint to a heavy node.
type BlameChain struct {
	Entrypoint   string     `json:"entrypoint"`
	Target       string     `json:"target"`
	TargetKind   NodeKind   `json:"target_kind"`
	Chain        []string   `json:"chain"`
	EdgeKinds    []EdgeKind `json:"edge_kinds"`
	Hops         int        `json:"hops"`
	WeightScore  int        `json:"weight_score"`
	HeavyReasons []string   `json:"heavy_reasons"`
}

// DiamondImport identifies a node invoked via parameterized `import ./x { ... }` from multiple
// callers or multiple call sites (Nix only memoizes `import`, not re-applying the function).
type DiamondImport struct {
	Target         string     `json:"target"`
	TargetKind     NodeKind   `json:"target_kind"`
	Callers        []string   `json:"callers"`
	TotalCalls     int        `json:"total_calls"`
	IsDiamond      bool       `json:"is_diamond"`
	ReachablePaths [][]string `json:"reachable_paths,omitempty"`
	Reason         string     `json:"reason"`
}

// NixpkgsFixpointReport summarizes direct `import nixpkgs` instantiations and flake.lock duplicates.
type NixpkgsFixpointReport struct {
	TotalSites     int            `json:"total_sites"`
	DistinctFiles  int            `json:"distinct_files"`
	HasDuplicate   bool           `json:"has_duplicate"`
	Sites          []NixpkgsSite  `json:"sites"`
	LockDuplicates []FlakeLockDup `json:"lock_duplicates"`
}

// ImportCycle represents a circular static import dependency among repository files.
type ImportCycle struct {
	Nodes   []string `json:"nodes"` // Closed walk [a, b, ..., a]
	Length  int      `json:"length"`
	SCCSize int      `json:"scc_size"`
}

// OverlayChain describes a chain of overlay compositions / extensions in the repository.
type OverlayChain struct {
	Nodes           []string `json:"nodes"`
	FileChainDepth  int      `json:"file_chain_depth"`
	StackedOverlays int      `json:"stacked_overlays"`
	ExtendSites     int      `json:"extend_sites"`
	Depth           int      `json:"depth"`
}

// RefactorAction is a concrete, prioritized recommendation derived from graph analyses.
type RefactorAction struct {
	Priority string   `json:"priority"` // high, medium, low
	Category string   `json:"category"` // nixpkgs, cycle, diamond, eager-io, overlay, io, orphan
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Files    []string `json:"files,omitempty"`
}

// SummaryStats provides high-level counts for a repository graph.
type SummaryStats struct {
	TotalFiles      int              `json:"total_files"`
	TotalEdges      int              `json:"total_edges"`
	TotalBytes      int64            `json:"total_bytes"`
	TotalASTNodes   int              `json:"total_ast_nodes"`
	ParseErrors     int              `json:"parse_errors"`
	HeavyNodes      int              `json:"heavy_nodes"`
	ReachableFiles  int              `json:"reachable_files"`
	OrphanFiles     int              `json:"orphan_files"`
	KindCounts      map[NodeKind]int `json:"kind_counts"`
	EdgeKindCounts  map[EdgeKind]int `json:"edge_kind_counts"`
}

// Report holds the complete whole-program graph and all analysis results.
type Report struct {
	RootDir             string                `json:"root_dir"`
	DurationMs          float64               `json:"duration_ms"`
	Summary             SummaryStats          `json:"summary"`
	HasClearEntrypoints bool                  `json:"has_clear_entrypoints"`
	Entrypoints         []string              `json:"entrypoints"`
	Nodes               []*Node               `json:"nodes"`
	Edges               []Edge                `json:"edges"`
	BlameChains         []BlameChain          `json:"blame_chains"`
	Diamonds            []DiamondImport       `json:"diamonds"`
	NixpkgsFixpoints    NixpkgsFixpointReport `json:"nixpkgs_fixpoints"`
	Cycles              []ImportCycle         `json:"cycles"`
	MaxOverlayDepth     int                   `json:"max_overlay_depth"`
	OverlayChains       []OverlayChain        `json:"overlay_chains"`
	Orphans             []string              `json:"orphans"`
	Actions             []RefactorAction      `json:"actions"`
	Graph               *Graph                `json:"-"`
}

// AnalyzeDir builds the dependency graph for rootDir and runs all whole-program analyses.
func AnalyzeDir(rootDir string, opts BuildOptions) (*Report, error) {
	g, err := Build(rootDir, opts)
	if err != nil {
		return nil, err
	}
	return Analyze(g), nil
}

// Analyze runs all whole-program dependency graph analyses on g.
func Analyze(g *Graph) *Report {
	if g == nil {
		return &Report{
			Summary: SummaryStats{
				KindCounts:     map[NodeKind]int{},
				EdgeKindCounts: map[EdgeKind]int{},
			},
			Entrypoints:   []string{},
			Nodes:         []*Node{},
			Edges:         []Edge{},
			BlameChains:   []BlameChain{},
			Diamonds:      []DiamondImport{},
			Cycles:        []ImportCycle{},
			OverlayChains: []OverlayChain{},
			Orphans:       []string{},
			Actions:       []RefactorAction{},
			NixpkgsFixpoints: NixpkgsFixpointReport{
				Sites:          []NixpkgsSite{},
				LockDuplicates: []FlakeLockDup{},
			},
		}
	}

	entrypoints, hasClear := detectEntrypoints(g)
	bfs := runMultiSourceBFS(g, entrypoints)

	// Summary stats & ordered node list.
	kindCounts := make(map[NodeKind]int)
	edgeKindCounts := make(map[EdgeKind]int)
	nodes := make([]*Node, 0, len(g.NodeOrder))
	var totalBytes int64
	totalAST := 0
	parseErrors := 0
	heavyNodes := 0
	for _, rel := range g.NodeOrder {
		n := g.Nodes[rel]
		nodes = append(nodes, n)
		kindCounts[n.Kind]++
		totalBytes += int64(n.Metrics.Bytes)
		totalAST += n.Metrics.ASTNodes
		parseErrors += n.Metrics.ParseErrors
		if n.Metrics.IsHeavy() {
			heavyNodes++
		}
	}
	for _, e := range g.Edges {
		edgeKindCounts[e.Kind]++
	}

	blameChains := computeBlameChains(g, bfs)
	diamonds := detectDiamondImports(g, bfs)
	nixpkgsRep := detectNixpkgsFixpoints(g, bfs)
	cycles := detectCycles(g)
	maxOverlayDepth, overlayChains := detectOverlayChains(g, entrypoints)

	var orphans []string
	if hasClear {
		for _, rel := range g.NodeOrder {
			if !bfs.visited[rel] {
				orphans = append(orphans, rel)
			}
		}
	}
	if orphans == nil {
		orphans = []string{}
	}

	edgesCopy := g.Edges
	if edgesCopy == nil {
		edgesCopy = []Edge{}
	}

	rep := &Report{
		RootDir:    g.RootDir,
		DurationMs: float64(g.Duration.Microseconds()) / 1000.0,
		Summary: SummaryStats{
			TotalFiles:     len(g.NodeOrder),
			TotalEdges:     len(edgesCopy),
			TotalBytes:     totalBytes,
			TotalASTNodes:  totalAST,
			ParseErrors:    parseErrors,
			HeavyNodes:     heavyNodes,
			ReachableFiles: len(bfs.visited),
			OrphanFiles:    len(orphans),
			KindCounts:     kindCounts,
			EdgeKindCounts: edgeKindCounts,
		},
		HasClearEntrypoints: hasClear,
		Entrypoints:         nonNilStrings(entrypoints),
		Nodes:               nodes,
		Edges:               edgesCopy,
		BlameChains:         blameChains,
		Diamonds:            diamonds,
		NixpkgsFixpoints:    nixpkgsRep,
		Cycles:              cycles,
		MaxOverlayDepth:     maxOverlayDepth,
		OverlayChains:       overlayChains,
		Orphans:             orphans,
		Graph:               g,
	}
	rep.Actions = buildRefactorActions(rep)
	return rep
}

func detectEntrypoints(g *Graph) ([]string, bool) {
	if len(g.ExplicitEntries) > 0 {
		seen := make(map[string]bool)
		var out []string
		for _, ep := range g.ExplicitEntries {
			if !seen[ep] && g.Nodes[ep] != nil {
				seen[ep] = true
				out = append(out, ep)
			}
		}
		sort.Strings(out)
		if len(out) > 0 {
			return out, true
		}
	}

	// 1. Top-level standard entrypoints in canonical priority order.
	topStandard := []string{"flake.nix", "default.nix", "configuration.nix", "shell.nix", "home.nix"}
	var eps []string
	for _, cand := range topStandard {
		if g.Nodes[cand] != nil {
			eps = append(eps, cand)
		}
	}
	if len(eps) > 0 {
		return eps, true
	}

	// 2. Nested flake.nix or configuration.nix files.
	for _, rel := range g.NodeOrder {
		base := filepath.Base(rel)
		if base == "flake.nix" || base == "configuration.nix" {
			eps = append(eps, rel)
		}
	}
	if len(eps) > 0 {
		return eps, true
	}

	// 3. Fallback (no clear repo entrypoint): zero-in-degree roots for blame-chain reachability,
	//    with hasClear=false so we do not emit false-positive orphans.
	for _, rel := range g.NodeOrder {
		if g.Nodes[rel].InDegree == 0 {
			eps = append(eps, rel)
		}
	}
	if len(eps) == 0 && len(g.NodeOrder) > 0 {
		eps = append(eps, g.NodeOrder[0])
	}
	return eps, false
}

type bfsResult struct {
	visited    map[string]bool
	parent     map[string]string
	parentKind map[string]EdgeKind
	rootOf     map[string]string
	dist       map[string]int
}

func (b *bfsResult) chainTo(target string) ([]string, []EdgeKind) {
	if !b.visited[target] {
		return nil, nil
	}
	var revNodes []string
	var revKinds []EdgeKind
	cur := target
	for {
		revNodes = append(revNodes, cur)
		p, ok := b.parent[cur]
		if !ok || p == "" {
			break
		}
		revKinds = append(revKinds, b.parentKind[cur])
		cur = p
	}
	for i, j := 0, len(revNodes)-1; i < j; i, j = i+1, j-1 {
		revNodes[i], revNodes[j] = revNodes[j], revNodes[i]
	}
	for i, j := 0, len(revKinds)-1; i < j; i, j = i+1, j-1 {
		revKinds[i], revKinds[j] = revKinds[j], revKinds[i]
	}
	return revNodes, revKinds
}

func runMultiSourceBFS(g *Graph, entrypoints []string) *bfsResult {
	res := &bfsResult{
		visited:    make(map[string]bool, len(g.NodeOrder)),
		parent:     make(map[string]string, len(g.NodeOrder)),
		parentKind: make(map[string]EdgeKind, len(g.NodeOrder)),
		rootOf:     make(map[string]string, len(g.NodeOrder)),
		dist:       make(map[string]int, len(g.NodeOrder)),
	}
	queue := make([]string, 0, len(entrypoints))
	for _, ep := range entrypoints {
		if g.Nodes[ep] == nil || res.visited[ep] {
			continue
		}
		res.visited[ep] = true
		res.rootOf[ep] = ep
		res.dist[ep] = 0
		queue = append(queue, ep)
	}

	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]

		// Collapse parallel edges (u -> v) deterministically, preferring specific edge kinds over path-ref.
		bestKind := make(map[string]EdgeKind)
		var neighbors []string
		for _, e := range g.OutEdges[u] {
			if prev, exists := bestKind[e.To]; !exists {
				bestKind[e.To] = e.Kind
				neighbors = append(neighbors, e.To)
			} else if edgeKindPriority(e.Kind) > edgeKindPriority(prev) {
				bestKind[e.To] = e.Kind
			}
		}
		sort.Strings(neighbors)
		for _, v := range neighbors {
			if res.visited[v] {
				continue
			}
			res.visited[v] = true
			res.parent[v] = u
			res.parentKind[v] = bestKind[v]
			res.rootOf[v] = res.rootOf[u]
			res.dist[v] = res.dist[u] + 1
			queue = append(queue, v)
		}
	}
	return res
}

func edgeKindPriority(k EdgeKind) int {
	switch k {
	case EdgeModuleImport:
		return 7
	case EdgeImportParam:
		return 6
	case EdgeImport:
		return 5
	case EdgeCallPackage:
		return 4
	case EdgeOverlay:
		return 3
	case EdgeDirLoad:
		return 2
	default:
		return 1
	}
}

func computeBlameChains(g *Graph, bfs *bfsResult) []BlameChain {
	chains := []BlameChain{}
	for _, rel := range g.NodeOrder {
		n := g.Nodes[rel]
		if !n.Metrics.IsHeavy() || !bfs.visited[rel] {
			continue
		}
		path, kinds := bfs.chainTo(rel)
		if len(path) == 0 {
			continue
		}
		chains = append(chains, BlameChain{
			Entrypoint:   path[0],
			Target:       rel,
			TargetKind:   n.Kind,
			Chain:        path,
			EdgeKinds:    nonNilEdgeKinds(kinds),
			Hops:         len(path) - 1,
			WeightScore:  n.Metrics.WeightScore,
			HeavyReasons: append([]string(nil), n.Metrics.HeavyReasons...),
		})
	}
	sort.Slice(chains, func(i, j int) bool {
		if chains[i].WeightScore != chains[j].WeightScore {
			return chains[i].WeightScore > chains[j].WeightScore
		}
		if chains[i].Hops != chains[j].Hops {
			return chains[i].Hops < chains[j].Hops
		}
		return chains[i].Target < chains[j].Target
	})
	return chains
}

func detectDiamondImports(g *Graph, bfs *bfsResult) []DiamondImport {
	byTarget := make(map[string][]Edge)
	for _, e := range g.Edges {
		if e.Parameterized || e.Kind == EdgeImportParam {
			byTarget[e.To] = append(byTarget[e.To], e)
		}
	}

	targets := make([]string, 0, len(byTarget))
	for t := range byTarget {
		targets = append(targets, t)
	}
	sort.Strings(targets)

	diamonds := []DiamondImport{}
	for _, target := range targets {
		edges := byTarget[target]
		callerSet := make(map[string]bool)
		for _, e := range edges {
			callerSet[e.From] = true
		}
		callers := make([]string, 0, len(callerSet))
		for c := range callerSet {
			callers = append(callers, c)
		}
		sort.Strings(callers)

		// Report when >= 2 distinct callers OR >= 2 parameterized call sites.
		if len(callers) < 2 && len(edges) < 2 {
			continue
		}

		// Reconstruct up to 4 distinct entrypoint -> caller -> target paths to expose the diamond.
		var paths [][]string
		for _, c := range callers {
			if len(paths) >= 4 {
				break
			}
			if bfs.visited[c] {
				chain, _ := bfs.chainTo(c)
				paths = append(paths, append(chain, target))
			} else {
				paths = append(paths, []string{c, target})
			}
		}

		isDiamond := len(callers) >= 2
		reason := fmt.Sprintf("Parameterized `import` of `%s` is invoked %d times across %d file(s); Nix memoizes `import` only, not re-applying the returned function.",
			target, len(edges), len(callers))
		if isDiamond {
			reason = fmt.Sprintf("Diamond parameterized import: `%s` is evaluated independently via %d callers (%d total calls); evaluate once at a common ancestor and pass the result down.",
				target, len(callers), len(edges))
		}

		kind := NodeOther
		if n := g.Nodes[target]; n != nil {
			kind = n.Kind
		}
		diamonds = append(diamonds, DiamondImport{
			Target:         target,
			TargetKind:     kind,
			Callers:        callers,
			TotalCalls:     len(edges),
			IsDiamond:      isDiamond,
			ReachablePaths: paths,
			Reason:         reason,
		})
	}

	sort.Slice(diamonds, func(i, j int) bool {
		if diamonds[i].IsDiamond != diamonds[j].IsDiamond {
			return diamonds[i].IsDiamond
		}
		if diamonds[i].TotalCalls != diamonds[j].TotalCalls {
			return diamonds[i].TotalCalls > diamonds[j].TotalCalls
		}
		return diamonds[i].Target < diamonds[j].Target
	})
	return diamonds
}

func detectNixpkgsFixpoints(g *Graph, bfs *bfsResult) NixpkgsFixpointReport {
	sites := []NixpkgsSite{}
	distinctFiles := make(map[string]bool)
	for _, rel := range g.NodeOrder {
		n := g.Nodes[rel]
		for _, s := range n.NixpkgsSites {
			distinctFiles[rel] = true
			site := s
			if bfs.visited[rel] {
				site.Chain, _ = bfs.chainTo(rel)
			}
			sites = append(sites, site)
		}
	}

	lockDups := append([]FlakeLockDup(nil), g.FlakeLockDups...)
	if lockDups == nil {
		lockDups = []FlakeLockDup{}
	}
	sort.Slice(lockDups, func(i, j int) bool {
		if lockDups[i].FlakeFile != lockDups[j].FlakeFile {
			return lockDups[i].FlakeFile < lockDups[j].FlakeFile
		}
		return lockDups[i].FollowsPath < lockDups[j].FollowsPath
	})

	return NixpkgsFixpointReport{
		TotalSites:     len(sites),
		DistinctFiles:  len(distinctFiles),
		HasDuplicate:   len(distinctFiles) >= 2 || len(sites) >= 2 || len(lockDups) > 0,
		Sites:          sites,
		LockDuplicates: lockDups,
	}
}

// detectCycles finds all strongly connected components containing cycles using Tarjan's algorithm
// and extracts one canonical shortest cycle per SCC.
func detectCycles(g *Graph) []ImportCycle {
	// Build deduplicated sorted adjacency list.
	adj := make(map[string][]string, len(g.NodeOrder))
	hasSelfLoop := make(map[string]bool)
	for _, u := range g.NodeOrder {
		seen := make(map[string]bool)
		for _, e := range g.OutEdges[u] {
			if e.To == u {
				hasSelfLoop[u] = true
			}
			if !seen[e.To] {
				seen[e.To] = true
				adj[u] = append(adj[u], e.To)
			}
		}
		sort.Strings(adj[u])
	}

	index := 0
	indices := make(map[string]int, len(g.NodeOrder))
	lowlink := make(map[string]int, len(g.NodeOrder))
	onStack := make(map[string]bool, len(g.NodeOrder))
	var stack []string
	var sccs [][]string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		index++
		indices[v] = index
		lowlink[v] = index
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			if len(scc) > 1 || (len(scc) == 1 && hasSelfLoop[scc[0]]) {
				sort.Strings(scc)
				sccs = append(sccs, scc)
			}
		}
	}

	for _, u := range g.NodeOrder {
		if indices[u] == 0 {
			strongConnect(u)
		}
	}

	cycles := []ImportCycle{}
	for _, scc := range sccs {
		if len(scc) == 1 {
			cycles = append(cycles, ImportCycle{
				Nodes:   []string{scc[0], scc[0]},
				Length:  1,
				SCCSize: 1,
			})
			continue
		}
		inSCC := make(map[string]bool, len(scc))
		for _, n := range scc {
			inSCC[n] = true
		}
		start := scc[0]
		// BFS inside SCC from start back to start to extract shortest canonical cycle.
		parent := make(map[string]string, len(scc))
		visited := make(map[string]bool, len(scc))
		queue := []string{}
		for _, nxt := range adj[start] {
			if !inSCC[nxt] || visited[nxt] {
				continue
			}
			visited[nxt] = true
			parent[nxt] = start
			queue = append(queue, nxt)
		}
		found := false
		for len(queue) > 0 && !found {
			cur := queue[0]
			queue = queue[1:]
			for _, nxt := range adj[cur] {
				if !inSCC[nxt] {
					continue
				}
				if nxt == start {
					parent[start] = cur
					found = true
					break
				}
				if !visited[nxt] {
					visited[nxt] = true
					parent[nxt] = cur
					queue = append(queue, nxt)
				}
			}
		}
		var path []string
		if found {
			rev := []string{start}
			cur := parent[start]
			for cur != start && cur != "" {
				rev = append(rev, cur)
				cur = parent[cur]
			}
			rev = append(rev, start)
			for i := len(rev) - 1; i >= 0; i-- {
				path = append(path, rev[i])
			}
		} else {
			path = append(append([]string(nil), scc...), scc[0])
		}
		cycles = append(cycles, ImportCycle{
			Nodes:   path,
			Length:  len(path) - 1,
			SCCSize: len(scc),
		})
	}

	sort.Slice(cycles, func(i, j int) bool {
		if cycles[i].Nodes[0] != cycles[j].Nodes[0] {
			return cycles[i].Nodes[0] < cycles[j].Nodes[0]
		}
		return cycles[i].Length < cycles[j].Length
	})
	return cycles
}

func detectOverlayChains(g *Graph, entrypoints []string) (int, []OverlayChain) {
	// Build overlay-relevant adjacency:
	// 1. Any EdgeOverlay (u -> v)
	// 2. Any edge between two overlay files or from an overlay file to an overlay-extending file.
	overlayAdj := make(map[string][]string)
	inOverlayDeg := make(map[string]int)
	overlayNodes := make(map[string]bool)

	for _, rel := range g.NodeOrder {
		n := g.Nodes[rel]
		if n.Kind == NodeOverlay || n.Metrics.OverlayExtendCalls > 0 || n.Metrics.OverlayStackCount > 0 {
			overlayNodes[rel] = true
		}
	}

	addAdj := func(u, v string) {
		for _, existing := range overlayAdj[u] {
			if existing == v {
				return
			}
		}
		overlayAdj[u] = append(overlayAdj[u], v)
		inOverlayDeg[v]++
		overlayNodes[u] = true
		overlayNodes[v] = true
	}

	for _, e := range g.Edges {
		if e.From == e.To {
			continue
		}
		if e.Kind == EdgeOverlay {
			addAdj(e.From, e.To)
			continue
		}
		uNode := g.Nodes[e.From]
		vNode := g.Nodes[e.To]
		if uNode != nil && vNode != nil {
			if vNode.Kind == NodeOverlay && (e.Kind == EdgeImport || e.Kind == EdgeImportParam) {
				addAdj(e.From, e.To)
			} else if uNode.Kind == NodeOverlay && (vNode.Kind == NodeOverlay || vNode.Metrics.OverlayExtendCalls > 0) {
				addAdj(e.From, e.To)
			}
		}
	}
	for u := range overlayAdj {
		sort.Strings(overlayAdj[u])
	}

	// Start DFS from overlay chain roots (inOverlayDeg == 0, or entrypoints) to find deepest chains.
	var roots []string
	rootSeen := make(map[string]bool)
	for _, ep := range entrypoints {
		if overlayNodes[ep] && !rootSeen[ep] {
			rootSeen[ep] = true
			roots = append(roots, ep)
		}
	}
	for _, rel := range g.NodeOrder {
		if overlayNodes[rel] && inOverlayDeg[rel] == 0 && !rootSeen[rel] {
			rootSeen[rel] = true
			roots = append(roots, rel)
		}
	}
	// If all overlay nodes are inside a cycle, seed with sorted overlay nodes.
	if len(roots) == 0 && len(overlayNodes) > 0 {
		for _, rel := range g.NodeOrder {
			if overlayNodes[rel] {
				roots = append(roots, rel)
			}
		}
	}

	chains := []OverlayChain{}
	maxDepth := 0

	const maxDFSDepth = 32
	for _, root := range roots {
		var bestChain []string
		bestDepth := 0
		bestStacked := 0
		bestExtends := 0

		visited := map[string]bool{root: true}
		curPath := []string{root}

		var dfs func(u string)
		dfs = func(u string) {
			nexts := overlayAdj[u]
			extended := false
			if len(curPath) < maxDFSDepth {
				for _, v := range nexts {
					if visited[v] {
						continue
					}
					extended = true
					visited[v] = true
					curPath = append(curPath, v)
					dfs(v)
					curPath = curPath[:len(curPath)-1]
					delete(visited, v)
				}
			}
			if !extended {
				fileDepth := 0
				stacked := 0
				extends := 0
				for idx, p := range curPath {
					n := g.Nodes[p]
					if n == nil {
						continue
					}
					if n.Kind == NodeOverlay || idx > 0 {
						fileDepth++
					}
					stacked += n.Metrics.OverlayStackCount
					extends += n.Metrics.OverlayExtendCalls
				}
				depth := fileDepth
				if stacked > depth {
					depth = stacked
				}
				if extends > depth {
					depth = extends
				}
				if depth > bestDepth || (depth == bestDepth && len(curPath) > len(bestChain)) {
					bestDepth = depth
					bestStacked = stacked
					bestExtends = extends
					bestChain = append([]string(nil), curPath...)
				}
			}
		}
		dfs(root)

		if bestDepth > 0 && len(bestChain) > 0 {
			fileDepth := 0
			for idx, p := range bestChain {
				if n := g.Nodes[p]; n != nil && (n.Kind == NodeOverlay || idx > 0) {
					fileDepth++
				}
			}
			chains = append(chains, OverlayChain{
				Nodes:           bestChain,
				FileChainDepth:  fileDepth,
				StackedOverlays: bestStacked,
				ExtendSites:     bestExtends,
				Depth:           bestDepth,
			})
			if bestDepth > maxDepth {
				maxDepth = bestDepth
			}
		}
	}

	sort.Slice(chains, func(i, j int) bool {
		if chains[i].Depth != chains[j].Depth {
			return chains[i].Depth > chains[j].Depth
		}
		if len(chains[i].Nodes) != len(chains[j].Nodes) {
			return len(chains[i].Nodes) > len(chains[j].Nodes)
		}
		return chains[i].Nodes[0] < chains[j].Nodes[0]
	})
	return maxDepth, chains
}

func buildRefactorActions(rep *Report) []RefactorAction {
	actions := []RefactorAction{}

	// 1. Cycles (high priority correctness/eval hazard).
	if len(rep.Cycles) > 0 {
		var files []string
		for _, c := range rep.Cycles {
			if len(c.Nodes) > 0 {
				files = append(files, c.Nodes[0])
			}
		}
		actions = append(actions, RefactorAction{
			Priority: "high",
			Category: "cycle",
			Title:    fmt.Sprintf("Break %d static import cycle(s)", len(rep.Cycles)),
			Detail:   "Circular imports risk infinite recursion or fragile lazy-thunk coupling; extract shared definitions into a leaf `.nix` file imported by both sides.",
			Files:    dedupSorted(files),
		})
	}

	// 2. Duplicate Nixpkgs fixpoints (high priority eval memory/time multiplier).
	if rep.NixpkgsFixpoints.DistinctFiles >= 2 || rep.NixpkgsFixpoints.TotalSites >= 2 {
		var files []string
		for _, s := range rep.NixpkgsFixpoints.Sites {
			files = append(files, s.File)
		}
		actions = append(actions, RefactorAction{
			Priority: "high",
			Category: "nixpkgs",
			Title:    fmt.Sprintf("Consolidate %d `import nixpkgs` instantiation(s) across %d file(s)", rep.NixpkgsFixpoints.TotalSites, rep.NixpkgsFixpoints.DistinctFiles),
			Detail:   "Instantiate `pkgs` once at the top-level entrypoint (or reuse `nixpkgs.legacyPackages.${system}`) and pass `pkgs` via arguments, `specialArgs`, or `_module.args`.",
			Files:    dedupSorted(files),
		})
	}
	if len(rep.NixpkgsFixpoints.LockDuplicates) > 0 {
		var inputs []string
		for _, d := range rep.NixpkgsFixpoints.LockDuplicates {
			inputs = append(inputs, d.DirectInput)
		}
		actions = append(actions, RefactorAction{
			Priority: "medium",
			Category: "nixpkgs",
			Title:    fmt.Sprintf("Audit %d duplicate locked `nixpkgs` node(s) in `flake.lock`", len(rep.NixpkgsFixpoints.LockDuplicates)),
			Detail:   fmt.Sprintf("Inputs (%s) lock separate `nixpkgs` revisions. Adding `.inputs.nixpkgs.follows = \"nixpkgs\";` cuts evaluation memory, though test builds first to ensure upstream binary cache hits.", strings.Join(dedupSorted(inputs), ", ")),
			Files:    []string{"flake.nix"},
		})
	}

	// 3. Eager I/O in `imports = ...`.
	var eagerIOFiles []string
	for _, bc := range rep.BlameChains {
		if n := rep.Graph.Nodes[bc.Target]; n != nil && n.Metrics.EagerIOInImports {
			eagerIOFiles = append(eagerIOFiles, bc.Target)
		}
	}
	if len(eagerIOFiles) > 0 {
		actions = append(actions, RefactorAction{
			Priority: "high",
			Category: "eager-io",
			Title:    fmt.Sprintf("Eliminate eager I/O inside `imports` in %d module(s)", len(eagerIOFiles)),
			Detail:   "NixOS module evaluation forces `imports` unconditionally before options/config merging. Replace `readDir`/`listFilesRecursive` in `imports` with explicit static module lists.",
			Files:    dedupSorted(eagerIOFiles),
		})
	}

	// 4. Diamond parameterized imports.
	if len(rep.Diamonds) > 0 {
		var files []string
		for _, d := range rep.Diamonds {
			files = append(files, d.Target)
		}
		actions = append(actions, RefactorAction{
			Priority: "medium",
			Category: "diamond",
			Title:    fmt.Sprintf("Deduplicate %d repeated/diamond parameterized import(s)", len(rep.Diamonds)),
			Detail:   "Nix caches `import ./file.nix`, NOT calling the returned function with `{ ... }`. Evaluate shared parameterized helpers once at a common parent and pass the result down.",
			Files:    dedupSorted(files),
		})
	}

	// 5. Deep overlay chains or in-module `pkgs.extend`.
	var extendFiles []string
	for _, n := range rep.Nodes {
		if n.Metrics.OverlayExtendCalls > 0 && n.Kind != NodeFlake {
			extendFiles = append(extendFiles, n.Path)
		}
	}
	if rep.MaxOverlayDepth >= 3 || len(extendFiles) > 0 {
		actions = append(actions, RefactorAction{
			Priority: "medium",
			Category: "overlay",
			Title:    fmt.Sprintf("Flatten overlay layers (max depth %d, %d in-module extend/overlay site(s))", rep.MaxOverlayDepth, len(extendFiles)),
			Detail:   "Calling `pkgs.extend` / `appendOverlays` or setting `nixpkgs.overlays` inside modules re-evaluates the Nixpkgs fixpoint. Compose overlays once in top-level `pkgs` construction.",
			Files:    dedupSorted(extendFiles),
		})
	}

	// 6. Heavy JSON/TOML/readFile blame chains.
	var heavyIOFiles []string
	for _, bc := range rep.BlameChains {
		if n := rep.Graph.Nodes[bc.Target]; n != nil && (n.Metrics.FromJSONCalls > 0 || n.Metrics.ReadFileCalls >= 3) {
			heavyIOFiles = append(heavyIOFiles, bc.Target)
		}
	}
	if len(heavyIOFiles) > 0 {
		actions = append(actions, RefactorAction{
			Priority: "low",
			Category: "io",
			Title:    fmt.Sprintf("Review eval-time I/O (`fromJSON`/`readFile`) in %d reachable file(s)", len(heavyIOFiles)),
			Detail:   "Parse large JSON/TOML assets once in a shared `.nix` file (memoized by `import`) or defer file reads into derivations/scripts where eval-time content isn't required.",
			Files:    dedupSorted(heavyIOFiles),
		})
	}

	// 7. Unreachable / orphan files.
	if len(rep.Orphans) > 0 {
		sample := rep.Orphans
		if len(sample) > 5 {
			sample = sample[:5]
		}
		actions = append(actions, RefactorAction{
			Priority: "low",
			Category: "orphan",
			Title:    fmt.Sprintf("Review %d unreachable/orphan `.nix` file(s)", len(rep.Orphans)),
			Detail:   "These files are not statically reachable from detected repository entrypoints; verify whether they are standalone utilities, dynamically loaded, or removable dead code.",
			Files:    append([]string(nil), sample...),
		})
	}

	return actions
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nonNilEdgeKinds(in []EdgeKind) []EdgeKind {
	if in == nil {
		return []EdgeKind{}
	}
	return in
}
