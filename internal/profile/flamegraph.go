package profile

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// FrameInfo represents a parsed Nix flamegraph frame.
type FrameInfo struct {
	Raw      string `json:"raw,omitempty"`
	File     string `json:"file,omitempty"`      // original file path if on disk
	NormFile string `json:"norm_file,omitempty"` // normalized display file path
	Line     int    `json:"line,omitempty"`
	Col      int    `json:"col,omitempty"`
	Name     string `json:"name,omitempty"`
	Scope    string `json:"scope"` // "user", "store", "expr", "internal"
	Display  string `json:"display"`
}

// HotspotEntry summarizes samples for a function or file.
type HotspotEntry struct {
	Display         string   `json:"display"`
	File            string   `json:"file,omitempty"`
	NormFile        string   `json:"norm_file,omitempty"`
	Line            int      `json:"line,omitempty"`
	Col             int      `json:"col,omitempty"`
	Name            string   `json:"name,omitempty"`
	Scope           string   `json:"scope"`
	SelfSamples     int64    `json:"self_samples"`
	SelfPct         float64  `json:"self_pct"`
	InclSamples     int64    `json:"incl_samples"`
	InclPct         float64  `json:"incl_pct"`
	BoundarySamples int64    `json:"boundary_samples,omitempty"`
	BoundaryPct     float64  `json:"boundary_pct,omitempty"`
	TopCallees      []string `json:"top_callees,omitempty"`
	Snippet         string   `json:"snippet,omitempty"`
}

// FileHotspot aggregates sample time per source file.
type FileHotspot struct {
	NormFile    string  `json:"norm_file"`
	OrigFile    string  `json:"orig_file,omitempty"`
	Scope       string  `json:"scope"`
	SelfSamples int64   `json:"self_samples"`
	SelfPct     float64 `json:"self_pct"`
	InclSamples int64   `json:"incl_samples"`
	InclPct     float64 `json:"incl_pct"`
}

// CallPathEntry represents a collapsed hot stack trace (with recursion deduplicated).
type CallPathEntry struct {
	Path    string  `json:"path"`
	Samples int64   `json:"samples"`
	Pct     float64 `json:"pct"`
}

// FoldedStackEntry represents a normalized multi-frame call stack and its sample weight.
// Preserving the top folded stacks enables Speedscope/Firefox exports, zoomable SVG icicle
// flamegraphs, sandwich views, differential flamegraphs, and NixOS module attribution.
type FoldedStackEntry struct {
	Frames  []string `json:"frames"`
	Samples int64    `json:"samples"`
}

const maxFoldedStacks = 500
const maxFoldedStackDepth = 256

// FlamegraphSummary is the LLM-friendly aggregated view of a folded Nix profile.
type FlamegraphSummary struct {
	TotalSamples   int64                 `json:"total_samples"`
	UniqueStacks   int                   `json:"unique_stacks"`
	Frequency      int                   `json:"frequency"`
	ResampledExact bool                  `json:"resampled_exact,omitempty"`
	TopSelf        []HotspotEntry        `json:"top_self"`
	TopInclusive   []HotspotEntry        `json:"top_inclusive"`
	UserHotspots   []HotspotEntry        `json:"user_hotspots"`
	TopFiles       []FileHotspot         `json:"top_files"`
	TopCallPaths   []CallPathEntry       `json:"top_call_paths"`
	FoldedStacks   []FoldedStackEntry    `json:"folded_stacks,omitempty"`
	Dominators     []DominatorChokePoint `json:"dominators,omitempty"`
	TopCallEdges   []CallEdgeEntry       `json:"top_call_edges,omitempty"`
}

