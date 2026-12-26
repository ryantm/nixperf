package closure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// DefaultOversizedEnvBytes is the default threshold (32 KiB) for flagging oversized
	// inline scripts/JSON baked into a derivation's ATerm env map.
	DefaultOversizedEnvBytes = 32 * 1024

	// DefaultTopN is the default number of top entries kept per ranked summary table.
	DefaultTopN = 15

	// maxHashFileBytes bounds disk hashing for inputSrc duplicate detection so giant
	// tarballs cannot stall analysis.
	maxHashFileBytes = 8 * 1024 * 1024

	// maxWalkEntries bounds directory walking for local inputSrc size calculation.
	maxWalkEntries = 100_000
)

// Options configures closure instantiation/loading and derivation DAG analysis.
type Options struct {
	Evaluator    string   // "nix" (default) or "iets"
	Expr         string   // Nix expression (-E / --expr)
	File         string   // Nix file path (e.g. default.nix)
	Attr         string   // Attribute path (-A / --attr)
	Installable  string   // Flake installable (e.g. .#default)
	DrvPaths     []string // Pre-existing .drv paths to inspect directly (skips eval)
	DumpDir      string   // Pre-existing directory of dumped .drv files (skips eval)
	ExtraNixArgs []string // Extra args passed to nix-instantiate / nix / iets
	WorkDir      string   // Working directory for evaluation
	Impure       bool     // Pass --impure to iets or nix
	SearchDirs   []string // Extra directories searched when resolving transitive .drv files

	OversizedEnvBytes int      // Threshold for oversized drv.env values (default 32 KiB)
	TopN              int      // Max ranked items in report summaries (default 15)
	ChangedSources    []string // Optional source patterns for SimulateBlastRadius
	SkipStoreSizes    bool     // Skip stat/walk/hash of local inputSrcs on disk
}

// OversizedEnv flags an unusually large derivation env variable baked into a `.drv` ATerm.
type OversizedEnv struct {
	DrvPath     string `json:"drv_path"`
	DrvName     string `json:"drv_name"`
	EnvKey      string `json:"env_key"`
	SizeBytes   int    `json:"size_bytes"`
	DrvRawBytes int    `json:"drv_raw_bytes"`
	Preview     string `json:"preview,omitempty"`
}

// DrvSizeEntry summarizes the ATerm footprint of one derivation.
type DrvSizeEntry struct {
	DrvPath   string `json:"drv_path"`
	DrvName   string `json:"drv_name"`
	RawBytes  int    `json:"raw_bytes"`
	EnvCount  int    `json:"env_count"`
	EnvBytes  int    `json:"env_bytes"`
	InputDrvs int    `json:"input_drvs"`
	InputSrcs int    `json:"input_srcs"`
}

// DuplicateContent flags identical non-trivial content duplicated across derivations or inputSrcs.
type DuplicateContent struct {
	Kind        string   `json:"kind"` // "passAsFile", "env", or "inputSrc"
	SHA256      string   `json:"sha256"`
	SizeBytes   int64    `json:"size_bytes"`
	Occurrences int      `json:"occurrences"`
	WastedBytes int64    `json:"wasted_bytes"`
	EnvKeys     []string `json:"env_keys,omitempty"`
	Paths       []string `json:"paths"`
	DrvNames    []string `json:"drv_names,omitempty"`
	Preview     string   `json:"preview,omitempty"`
}

// FanInNode captures a high fan-in choke-point derivation in the `.drv` DAG.
type FanInNode struct {
	DrvPath              string  `json:"drv_path"`
	DrvName              string  `json:"drv_name"`
	DirectDependents     int     `json:"direct_dependents"`
	TransitiveDependents int     `json:"transitive_dependents"`
	ImpactPct            float64 `json:"impact_pct"`
	DirectDeps           int     `json:"direct_deps"`
	Depth                int     `json:"depth"`
}

// InputSrcInfo captures size and dependency impact for a local/uncached `inputSrc`.
type InputSrcInfo struct {
	Path           string  `json:"path"`
	Name           string  `json:"name"`
	Readable       bool    `json:"readable"`
	IsDir          bool    `json:"is_dir,omitempty"`
	FileCount      int     `json:"file_count,omitempty"`
	SizeBytes      int64   `json:"size_bytes"`
	DirectDrvs     int     `json:"direct_drvs"`
	TransitiveDrvs int     `json:"transitive_drvs"`
	ImpactPct      float64 `json:"impact_pct"`
}

// SourceBlastRadius measures how many derivations are invalidated by modifying one `inputSrc`.
type SourceBlastRadius struct {
	SourcePath    string   `json:"source_path"`
	SourceName    string   `json:"source_name"`
	DirectCount   int      `json:"direct_count"`
	AffectedCount int      `json:"affected_count"`
	TotalDrvs     int      `json:"total_drvs"`
	ImpactPct     float64  `json:"impact_pct"`
	SizeBytes     int64    `json:"size_bytes,omitempty"`
	AffectedRoots []string `json:"affected_roots,omitempty"`
	DirectDrvs    []string `json:"direct_drvs,omitempty"`
	AffectedDrvs  []string `json:"affected_drvs,omitempty"`
	Summary       string   `json:"summary"`
}

