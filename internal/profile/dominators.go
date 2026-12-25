package profile

import (
	"sort"
)

// DominatorChokePoint represents a high-leverage node in the dynamic call-graph dominator tree.
// Every sample in its dominated subtree MUST pass through this frame — optimizing or memoizing
// this frame eliminates up to RetainedPct of the entire evaluation.
type DominatorChokePoint struct {
	Display       string  `json:"display"`
	Scope         string  `json:"scope"`
	SelfPct       float64 `json:"self_pct"`
	InclPct       float64 `json:"incl_pct"`
	RetainedPct   float64 `json:"retained_pct"`
	DominatedSubs int     `json:"dominated_subframes"` // number of distinct descendant frames strictly dominated
	ImmediateDom  string  `json:"immediate_dominator,omitempty"`
	Snippet       string  `json:"snippet,omitempty"`
}

// CallEdgeEntry represents a weighted directed edge Caller -> Callee in the dynamic call graph.
type CallEdgeEntry struct {
	Caller  string  `json:"caller"`
	Callee  string  `json:"callee"`
	Samples int64   `json:"samples"`
	Pct     float64 `json:"pct"`
}

// MemoCandidate ranks a function that is both called heavily and hot, indicating high caching / hoisting ROI.
type MemoCandidate struct {
	Display    string  `json:"display"`
	Scope      string  `json:"scope"`
	Calls      int64   `json:"calls"`
	InclPct    float64 `json:"incl_pct"`
	ROIScore   float64 `json:"roi_score"` // InclPct * log10(Calls)
	Snippet    string  `json:"snippet,omitempty"`
	Suggestion string  `json:"suggestion"`
}

type cgBuilder struct {
	totalSamples int64
	nodeIdx      map[string]int
	nodes        []string
	nodeInfo     []FrameInfo
	selfWeight   []int64
	inclWeight   []int64
	preds        [][]int
	succs        [][]int
	edgeWeight   map[[2]int]int64
}

func newCGBuilder() *cgBuilder {
	b := &cgBuilder{
		nodeIdx:    make(map[string]int),
		edgeWeight: make(map[[2]int]int64),
	}
	// Node 0 is the synthetic virtual <root> of the call graph.
	b.intern(FrameInfo{Display: "<root>", Scope: "internal"})
	return b
}

func (b *cgBuilder) intern(fi FrameInfo) int {
	if idx, ok := b.nodeIdx[fi.Display]; ok {
		return idx
	}
	idx := len(b.nodes)
	b.nodeIdx[fi.Display] = idx
	b.nodes = append(b.nodes, fi.Display)
	b.nodeInfo = append(b.nodeInfo, fi)
	b.selfWeight = append(b.selfWeight, 0)
	b.inclWeight = append(b.inclWeight, 0)
	b.preds = append(b.preds, nil)
	b.succs = append(b.succs, nil)
	return idx
}

func (b *cgBuilder) addStack(frames []FrameInfo, count int64) {
	if len(frames) == 0 || count <= 0 {
		return
	}
	b.totalSamples += count
	prev := 0 // <root>
	seenNodes := make(map[int]bool, len(frames)+1)
	seenNodes[0] = true
	b.inclWeight[0] += count

	for _, f := range frames {
		cur := b.intern(f)
		if cur != prev {
			edge := [2]int{prev, cur}
			if _, exists := b.edgeWeight[edge]; !exists {
				b.succs[prev] = append(b.succs[prev], cur)
				b.preds[cur] = append(b.preds[cur], prev)
			}
			b.edgeWeight[edge] += count
		}
		if !seenNodes[cur] {
			seenNodes[cur] = true
			b.inclWeight[cur] += count
		}
		prev = cur
	}
	b.selfWeight[prev] += count
}