// ParseFlamegraph aggregates Nix's folded stack output into an LLM-digestible summary.
func ParseFlamegraph(raw []byte, workDir string, freq int, topN int) *FlamegraphSummary {
	if topN <= 0 {
		topN = 15
	}
	summary := &FlamegraphSummary{Frequency: freq}
	if len(bytes.TrimSpace(raw)) == 0 {
		return summary
	}

	type frameAgg struct {
		info       FrameInfo
		self       int64
		incl       int64
		boundary   int64
		calleeHits map[string]int64
	}
	type fileAgg struct {
		norm  string
		orig  string
		scope string
		self  int64
		incl  int64
	}

	frames := make(map[string]*frameAgg)
	files := make(map[string]*fileAgg)
	paths := make(map[string]int64)
	foldedMap := make(map[string]*FoldedStackEntry)
	frameCache := make(map[string]FrameInfo)
	cg := newCGBuilder()

	getFrame := func(rawFrame string) FrameInfo {
		if fi, ok := frameCache[rawFrame]; ok {
			return fi
		}
		fi := parseFrame(rawFrame, workDir)
		frameCache[rawFrame] = fi
		return fi
	}

	ensureFrame := func(fi FrameInfo) *frameAgg {
		ag, ok := frames[fi.Display]
		if !ok {
			ag = &frameAgg{info: fi, calleeHits: make(map[string]int64)}
			frames[fi.Display] = ag
		}
		return ag
	}

	ensureFile := func(fi FrameInfo) *fileAgg {
		key := fi.NormFile
		if key == "" {
			key = "<expr>"
		}
		ag, ok := files[key]
		if !ok {
			ag = &fileAgg{norm: key, orig: fi.File, scope: fi.Scope}
			files[key] = ag
		}
		return ag
	}

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	// Folded stacks in deep Nix recursion can exceed default 64KiB scanner buffer.
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		sp := strings.LastIndexByte(line, ' ')
		if sp <= 0 {
			continue
		}
		count, err := strconv.ParseInt(strings.TrimSpace(line[sp+1:]), 10, 64)
		if err != nil || count <= 0 {
			continue
		}
		stackStr := line[:sp]
		rawFrames := strings.Split(stackStr, ";")
		if len(rawFrames) == 0 {
			continue
		}

		summary.TotalSamples += count
		summary.UniqueStacks++

		parsed := make([]FrameInfo, 0, len(rawFrames))
		seenFrames := make(map[string]bool, len(rawFrames))
		seenFiles := make(map[string]bool, len(rawFrames))

		for _, rf := range rawFrames {
			if rf == "" {
				continue
			}
			fi := getFrame(rf)
			parsed = append(parsed, fi)

			if !seenFrames[fi.Display] {
				seenFrames[fi.Display] = true
				ensureFrame(fi).incl += count
			}
			fileKey := fi.NormFile
			if fileKey == "" {
				fileKey = "<expr>"
			}
			if !seenFiles[fileKey] {
				seenFiles[fileKey] = true
				ensureFile(fi).incl += count
			}
		}
		if len(parsed) == 0 {
			continue
		}

		// Leaf frame gets self samples.
		leaf := parsed[len(parsed)-1]
		ensureFrame(leaf).self += count
		ensureFile(leaf).self += count

		// Boundary attribution: find the deepest "user" (or "expr") frame on the stack
		// and attribute the sample to it (along with the immediate store/library callee if any).
		deepestUserIdx := -1
		for i := len(parsed) - 1; i >= 0; i-- {
			if parsed[i].Scope == "user" {
				deepestUserIdx = i
				break
			}
		}
		if deepestUserIdx >= 0 {
			uAgg := ensureFrame(parsed[deepestUserIdx])
			uAgg.boundary += count
			if deepestUserIdx+1 < len(parsed) {
				callee := parsed[deepestUserIdx+1].Display
				uAgg.calleeHits[callee] += count
			}
		}

		// Collapse recursive runs for clean LLM call path display.
		collapsedPath := collapseStackForLLM(parsed)
		paths[collapsedPath] += count
		cg.addStack(parsed, count)

		// Preserve full normalized multi-frame stack (capped in depth only on extreme recursion).
		dispFrames := make([]string, 0, min(len(parsed), maxFoldedStackDepth))
		if len(parsed) <= maxFoldedStackDepth {
			for _, f := range parsed {
				dispFrames = append(dispFrames, f.Display)
			}
		} else {
			half := maxFoldedStackDepth / 2
			for _, f := range parsed[:half] {
				dispFrames = append(dispFrames, f.Display)
			}
			for _, f := range parsed[len(parsed)-(maxFoldedStackDepth-half):] {
				dispFrames = append(dispFrames, f.Display)
			}
		}
		foldedKey := strings.Join(dispFrames, "\x00")
		if existing, ok := foldedMap[foldedKey]; ok {
			existing.Samples += count
		} else {
			foldedMap[foldedKey] = &FoldedStackEntry{
				Frames:  dispFrames,
				Samples: count,
			}
		}
	}

	if summary.TotalSamples == 0 {
		return summary
	}
	totalF := float64(summary.TotalSamples)

	// Build entries
	allFrames := make([]HotspotEntry, 0, len(frames))
	userFrames := make([]HotspotEntry, 0)
	for _, ag := range frames {
		entry := HotspotEntry{
			Display:         ag.info.Display,
			File:            ag.info.File,
			NormFile:        ag.info.NormFile,
			Line:            ag.info.Line,
			Col:             ag.info.Col,
			Name:            ag.info.Name,
			Scope:           ag.info.Scope,
			SelfSamples:     ag.self,
			SelfPct:         100.0 * float64(ag.self) / totalF,
			InclSamples:     ag.incl,
			InclPct:         100.0 * float64(ag.incl) / totalF,
			BoundarySamples: ag.boundary,
			BoundaryPct:     100.0 * float64(ag.boundary) / totalF,
		}
		if len(ag.calleeHits) > 0 {
			type kv struct {
				k string
				v int64
			}
			var kvs []kv
			for k, v := range ag.calleeHits {
				kvs = append(kvs, kv{k, v})
			}
			sort.Slice(kvs, func(i, j int) bool { return kvs[i].v > kvs[j].v })
			for _, item := range kvs[:min(3, len(kvs))] {
				entry.TopCallees = append(entry.TopCallees, fmt.Sprintf("%s (%.1f%%)", item.k, 100.0*float64(item.v)/totalF))
			}
		}
		allFrames = append(allFrames, entry)
		if ag.info.Scope == "user" && (ag.boundary > 0 || ag.incl > 0) {
			userFrames = append(userFrames, entry)
		}
	}

	// Top self
	bySelf := make([]HotspotEntry, len(allFrames))
	copy(bySelf, allFrames)
	sort.Slice(bySelf, func(i, j int) bool {
		if bySelf[i].SelfSamples != bySelf[j].SelfSamples {
			return bySelf[i].SelfSamples > bySelf[j].SelfSamples
		}
		return bySelf[i].InclSamples > bySelf[j].InclSamples
	})
	for i := range bySelf {
		if bySelf[i].SelfSamples == 0 {
			bySelf = bySelf[:i]
			break
		}
	}
	if len(bySelf) > topN {
		bySelf = bySelf[:topN]
	}
	attachSnippets(bySelf)
	summary.TopSelf = bySelf

	// Top inclusive
	byIncl := make([]HotspotEntry, len(allFrames))
	copy(byIncl, allFrames)
	sort.Slice(byIncl, func(i, j int) bool {
		if byIncl[i].InclSamples != byIncl[j].InclSamples {
			return byIncl[i].InclSamples > byIncl[j].InclSamples
		}
		return byIncl[i].SelfSamples > byIncl[j].SelfSamples
	})
	if len(byIncl) > topN {
		byIncl = byIncl[:topN]
	}
	attachSnippets(byIncl)
	summary.TopInclusive = byIncl

	// User hotspots sorted by BoundarySamples (then InclSamples)
	sort.Slice(userFrames, func(i, j int) bool {
		if userFrames[i].BoundarySamples != userFrames[j].BoundarySamples {
			return userFrames[i].BoundarySamples > userFrames[j].BoundarySamples
		}
		return userFrames[i].InclSamples > userFrames[j].InclSamples
	})
	if len(userFrames) > topN {
		userFrames = userFrames[:topN]
	}
	attachSnippets(userFrames)
	summary.UserHotspots = userFrames

	// Top files
	fileList := make([]FileHotspot, 0, len(files))
	for _, f := range files {
		fileList = append(fileList, FileHotspot{
			NormFile:    f.norm,
			OrigFile:    f.orig,
			Scope:       f.scope,
			SelfSamples: f.self,
			SelfPct:     100.0 * float64(f.self) / totalF,
			InclSamples: f.incl,
			InclPct:     100.0 * float64(f.incl) / totalF,
		})
	}
	sort.Slice(fileList, func(i, j int) bool {
		if fileList[i].InclSamples != fileList[j].InclSamples {
			return fileList[i].InclSamples > fileList[j].InclSamples
		}
		return fileList[i].SelfSamples > fileList[j].SelfSamples
	})
	if len(fileList) > topN {
		fileList = fileList[:topN]
	}
	summary.TopFiles = fileList

	// Top call paths
	pathList := make([]CallPathEntry, 0, len(paths))
	for p, c := range paths {
		pathList = append(pathList, CallPathEntry{
			Path:    p,
			Samples: c,
			Pct:     100.0 * float64(c) / totalF,
		})
	}
	sort.Slice(pathList, func(i, j int) bool {
		if pathList[i].Samples != pathList[j].Samples {
			return pathList[i].Samples > pathList[j].Samples
		}
		return pathList[i].Path < pathList[j].Path
	})
	if len(pathList) > min(10, topN) {
		pathList = pathList[:min(10, topN)]
	}
	summary.TopCallPaths = pathList
	summary.Dominators, summary.TopCallEdges = cg.computeDominators(min(12, topN))

	// Compact folded stacks sorted by sample weight descending, capped at top 500.
	if len(foldedMap) > 0 {
		type keyedStack struct {
			key   string
			entry FoldedStackEntry
		}
		klist := make([]keyedStack, 0, len(foldedMap))
		for k, v := range foldedMap {
			klist = append(klist, keyedStack{key: k, entry: *v})
		}
		sort.Slice(klist, func(i, j int) bool {
			if klist[i].entry.Samples != klist[j].entry.Samples {
				return klist[i].entry.Samples > klist[j].entry.Samples
			}
			return klist[i].key < klist[j].key
		})
		if len(klist) > maxFoldedStacks {
			klist = klist[:maxFoldedStacks]
		}
		folded := make([]FoldedStackEntry, len(klist))
		for i, ks := range klist {
			folded[i] = ks.entry
		}
		summary.FoldedStacks = folded
	}

	return summary
}