// BlastRadiusReport holds exact reverse-reachability rebuild simulation results.
type BlastRadiusReport struct {
	ChangedPatterns       []string            `json:"changed_patterns,omitempty"`
	MatchedSources        []string            `json:"matched_sources,omitempty"`
	TotalDrvs             int                 `json:"total_drvs"`
	TotalInputSrcs        int                 `json:"total_input_srcs"`
	CombinedAffectedCount int                 `json:"combined_affected_count"`
	CombinedImpactPct     float64             `json:"combined_impact_pct"`
	CombinedAffectedDrvs  []string            `json:"combined_affected_drvs,omitempty"`
	AffectedRoots         []string            `json:"affected_roots,omitempty"`
	PerSource             []SourceBlastRadius `json:"per_source"`
}

// Diagnostic represents one actionable closure bloat or rebuild-hygiene finding.
type Diagnostic struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"` // "high", "medium", "low"
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Paths    []string `json:"paths,omitempty"`
}

// Summary aggregates top-level metrics for a closure analysis report.
type Summary struct {
	TotalDrvs           int   `json:"total_drvs"`
	TotalEdges          int   `json:"total_edges"`
	TotalInputSrcs      int   `json:"total_input_srcs"`
	ReadableInputSrcs   int   `json:"readable_input_srcs"`
	TotalInputSrcBytes  int64 `json:"total_input_src_bytes"`
	TotalDrvRawBytes    int64 `json:"total_drv_raw_bytes"`
	ContentAddressedDrv int   `json:"content_addressed_drvs"`
	FixedOutputDrvs     int   `json:"fixed_output_drvs"`
	MissingDrvs         int   `json:"missing_drvs"`
	CriticalPathDepth   int   `json:"critical_path_depth"`
	OversizedEnvCount   int   `json:"oversized_env_count"`
	OversizedEnvBytes   int64 `json:"oversized_env_bytes"`
	DuplicateCount      int   `json:"duplicate_count"`
	DuplicateWasteBytes int64 `json:"duplicate_waste_bytes"`
}

// Report is the complete output of derivation closure inspection and bloat/blast-radius analysis.
type Report struct {
	SchemaVersion      string              `json:"schema_version"`
	Timestamp          string              `json:"timestamp"`
	Evaluator          string              `json:"evaluator"`
	Command            []string            `json:"command,omitempty"`
	DurationMs         float64             `json:"duration_ms"`
	OversizedEnvThresh int                 `json:"oversized_env_threshold_bytes"`
	Summary            Summary             `json:"summary"`
	Graph              *DrvGraph           `json:"graph"`
	CriticalPath       []string            `json:"critical_path,omitempty"`
	CriticalPathNames  []string            `json:"critical_path_names,omitempty"`
	HighFanIn          []FanInNode         `json:"high_fan_in,omitempty"`
	OversizedEnvs      []OversizedEnv      `json:"oversized_envs,omitempty"`
	LargestDrvs        []DrvSizeEntry      `json:"largest_drvs,omitempty"`
	DuplicateContents  []DuplicateContent  `json:"duplicate_contents,omitempty"`
	HeavyInputSrcs     []InputSrcInfo      `json:"heavy_input_srcs,omitempty"`
	TopBlastRadius     []SourceBlastRadius `json:"top_blast_radius,omitempty"`
	Simulation         *BlastRadiusReport  `json:"simulation,omitempty"`
	Diagnostics        []Diagnostic        `json:"diagnostics,omitempty"`
}