// ComputeDominators runs the Cooper-Harvey-Kennedy iterative dominator algorithm on the
// weighted dynamic call graph and extracts the top choke-points and hot call edges.
func (b *cgBuilder) computeDominators(topN int) ([]DominatorChokePoint, []CallEdgeEntry) {
	n := len(b.nodes)
	if n <= 1 || b.totalSamples == 0 {
		return nil, nil
	}

	// 1. Compute reverse postorder (RPO) from root 0.
	visited := make([]bool, n)
	postorder := make([]int, 0, n)
	var dfs func(u int)
	dfs = func(u int) {
		visited[u] = true
		for _, v := range b.succs[u] {
			if !visited[v] {
				dfs(v)
			}
		}
		postorder = append(postorder, u)
	}
	dfs(0)

	// RPO order and position map (lower rpoPos = earlier in RPO; root is 0).
	rpo := make([]int, len(postorder))
	rpoPos := make([]int, n)
	for i := range rpoPos {
		rpoPos[i] = -1
	}
	for i := range postorder {
		node := postorder[len(postorder)-1-i]
		rpo[i] = node
		rpoPos[node] = i
	}

	// 2. Iterative Cooper-Harvey-Kennedy dominator computation.
	idom := make([]int, n)
	for i := range idom {
		idom[i] = -1
	}
	idom[0] = 0

	intersect := func(a, bNode int) int {
		f1, f2 := a, bNode
		for f1 != f2 {
			for rpoPos[f1] > rpoPos[f2] {
				f1 = idom[f1]
			}
			for rpoPos[f2] > rpoPos[f1] {
				f2 = idom[f2]
			}
		}
		return f1
	}

	changed := true
	for iter := 0; iter < 64 && changed; iter++ {
		changed = false
		for _, u := range rpo {
			if u == 0 {
				continue
			}
			newIdom := -1
			for _, p := range b.preds[u] {
				if idom[p] != -1 {
					if newIdom == -1 {
						newIdom = p
					} else {
						newIdom = intersect(p, newIdom)
					}
				}
			}
			if newIdom != -1 && idom[u] != newIdom {
				idom[u] = newIdom
				changed = true
			}
		}
	}

	// 3. Build dominator tree children and accumulate Retained (dominated subtree) sample weight.
	domChildren := make([][]int, n)
	for u := 1; u < n; u++ {
		if idom[u] >= 0 {
			domChildren[idom[u]] = append(domChildren[idom[u]], u)
		}
	}

	retained := make([]int64, n)
	subCount := make([]int, n)
	var agg func(u int) (int64, int)
	agg = func(u int) (int64, int) {
		w := b.selfWeight[u]
		cnt := 0
		for _, ch := range domChildren[u] {
			cw, cc := agg(ch)
			w += cw
			cnt += 1 + cc
		}
		retained[u] = w
		subCount[u] = cnt
		return w, cnt
	}
	agg(0)

	totalF := float64(b.totalSamples)
	var chokes []DominatorChokePoint
	for u := 1; u < n; u++ {
		if idom[u] < 0 {
			continue
		}
		retPct := 100.0 * float64(retained[u]) / totalF
		if retPct < 2.0 {
			continue
		}
		imm := ""
		if idom[u] > 0 {
			imm = b.nodes[idom[u]]
		}
		fi := b.nodeInfo[u]
		chokes = append(chokes, DominatorChokePoint{
			Display:       fi.Display,
			Scope:         fi.Scope,
			SelfPct:       100.0 * float64(b.selfWeight[u]) / totalF,
			InclPct:       100.0 * float64(b.inclWeight[u]) / totalF,
			RetainedPct:   retPct,
			DominatedSubs: subCount[u],
			ImmediateDom:  imm,
		})
	}

	// Rank by RetainedPct (preferring deeper high-leverage choke points on ties).
	sort.Slice(chokes, func(i, j int) bool {
		if chokes[i].RetainedPct != chokes[j].RetainedPct {
			return chokes[i].RetainedPct > chokes[j].RetainedPct
		}
		if (chokes[i].Scope == "user") != (chokes[j].Scope == "user") {
			return chokes[i].Scope == "user"
		}
		return chokes[i].DominatedSubs > chokes[j].DominatedSubs
	})
	if len(chokes) > topN {
		chokes = chokes[:topN]
	}

	// Attach source snippets for choke points via temporary HotspotEntry lookup.
	fileCache := make(map[string][]string)
	for i := range chokes {
		idx := b.nodeIdx[chokes[i].Display]
		fi := b.nodeInfo[idx]
		chokes[i].Snippet = lookupLineSnippet(fi.File, fi.Line, fileCache)
	}

	// 4. Extract hottest non-root call edges.
	edges := make([]CallEdgeEntry, 0, len(b.edgeWeight))
	for e, w := range b.edgeWeight {
		if e[0] == 0 {
			continue
		}
		pct := 100.0 * float64(w) / totalF
		if pct < 1.0 {
			continue
		}
		edges = append(edges, CallEdgeEntry{
			Caller:  b.nodes[e[0]],
			Callee:  b.nodes[e[1]],
			Samples: w,
			Pct:     pct,
		})
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].Samples != edges[j].Samples {
			return edges[i].Samples > edges[j].Samples
		}
		return edges[i].Caller < edges[j].Caller
	})
	if len(edges) > min(10, topN) {
		edges = edges[:min(10, topN)]
	}

	return chokes, edges
}