// parseFrame parses a Nix flamegraph frame like:
//
//	/path/to/file.nix:42:10:myFunc
//	/path/to/file.nix:42:10
//	«string»:1:38:f
//	primop:foldl'
func parseFrame(raw string, workDir string) FrameInfo {
	fi := FrameInfo{Raw: raw, Scope: "internal", Display: raw}
	if strings.HasPrefix(raw, "primop:") {
		fi.Name = raw
		return fi
	}
	if isRuntimePseudoPath(raw) {
		fi.Scope = "runtime"
		fi.Name = raw
		return fi
	}
	if !strings.Contains(raw, ":") {
		fi.Name = raw
		return fi
	}

	// Parse from the right: look for :line:col or :line:col:name
	parts := strings.Split(raw, ":")
	if len(parts) >= 3 {
		// Try matching ...:line:col:name (last 3 segments)
		if len(parts) >= 4 {
			if ln, err1 := strconv.Atoi(parts[len(parts)-3]); err1 == nil {
				if col, err2 := strconv.Atoi(parts[len(parts)-2]); err2 == nil {
					file := strings.Join(parts[:len(parts)-3], ":")
					name := parts[len(parts)-1]
					return buildFrameInfo(raw, file, ln, col, name, workDir)
				}
			}
		}
		// Try matching ...:line:col (last 2 segments)
		if ln, err1 := strconv.Atoi(parts[len(parts)-2]); err1 == nil {
			if col, err2 := strconv.Atoi(parts[len(parts)-1]); err2 == nil {
				file := strings.Join(parts[:len(parts)-2], ":")
				return buildFrameInfo(raw, file, ln, col, "", workDir)
			}
		}
	}
	return fi
}