// Inspect evaluates a Nix expression/file/installable (via `nix-instantiate` / `nix path-info`
// or `iets eval --dump-drvs`) or loads pre-existing `.drv` paths/dump dirs, then runs full
// closure bloat and rebuild blast-radius analysis.
func Inspect(ctx context.Context, opts Options) (*Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()

	var (
		g         *DrvGraph
		cmdLine   []string
		evaluator string
		err       error
	)

	switch {
	case opts.DumpDir != "":
		evaluator = "dump-dir"
		g, err = LoadDumpDir(opts.DumpDir, opts.SearchDirs...)
		if err != nil {
			return nil, err
		}
	case len(opts.DrvPaths) > 0:
		evaluator = "drv-files"
		g, err = LoadClosure(opts.DrvPaths, opts.SearchDirs...)
		if err != nil {
			return nil, err
		}
	default:
		evaluator = strings.ToLower(strings.TrimSpace(opts.Evaluator))
		if evaluator == "" {
			evaluator = "nix"
		}
		switch evaluator {
		case "nix":
			g, cmdLine, err = inspectWithNix(ctx, opts)
		case "iets":
			g, cmdLine, err = inspectWithIets(ctx, opts)
		default:
			return nil, fmt.Errorf("unsupported evaluator %q (want \"nix\" or \"iets\")", opts.Evaluator)
		}
		if err != nil {
			return nil, err
		}
	}

	rep := Analyze(g, opts)
	rep.Evaluator = evaluator
	rep.Command = cmdLine
	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func inspectWithNix(ctx context.Context, opts Options) (*DrvGraph, []string, error) {
	var bin string
	var args []string

	if opts.Installable != "" && opts.Expr == "" && opts.File == "" {
		bin = "nix"
		args = []string{"path-info", "--derivation"}
		if opts.Impure {
			args = append(args, "--impure")
		}
		args = append(args, opts.ExtraNixArgs...)
		args = append(args, opts.Installable)
	} else {
		bin = "nix-instantiate"
		if opts.Expr != "" {
			args = append(args, "--expr", opts.Expr)
		}
		if opts.Attr != "" {
			args = append(args, "-A", opts.Attr)
		}
		args = append(args, opts.ExtraNixArgs...)
		if opts.File != "" {
			args = append(args, opts.File)
		}
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = opts.WorkDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, append([]string{bin}, args...), fmt.Errorf("%s failed: %s", bin, msg)
	}

	var roots []string
	for _, line := range strings.Split(stdout.String(), "\n") {
		clean := StripDrvOutputSuffix(line)
		if clean != "" && strings.HasSuffix(clean, ".drv") {
			roots = append(roots, clean)
		}
	}
	if len(roots) == 0 {
		return nil, append([]string{bin}, args...), fmt.Errorf("%s produced no .drv paths (stdout: %q)", bin, strings.TrimSpace(stdout.String()))
	}

	g, err := LoadClosure(roots, opts.SearchDirs...)
	if err != nil {
		return nil, append([]string{bin}, args...), err
	}
	return g, append([]string{bin}, args...), nil
}

func inspectWithIets(ctx context.Context, opts Options) (*DrvGraph, []string, error) {
	tmpDir, err := os.MkdirTemp("", "nixperf-closure-iets-*")
	if err != nil {
		return nil, nil, fmt.Errorf("create temp dir for iets --dump-drvs: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	args := []string{"eval", "--dump-drvs", tmpDir, "--strict"}
	if opts.Impure {
		args = append(args, "--impure")
	}
	if opts.Expr != "" {
		args = append(args, "-E", opts.Expr)
	}
	if opts.File != "" {
		args = append(args, "-f", opts.File)
	}
	if opts.Attr != "" {
		args = append(args, "-A", opts.Attr)
	}
	args = append(args, opts.ExtraNixArgs...)
	if opts.Installable != "" {
		args = append(args, opts.Installable)
	}

	cmd := exec.CommandContext(ctx, "iets", args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(), "IETS_PROGRESS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, append([]string{"iets"}, args...), fmt.Errorf("iets eval failed: %s", msg)
	}

	g, err := LoadDumpDir(tmpDir, opts.SearchDirs...)
	if err != nil {
		return nil, append([]string{"iets"}, args...), err
	}
	if g.TotalDrvs == 0 {
		return nil, append([]string{"iets"}, args...), fmt.Errorf("iets eval dumped no .drv files into temp dir (ensure expression evaluates to a derivation)")
	}
	return g, append([]string{"iets"}, args...), nil
}

// Analyze inspects a parsed DrvGraph for ATerm env bloat, duplicate content, critical-path
// depth, high fan-in nodes, heavy local inputSrcs, and rebuild blast-radius impact.
func Analyze(g *DrvGraph, opts Options) *Report {
	thresh := opts.OversizedEnvBytes
	if thresh <= 0 {
		thresh = DefaultOversizedEnvBytes
	}
	topN := opts.TopN
	if topN <= 0 {
		topN = DefaultTopN
	}
	if g == nil {
		g = &DrvGraph{Nodes: make(map[string]*Derivation)}
	}

	rep := &Report{
		SchemaVersion:      "1",
		Timestamp:          time.Now().UTC().Format(time.RFC3339),
		OversizedEnvThresh: thresh,
		Graph:              g,
	}

	totalDrvs := len(g.Nodes)
	nodePaths := sortedNodePaths(g)

	// Build forward and reverse adjacency lists restricted to present graph nodes.
	fwdAdj := make(map[string][]string, totalDrvs)
	revAdj := make(map[string][]string, totalDrvs)
	var caCount, fodCount int

	for _, p := range nodePaths {
		drv := g.Nodes[p]
		if drv.IsContentAddressed() {
			caCount++
		}
		if drv.IsFixedOutput() {
			fodCount++
		}
		depKeys := make([]string, 0, len(drv.InputDrvs))
		for dep := range drv.InputDrvs {
			if _, ok := g.Nodes[dep]; ok {
				depKeys = append(depKeys, dep)
			}
		}
		sort.Strings(depKeys)
		fwdAdj[p] = depKeys
		for _, dep := range depKeys {
			revAdj[dep] = append(revAdj[dep], p)
		}
	}
	for dep := range revAdj {
		sort.Strings(revAdj[dep])
	}

	// 1. Critical-path depth (cycle-safe memoized DFS).
	depths, critPath := computeCriticalPath(nodePaths, fwdAdj)
	critNames := make([]string, len(critPath))
	for i, p := range critPath {
		critNames[i] = g.Nodes[p].ShortName()
	}
	rep.CriticalPath = critPath
	rep.CriticalPathNames = critNames

	// 2. High fan-in & transitive dependent impact per derivation.
	fanIn := make([]FanInNode, 0, totalDrvs)
	for _, p := range nodePaths {
		directDeps := len(fwdAdj[p])
		directDependents := len(revAdj[p])
		transDependents := countReverseReachable(p, revAdj) - 1 // exclude self
		if transDependents < 0 {
			transDependents = 0
		}
		var pct float64
		if totalDrvs > 0 {
			pct = float64(transDependents) / float64(totalDrvs) * 100.0
		}
		fanIn = append(fanIn, FanInNode{
			DrvPath:              p,
			DrvName:              g.Nodes[p].ShortName(),
			DirectDependents:     directDependents,
			TransitiveDependents: transDependents,
			ImpactPct:            pct,
			DirectDeps:           directDeps,
			Depth:                depths[p],
		})
	}
	sort.Slice(fanIn, func(i, j int) bool {
		if fanIn[i].DirectDependents != fanIn[j].DirectDependents {
			return fanIn[i].DirectDependents > fanIn[j].DirectDependents
		}
		if fanIn[i].TransitiveDependents != fanIn[j].TransitiveDependents {
			return fanIn[i].TransitiveDependents > fanIn[j].TransitiveDependents
		}
		return fanIn[i].DrvPath < fanIn[j].DrvPath
	})
	// Only keep nodes that actually have dependents (fan-in > 0).
	var nonZeroFanIn []FanInNode
	for _, fn := range fanIn {
		if fn.DirectDependents > 0 {
			nonZeroFanIn = append(nonZeroFanIn, fn)
		}
	}
	if len(nonZeroFanIn) > topN {
		nonZeroFanIn = nonZeroFanIn[:topN]
	}
	rep.HighFanIn = nonZeroFanIn

	// 3. Oversized drv.env variables & largest .drv ATerms.
	var oversized []OversizedEnv
	var oversizedTotalBytes int64
	largestDrvs := make([]DrvSizeEntry, 0, totalDrvs)

	for _, p := range nodePaths {
		drv := g.Nodes[p]
		envBytes := 0
		envKeys := make([]string, 0, len(drv.Env))
		for k := range drv.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			v := drv.Env[k]
			envBytes += len(k) + len(v)
			if len(v) >= thresh {
				oversizedTotalBytes += int64(len(v))
				oversized = append(oversized, OversizedEnv{
					DrvPath:     p,
					DrvName:     drv.ShortName(),
					EnvKey:      k,
					SizeBytes:   len(v),
					DrvRawBytes: drv.RawSize,
					Preview:     compactPreview(v, 140),
				})
			}
		}
		largestDrvs = append(largestDrvs, DrvSizeEntry{
			DrvPath:   p,
			DrvName:   drv.ShortName(),
			RawBytes:  drv.RawSize,
			EnvCount:  len(drv.Env),
			EnvBytes:  envBytes,
			InputDrvs: len(drv.InputDrvs),
			InputSrcs: len(drv.InputSrcs),
		})
	}
	sort.Slice(oversized, func(i, j int) bool {
		if oversized[i].SizeBytes != oversized[j].SizeBytes {
			return oversized[i].SizeBytes > oversized[j].SizeBytes
		}
		if oversized[i].DrvPath != oversized[j].DrvPath {
			return oversized[i].DrvPath < oversized[j].DrvPath
		}
		return oversized[i].EnvKey < oversized[j].EnvKey
	})
	sort.Slice(largestDrvs, func(i, j int) bool {
		if largestDrvs[i].RawBytes != largestDrvs[j].RawBytes {
			return largestDrvs[i].RawBytes > largestDrvs[j].RawBytes
		}
		return largestDrvs[i].DrvPath < largestDrvs[j].DrvPath
	})
	if len(largestDrvs) > topN {
		largestDrvs = largestDrvs[:topN]
	}
	rep.OversizedEnvs = oversized
	rep.LargestDrvs = largestDrvs

	// 4. Local inputSrc sizes & duplicate inputSrc / env / passAsFile content.
	srcSizes := make(map[string]inputSrcDiskStat)
	var totalSrcBytes int64
	readableSrcs := 0

	allSrcs := collectAllInputSrcs(g, nodePaths)
	for _, src := range allSrcs {
		if opts.SkipStoreSizes {
			continue
		}
		st := inspectInputSrcDisk(src)
		srcSizes[src] = st
		if st.readable {
			readableSrcs++
			totalSrcBytes += st.sizeBytes
		}
	}

	duplicates := detectDuplicateContent(g, nodePaths, allSrcs, srcSizes)
	var dupWaste int64
	for _, d := range duplicates {
		dupWaste += d.WastedBytes
	}
	rep.DuplicateContents = duplicates

	// 5. Full reverse-index blast-radius across ALL inputSrcs.
	fullBlast := simulateBlastRadiusWithGraph(g, nodePaths, revAdj, nil, srcSizes)
	topBlast := fullBlast.PerSource
	if len(topBlast) > topN {
		topBlast = append([]SourceBlastRadius(nil), topBlast[:topN]...)
	}
	rep.TopBlastRadius = topBlast

	// Build HeavyInputSrcs combining disk stats with exact blast-radius counts.
	blastBySrc := make(map[string]SourceBlastRadius, len(fullBlast.PerSource))
	for _, br := range fullBlast.PerSource {
		blastBySrc[br.SourcePath] = br
	}
	heavySrcs := make([]InputSrcInfo, 0, len(allSrcs))
	for _, src := range allSrcs {
		st := srcSizes[src]
		br := blastBySrc[src]
		heavySrcs = append(heavySrcs, InputSrcInfo{
			Path:           src,
			Name:           StoreBasename(src),
			Readable:       st.readable,
			IsDir:          st.isDir,
			FileCount:      st.fileCount,
			SizeBytes:      st.sizeBytes,
			DirectDrvs:     br.DirectCount,
			TransitiveDrvs: br.AffectedCount,
			ImpactPct:      br.ImpactPct,
		})
	}
	sort.Slice(heavySrcs, func(i, j int) bool {
		if heavySrcs[i].SizeBytes != heavySrcs[j].SizeBytes {
			return heavySrcs[i].SizeBytes > heavySrcs[j].SizeBytes
		}
		if heavySrcs[i].TransitiveDrvs != heavySrcs[j].TransitiveDrvs {
			return heavySrcs[i].TransitiveDrvs > heavySrcs[j].TransitiveDrvs
		}
		return heavySrcs[i].Path < heavySrcs[j].Path
	})
	if len(heavySrcs) > topN {
		heavySrcs = heavySrcs[:topN]
	}
	rep.HeavyInputSrcs = heavySrcs

	// 6. Optional targeted blast-radius simulation.
	if len(opts.ChangedSources) > 0 {
		rep.Simulation = simulateBlastRadiusWithGraph(g, nodePaths, revAdj, opts.ChangedSources, srcSizes)
	}

	// 7. Summary & diagnostics.
	rep.Summary = Summary{
		TotalDrvs:           totalDrvs,
		TotalEdges:          len(g.Edges),
		TotalInputSrcs:      g.TotalInputSrcs,
		ReadableInputSrcs:   readableSrcs,
		TotalInputSrcBytes:  totalSrcBytes,
		TotalDrvRawBytes:    g.TotalRawBytes,
		ContentAddressedDrv: caCount,
		FixedOutputDrvs:     fodCount,
		MissingDrvs:         len(g.MissingDrvs),
		CriticalPathDepth:   len(critPath),
		OversizedEnvCount:   len(oversized),
		OversizedEnvBytes:   oversizedTotalBytes,
		DuplicateCount:      len(duplicates),
		DuplicateWasteBytes: dupWaste,
	}
	rep.Diagnostics = buildDiagnostics(rep)
	return rep
}

// SimulateBlastRadius computes exact reverse-reachable transitive dependent derivations
// for every matched `inputSrc` (or for ALL `inputSrcs` in the `.drv` DAG when changedSrcPatterns
// is empty), plus the deduplicated combined rebuild impact across all matched sources.
func SimulateBlastRadius(g *DrvGraph, changedSrcPatterns []string) *BlastRadiusReport {
	if g == nil {
		return &BlastRadiusReport{
			ChangedPatterns: append([]string(nil), changedSrcPatterns...),
		}
	}
	nodePaths := sortedNodePaths(g)
	revAdj := make(map[string][]string, len(g.Nodes))
	for _, p := range nodePaths {
		drv := g.Nodes[p]
		for dep := range drv.InputDrvs {
			if _, ok := g.Nodes[dep]; ok {
				revAdj[dep] = append(revAdj[dep], p)
			}
		}
	}
	for dep := range revAdj {
		sort.Strings(revAdj[dep])
	}
	return simulateBlastRadiusWithGraph(g, nodePaths, revAdj, changedSrcPatterns, nil)
}

func simulateBlastRadiusWithGraph(
	g *DrvGraph,
	nodePaths []string,
	revAdj map[string][]string,
	changedSrcPatterns []string,
	srcSizes map[string]inputSrcDiskStat,
) *BlastRadiusReport {
	totalDrvs := len(g.Nodes)

	// Map each inputSrc -> direct derivations using it.
	srcToDirect := make(map[string][]string)
	for _, p := range nodePaths {
		drv := g.Nodes[p]
		seenInDrv := make(map[string]bool, len(drv.InputSrcs))
		for _, src := range drv.InputSrcs {
			if seenInDrv[src] {
				continue
			}
			seenInDrv[src] = true
			srcToDirect[src] = append(srcToDirect[src], p)
		}
	}

	allSrcs := make([]string, 0, len(srcToDirect))
	for src := range srcToDirect {
		allSrcs = append(allSrcs, src)
	}
	sort.Strings(allSrcs)

	// Filter sources if patterns were given.
	var selectedSrcs []string
	if len(changedSrcPatterns) == 0 {
		selectedSrcs = allSrcs
	} else {
		for _, src := range allSrcs {
			if matchesAnySourcePattern(src, changedSrcPatterns) {
				selectedSrcs = append(selectedSrcs, src)
			}
		}
	}

	rootSet := make(map[string]bool, len(g.Roots))
	for _, r := range g.Roots {
		rootSet[r] = true
	}

	perSource := make([]SourceBlastRadius, 0, len(selectedSrcs))
	combinedSet := make(map[string]bool)
	combinedRootsSet := make(map[string]bool)

	for _, src := range selectedSrcs {
		direct := srcToDirect[src]
		affected := reverseReachableFromSet(direct, revAdj)
		var affectedRoots []string
		for _, d := range affected {
			combinedSet[d] = true
			if rootSet[d] {
				affectedRoots = append(affectedRoots, d)
				combinedRootsSet[d] = true
			}
		}
		sort.Strings(affectedRoots)

		var pct float64
		if totalDrvs > 0 {
			pct = float64(len(affected)) / float64(totalDrvs) * 100.0
		}
		name := StoreBasename(src)
		var sizeBytes int64
		if st, ok := srcSizes[src]; ok {
			sizeBytes = st.sizeBytes
		}
		summary := fmt.Sprintf("Touching `%s` invalidates %d / %d derivations (%.1f%% of the entire closure!)",
			name, len(affected), totalDrvs, pct)

		perSource = append(perSource, SourceBlastRadius{
			SourcePath:    src,
			SourceName:    name,
			DirectCount:   len(direct),
			AffectedCount: len(affected),
			TotalDrvs:     totalDrvs,
			ImpactPct:     pct,
			SizeBytes:     sizeBytes,
			AffectedRoots: affectedRoots,
			DirectDrvs:    append([]string(nil), direct...),
			AffectedDrvs:  affected,
			Summary:       summary,
		})
	}

	sort.Slice(perSource, func(i, j int) bool {
		if perSource[i].AffectedCount != perSource[j].AffectedCount {
			return perSource[i].AffectedCount > perSource[j].AffectedCount
		}
		if perSource[i].DirectCount != perSource[j].DirectCount {
			return perSource[i].DirectCount > perSource[j].DirectCount
		}
		if perSource[i].SizeBytes != perSource[j].SizeBytes {
			return perSource[i].SizeBytes > perSource[j].SizeBytes
		}
		return perSource[i].SourcePath < perSource[j].SourcePath
	})

	combinedDrvs := make([]string, 0, len(combinedSet))
	for d := range combinedSet {
		combinedDrvs = append(combinedDrvs, d)
	}
	sort.Strings(combinedDrvs)

	combinedRoots := make([]string, 0, len(combinedRootsSet))
	for r := range combinedRootsSet {
		combinedRoots = append(combinedRoots, r)
	}
	sort.Strings(combinedRoots)

	var combinedPct float64
	if totalDrvs > 0 {
		combinedPct = float64(len(combinedDrvs)) / float64(totalDrvs) * 100.0
	}

	return &BlastRadiusReport{
		ChangedPatterns:       append([]string(nil), changedSrcPatterns...),
		MatchedSources:        selectedSrcs,
		TotalDrvs:             totalDrvs,
		TotalInputSrcs:        len(allSrcs),
		CombinedAffectedCount: len(combinedDrvs),
		CombinedImpactPct:     combinedPct,
		CombinedAffectedDrvs:  combinedDrvs,
		AffectedRoots:         combinedRoots,
		PerSource:             perSource,
	}
}

func matchesAnySourcePattern(src string, patterns []string) bool {
	base := filepath.Base(src)
	short := StoreBasename(src)
	for _, rawPat := range patterns {
		pat := strings.TrimSpace(rawPat)
		if pat == "" {
			continue
		}
		if src == pat || base == pat || short == pat {
			return true
		}
		if ok, _ := filepath.Match(pat, src); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, base); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, short); ok {
			return true
		}
		if strings.Contains(src, pat) {
			return true
		}
	}
	return false
}