// ComputeMemoizationCandidates correlates high call counts (NIX_COUNT_CALLS) with high
// flamegraph inclusive share to surface the highest-ROI caching / lookup-table / hoisting targets.
func ComputeMemoizationCandidates(r *ProfileResult, topN int) []MemoCandidate {
	if r == nil || r.NixStats == nil || r.Flamegraph == nil || len(r.Derived.TopFunctions) == 0 {
		return nil
	}
	if topN <= 0 {
		topN = 8
	}
	// Map (file, line) -> inclusive pct & snippet from flamegraph.
	type fgHit struct {
		inclPct float64
		snippet string
	}
	byLoc := make(map[string]fgHit)
	addHits := func(entries []HotspotEntry) {
		for _, h := range entries {
			if h.NormFile != "" && h.Line > 0 {
				k := locKey(h.NormFile, h.Line)
				if prev, ok := byLoc[k]; !ok || h.InclPct > prev.inclPct {
					byLoc[k] = fgHit{inclPct: h.InclPct, snippet: h.Snippet}
				}
			}
		}
	}
	addHits(r.Flamegraph.TopInclusive)
	addHits(r.Flamegraph.UserHotspots)
	addHits(r.Flamegraph.TopSelf)

	var out []MemoCandidate
	for _, fn := range r.Derived.TopFunctions {
		if fn.Count < 200 {
			continue
		}
		norm, _ := normalizeFilePath(fn.File, r.WorkDir)
		hit, ok := byLoc[locKey(norm, fn.Line)]
		if !ok || hit.inclPct < 2.0 {
			continue
		}
		// ROI score combines runtime share with log10(call count) to highlight hot, repeatedly-called functions.
		logCalls := 0.0
		c := float64(fn.Count)
		for c >= 10 {
			c /= 10
			logCalls += 1.0
		}
		roi := hit.inclPct * (1.0 + logCalls)
		sug := "Function is invoked repeatedly in hot evaluation paths; hoist invariant arguments outside the loop or pre-index results in an attrset lookup table (`builtins.listToAttrs` / `builtins.groupBy`)."
		if fn.Scope == "store" {
			sug = "Library function is called heavily from your code; check its callers in Dominator Choke-Points and precompute or batch inputs before calling."
		}
		out = append(out, MemoCandidate{
			Display:    fn.Display,
			Scope:      fn.Scope,
			Calls:      fn.Count,
			InclPct:    hit.inclPct,
			ROIScore:   roi,
			Snippet:    hit.snippet,
			Suggestion: sug,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ROIScore > out[j].ROIScore
	})
	if len(out) > topN {
		out = out[:topN]
	}
	return out
}

func locKey(normFile string, line int) string {
	return normFile + ":" + string(rune('0'+line%10)) + ":" + fmtInt(int64(line))
}