func buildFrameInfo(raw, file string, line, col int, name, workDir string) FrameInfo {
	name = normalizeIetsFrameName(name)
	normFile, scope := normalizeFilePath(file, workDir)
	disp := fmt.Sprintf("%s:%d:%d", normFile, line, col)
	if name != "" {
		disp += ":" + name
	}
	return FrameInfo{
		Raw:      raw,
		File:     file,
		NormFile: normFile,
		Line:     line,
		Col:      col,
		Name:     name,
		Scope:    scope,
		Display:  disp,
	}
}

func isRuntimePseudoPath(p string) bool {
	return strings.HasPrefix(p, "«none»") ||
		strings.HasPrefix(p, "«unknown»") ||
		strings.HasPrefix(p, "«nix-internal»") ||
		strings.HasPrefix(p, "«derivation-internal»") ||
		strings.HasPrefix(p, "«importRaw»")
}

// normalizeFilePath converts `/nix/store/<hash>-<name>/sub/path` into `<name>/sub/path`,
// classifies Nix 2.35 virtual flake paths (`«github:...»/...`) and runtime pseudo-frames
// (`«none»`, `«nix-internal»`, `«derivation-internal»`), and relativizes user paths inside workDir.
func normalizeFilePath(path string, workDir string) (norm string, scope string) {
	if path == "" || strings.HasPrefix(path, "«string»") {
		return "<expr>", "expr"
	}
	if isRuntimePseudoPath(path) {
		return path, "runtime"
	}
	if strings.HasPrefix(path, "«") {
		if end := strings.Index(path, "»/"); end > 0 {
			inner := path[len("«"):end]
			subPath := path[end+len("»/"):]
			lowInner := strings.ToLower(inner)
			if strings.HasPrefix(lowInner, "github:nixos/nixpkgs") ||
				strings.HasPrefix(lowInner, "gitlab:nixos/nixpkgs") ||
				strings.HasPrefix(lowInner, "flake:nixpkgs") {
				return path, "nixpkgs"
			}
			if strings.HasPrefix(inner, "path:") && workDir != "" {
				localRoot := strings.TrimPrefix(inner, "path:")
				if filepath.Clean(localRoot) == filepath.Clean(workDir) {
					return subPath, "user"
				}
			}
			return path, "flake"
		}
		return path, "runtime"
	}
	if strings.HasPrefix(path, "/nix/store/") && workDir != "" {
		rest := path[len("/nix/store/"):]
		slash := strings.IndexByte(rest, '/')
		if slash > 33 && rest[32] == '-' {
			drvName := rest[33:slash]
			subPath := rest[slash+1:]
			if drvName == "source" && subPath != "" {
				candidate := filepath.Join(workDir, subPath)
				if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
					return subPath, "user"
				}
			}
		}
	}
	return report.NormalizeFilePathWithScope(path, workDir)
}