func sortedNodePaths(g *DrvGraph) []string {
	paths := make([]string, 0, len(g.Nodes))
	for p := range g.Nodes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

func collectAllInputSrcs(g *DrvGraph, nodePaths []string) []string {
	seen := make(map[string]struct{})
	for _, p := range nodePaths {
		for _, src := range g.Nodes[p].InputSrcs {
			seen[src] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// computeCriticalPath computes the longest acyclic dependency chain length for every node
// and returns the deepest path from root to leaf. Cycle-safe via explicit visiting states.
func computeCriticalPath(nodePaths []string, fwdAdj map[string][]string) (map[string]int, []string) {
	memo := make(map[string]int, len(nodePaths))
	nextNode := make(map[string]string, len(nodePaths))
	state := make(map[string]uint8, len(nodePaths)) // 0=unvisited, 1=visiting, 2=done

	var dfs func(u string) int
	dfs = func(u string) int {
		if state[u] == 2 {
			return memo[u]
		}
		if state[u] == 1 {
			// Cycle edge in malformed/synthetic graph: break cleanly.
			return 0
		}
		state[u] = 1
		bestChildDepth := 0
		bestChild := ""
		for _, v := range fwdAdj[u] {
			if state[v] == 1 {
				continue
			}
			d := dfs(v)
			if d > bestChildDepth || (d == bestChildDepth && bestChild != "" && v < bestChild) {
				bestChildDepth = d
				bestChild = v
			}
		}
		state[u] = 2
		memo[u] = 1 + bestChildDepth
		if bestChild != "" {
			nextNode[u] = bestChild
		}
		return memo[u]
	}

	bestStart := ""
	bestDepth := 0
	for _, p := range nodePaths {
		d := dfs(p)
		if d > bestDepth || (d == bestDepth && bestStart != "" && p < bestStart) {
			bestDepth = d
			bestStart = p
		}
	}

	var path []string
	seen := make(map[string]bool, bestDepth)
	for cur := bestStart; cur != "" && !seen[cur]; cur = nextNode[cur] {
		seen[cur] = true
		path = append(path, cur)
	}
	return memo, path
}

func countReverseReachable(start string, revAdj map[string][]string) int {
	visited := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range revAdj[cur] {
			if !visited[parent] {
				visited[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	return len(visited)
}

func reverseReachableFromSet(starts []string, revAdj map[string][]string) []string {
	visited := make(map[string]bool, len(starts))
	queue := make([]string, 0, len(starts))
	for _, s := range starts {
		if !visited[s] {
			visited[s] = true
			queue = append(queue, s)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range revAdj[cur] {
			if !visited[parent] {
				visited[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	out := make([]string, 0, len(visited))
	for p := range visited {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

type inputSrcDiskStat struct {
	readable  bool
	isDir     bool
	fileCount int
	sizeBytes int64
	sha256Hex string
	preview   string
}

func inspectInputSrcDisk(path string) inputSrcDiskStat {
	info, err := os.Lstat(path)
	if err != nil {
		return inputSrcDiskStat{}
	}
	if !info.IsDir() {
		st := inputSrcDiskStat{
			readable:  true,
			isDir:     false,
			fileCount: 1,
			sizeBytes: info.Size(),
		}
		if info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= maxHashFileBytes {
			if sum, prev, err := hashFileWithPreview(path); err == nil {
				st.sha256Hex = sum
				st.preview = prev
			}
		}
		return st
	}

	var totalSize int64
	var files int
	visited := 0
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		visited++
		if visited > maxWalkEntries {
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		files++
		totalSize += fi.Size()
		return nil
	})
	return inputSrcDiskStat{
		readable:  true,
		isDir:     true,
		fileCount: files,
		sizeBytes: totalSize,
	}
}

func hashFileWithPreview(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	h := sha256.New()
	var head [256]byte
	n, readErr := f.Read(head[:])
	if n > 0 {
		_, _ = h.Write(head[:n])
	}
	if readErr != nil && readErr != io.EOF {
		return "", "", readErr
	}
	if readErr != io.EOF {
		if _, err := io.Copy(h, f); err != nil {
			return "", "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), compactPreview(string(head[:n]), 120), nil
}

// contentBearingEnvKeys are derivation env keys commonly holding inline scripts or writeText payloads.
var contentBearingEnvKeys = map[string]bool{
	"text":           true,
	"buildCommand":   true,
	"buildPhase":     true,
	"installPhase":   true,
	"configurePhase": true,
	"checkPhase":     true,
	"patchPhase":     true,
	"postInstall":    true,
	"preBuild":       true,
	"script":         true,
	"__json":         true,
}

// ignoredDupEnvKeys are standard boilerplate env keys that naturally match across derivations.
var ignoredDupEnvKeys = map[string]bool{
	"system":                true,
	"out":                   true,
	"outputs":               true,
	"name":                  true,
	"pname":                 true,
	"version":               true,
	"PATH":                  true,
	"stdenv":                true,
	"shell":                 true,
	"passAsFile":            true,
	"__structuredAttrs":     true,
	"preferLocalBuild":      true,
	"allowSubstitutes":      true,
	"outputHashMode":        true,
	"outputHashAlgo":        true,
	"outputHash":            true,
	"nativeBuildInputs":     true,
	"buildInputs":           true,
	"propagatedBuildInputs": true,
	"depsBuildBuild":        true,
	"depsBuildTarget":       true,
	"depsHostHost":          true,
	"depsTargetTarget":      true,
}

func detectDuplicateContent(
	g *DrvGraph,
	nodePaths []string,
	allSrcs []string,
	srcSizes map[string]inputSrcDiskStat,
) []DuplicateContent {
	type envDupBucket struct {
		kind     string
		size     int64
		preview  string
		envKeys  map[string]bool
		drvPaths []string
		drvNames []string
		seenDrv  map[string]bool
	}
	envBuckets := make(map[string]*envDupBucket)

	for _, p := range nodePaths {
		drv := g.Nodes[p]
		passAsFileSet := make(map[string]bool)
		for _, tok := range strings.Fields(drv.Env["passAsFile"]) {
			passAsFileSet[tok] = true
		}

		envKeys := make([]string, 0, len(drv.Env))
		for k := range drv.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)

		for _, k := range envKeys {
			if ignoredDupEnvKeys[k] {
				continue
			}
			v := drv.Env[k]
			isPass := passAsFileSet[k]
			isContentKey := contentBearingEnvKeys[k] || (k == "builder" && !strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "builtin:"))
			if isPass || isContentKey {
				if len(v) < 32 {
					continue
				}
			} else {
				// For arbitrary env vars, require >= 256 bytes and skip plain store-path lists.
				if len(v) < 256 || isPureStorePathList(v) {
					continue
				}
			}

			sum := sha256.Sum256([]byte(v))
			hexSum := hex.EncodeToString(sum[:])
			b, ok := envBuckets[hexSum]
			if !ok {
				kind := "env"
				if isPass {
					kind = "passAsFile"
				}
				b = &envDupBucket{
					kind:    kind,
					size:    int64(len(v)),
					preview: compactPreview(v, 120),
					envKeys: make(map[string]bool),
					seenDrv: make(map[string]bool),
				}
				envBuckets[hexSum] = b
			} else if isPass {
				b.kind = "passAsFile"
			}
			b.envKeys[k] = true
			if !b.seenDrv[p] {
				b.seenDrv[p] = true
				b.drvPaths = append(b.drvPaths, p)
				b.drvNames = append(b.drvNames, drv.ShortName())
			}
		}
	}

	var out []DuplicateContent
	for hexSum, b := range envBuckets {
		if len(b.drvPaths) < 2 {
			continue
		}
		keys := make([]string, 0, len(b.envKeys))
		for k := range b.envKeys {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out = append(out, DuplicateContent{
			Kind:        b.kind,
			SHA256:      hexSum[:16],
			SizeBytes:   b.size,
			Occurrences: len(b.drvPaths),
			WastedBytes: b.size * int64(len(b.drvPaths)-1),
			EnvKeys:     keys,
			Paths:       b.drvPaths,
			DrvNames:    b.drvNames,
			Preview:     b.preview,
		})
	}

	// Detect identical file contents across distinct local inputSrcs.
	type srcDupBucket struct {
		size    int64
		preview string
		paths   []string
	}
	srcBuckets := make(map[string]*srcDupBucket)
	for _, src := range allSrcs {
		st, ok := srcSizes[src]
		if !ok || !st.readable || st.isDir || st.sha256Hex == "" {
			continue
		}
		b, ok := srcBuckets[st.sha256Hex]
		if !ok {
			b = &srcDupBucket{
				size:    st.sizeBytes,
				preview: st.preview,
			}
			srcBuckets[st.sha256Hex] = b
		}
		b.paths = append(b.paths, src)
	}
	for hexSum, b := range srcBuckets {
		if len(b.paths) < 2 {
			continue
		}
		sort.Strings(b.paths)
		out = append(out, DuplicateContent{
			Kind:        "inputSrc",
			SHA256:      hexSum[:16],
			SizeBytes:   b.size,
			Occurrences: len(b.paths),
			WastedBytes: b.size * int64(len(b.paths)-1),
			Paths:       b.paths,
			Preview:     b.preview,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].WastedBytes != out[j].WastedBytes {
			return out[i].WastedBytes > out[j].WastedBytes
		}
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		return out[i].SHA256 < out[j].SHA256
	})
	return out
}

func isPureStorePathList(v string) bool {
	fields := strings.Fields(v)
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if !strings.HasPrefix(f, "/nix/store/") {
			return false
		}
	}
	return true
}

func compactPreview(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	b.Grow(min(len(s), maxLen+3))
	prevSpace := false
	for i := 0; i < len(s) && b.Len() < maxLen; i++ {
		c := s[i]
		if c == '\n' || c == '\r' || c == '\t' || c == ' ' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if c < 0x20 || c == 0x7f {
			b.WriteByte('.')
			prevSpace = false
			continue
		}
		b.WriteByte(c)
		prevSpace = false
	}
	res := strings.TrimSpace(b.String())
	if len(s) > maxLen {
		res += "..."
	}
	return res
}

func buildDiagnostics(rep *Report) []Diagnostic {
	var diags []Diagnostic

	if len(rep.OversizedEnvs) > 0 {
		top := rep.OversizedEnvs[0]
		sev := "medium"
		if top.SizeBytes >= 128*1024 || len(rep.OversizedEnvs) >= 5 {
			sev = "high"
		}
		paths := make([]string, 0, min(5, len(rep.OversizedEnvs)))
		for i := 0; i < len(rep.OversizedEnvs) && i < 5; i++ {
			paths = append(paths, fmt.Sprintf("%s (%s)", rep.OversizedEnvs[i].DrvName, rep.OversizedEnvs[i].EnvKey))
		}
		diags = append(diags, Diagnostic{
			Code:     "DRV001",
			Severity: sev,
			Title:    fmt.Sprintf("%d oversized drv.env variable(s) >= %s", len(rep.OversizedEnvs), humanBytes(int64(rep.OversizedEnvThresh))),
			Detail:   fmt.Sprintf("Largest is %s.%s (%s); baking large inline scripts/JSON into .drv ATerms bloats the Nix store DB and daemon RPCs. Move payload to a store file or builtins.toFile/writeText.", top.DrvName, top.EnvKey, humanBytes(int64(top.SizeBytes))),
			Paths:    paths,
		})
	}

	if len(rep.DuplicateContents) > 0 {
		top := rep.DuplicateContents[0]
		sev := "low"
		if rep.Summary.DuplicateWasteBytes >= 32*1024 || top.Occurrences >= 5 {
			sev = "medium"
		}
		diags = append(diags, Diagnostic{
			Code:     "DRV002",
			Severity: sev,
			Title:    fmt.Sprintf("%d duplicate content group(s) wasting %s across closure", len(rep.DuplicateContents), humanBytes(rep.Summary.DuplicateWasteBytes)),
			Detail:   fmt.Sprintf("Top duplicate (%s, %s x %d) repeats identical bytes across multiple derivations/sources. Deduplicate via a shared store derivation or single path reference.", top.Kind, humanBytes(top.SizeBytes), top.Occurrences),
			Paths:    top.Paths[:min(5, len(top.Paths))],
		})
	}

	if len(rep.TopBlastRadius) > 0 && rep.Summary.TotalDrvs >= 3 {
		top := rep.TopBlastRadius[0]
		if top.ImpactPct >= 50.0 {
			sev := "medium"
			if top.ImpactPct >= 80.0 && top.AffectedCount >= 5 {
				sev = "high"
			}
			diags = append(diags, Diagnostic{
				Code:     "DRV003",
				Severity: sev,
				Title:    fmt.Sprintf("High rebuild blast-radius source `%s` (%.1f%% of closure)", top.SourceName, top.ImpactPct),
				Detail:   top.Summary + " Narrow source filtering (lib.fileset / cleanSource) so unrelated edits do not trigger mass rebuilds.",
				Paths:    []string{top.SourcePath},
			})
		}
	}

	if len(rep.HeavyInputSrcs) > 0 && rep.HeavyInputSrcs[0].SizeBytes >= 10*1024*1024 {
		top := rep.HeavyInputSrcs[0]
		sev := "medium"
		if top.SizeBytes >= 50*1024*1024 {
			sev = "high"
		}
		diags = append(diags, Diagnostic{
			Code:     "DRV004",
			Severity: sev,
			Title:    fmt.Sprintf("Heavy local inputSrc `%s` (%s)", top.Name, humanBytes(top.SizeBytes)),
			Detail:   fmt.Sprintf("Store source `%s` occupies %s (%d files) and feeds %d transitive derivation(s). Exclude build artifacts/docs/tests via lib.fileset.", top.Name, humanBytes(top.SizeBytes), top.FileCount, top.TransitiveDrvs),
			Paths:    []string{top.Path},
		})
	}

	if rep.Summary.CriticalPathDepth >= 12 {
		diags = append(diags, Diagnostic{
			Code:     "DRV005",
			Severity: "low",
			Title:    fmt.Sprintf("Deep serial derivation critical path (%d stages)", rep.Summary.CriticalPathDepth),
			Detail:   fmt.Sprintf("Longest dependency chain spans %d derivations (`%s`), limiting build parallelism.", rep.Summary.CriticalPathDepth, strings.Join(rep.CriticalPathNames[:min(6, len(rep.CriticalPathNames))], " -> ")),
			Paths:    rep.CriticalPath[:min(5, len(rep.CriticalPath))],
		})
	}

	return diags
}

func humanBytes(n int64) string {
	switch {
	case n >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1024*1024*1024))
	case n >= 1024*1024:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