// collapseStackForLLM collapses consecutive identical frames and truncates deeply nested middle frames.
func collapseStackForLLM(frames []FrameInfo) string {
	type run struct {
		disp  string
		count int
	}
	var runs []run
	for _, f := range frames {
		if len(runs) > 0 && runs[len(runs)-1].disp == f.Display {
			runs[len(runs)-1].count++
		} else {
			runs = append(runs, run{disp: f.Display, count: 1})
		}
	}
	parts := make([]string, 0, len(runs))
	for _, r := range runs {
		if r.count > 1 {
			parts = append(parts, fmt.Sprintf("%s [x%d]", r.disp, r.count))
		} else {
			parts = append(parts, r.disp)
		}
	}
	// If path is still very deep (> 8 distinct frames), keep head 3 + "..." + tail 4.
	if len(parts) > 8 {
		compact := make([]string, 0, 8)
		compact = append(compact, parts[:3]...)
		compact = append(compact, fmt.Sprintf("... (%d frames) ...", len(parts)-7))
		compact = append(compact, parts[len(parts)-4:]...)
		parts = compact
	}
	return strings.Join(parts, " -> ")
}

func attachSnippets(entries []HotspotEntry) {
	fileCache := make(map[string][]string)
	for i := range entries {
		e := &entries[i]
		e.Snippet = lookupLineSnippet(e.File, e.Line, fileCache)
	}
}

func lookupLineSnippet(file string, line int, fileCache map[string][]string) string {
	return report.TruncateLine(report.ReadSourceLine(fileCache, file, line), 140)
}
