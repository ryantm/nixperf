package lint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ryantm/nixperf/internal/cache"
	"github.com/ryantm/nixperf/internal/nixparse"
)

// RunOptions controls directory scanning, parallelism, caching, and auto-fixing.
type RunOptions struct {
	Lint      Options
	Excludes  []string
	Workers   int
	Fix       bool
	FixUnsafe bool
	FixDryRun bool
	ShowDiff  bool
	MaxFiles  int
	UseCache  bool
	CacheDir  string
}

// FileResult holds lint results for a single Nix file.
type FileResult struct {
	Path         string
	ParseErrors  []nixparse.ParseError
	Diagnostics  []Diagnostic
	AppliedFixes int
	SkippedFixes int
	Diff         string
	Bytes        int
	graphFacts   fileGraphFacts
}

// RunResult summarizes a parallel lint run across one or more paths.
type RunResult struct {
	FilesScanned int           `json:"files_scanned"`
	BytesScanned int64         `json:"bytes_scanned"`
	ParseErrors  int           `json:"parse_errors"`
	Diagnostics  []Diagnostic  `json:"diagnostics"`
	AppliedFixes int           `json:"applied_fixes"`
	Diffs        []string      `json:"diffs,omitempty"`
	CacheHits    int           `json:"cache_hits,omitempty"`
	Duration     time.Duration `json:"duration_ns"`
	FileResults  []FileResult  `json:"-"`
}

var defaultExcludeDirs = map[string]bool{
	".git":         true,
	".hg":          true,
	".svn":         true,
	".direnv":      true,
	"node_modules": true,
	"target":       true,
	"result":       true,
	"_build":       true,
	".cache":       true,
}

// CollectNixFiles discovers all .nix files under the given paths.
func CollectNixFiles(paths []string, extraExcludes []string, maxFiles int) ([]string, error) {
	var files []string
	seen := make(map[string]bool)

	shouldExclude := func(name, full string) bool {
		if defaultExcludeDirs[name] || strings.HasPrefix(name, "result-") {
			return true
		}
		for _, ex := range extraExcludes {
			if ex == "" {
				continue
			}
			if ok, _ := filepath.Match(ex, name); ok {
				return true
			}
			if strings.Contains(full, ex) {
				return true
			}
		}
		return false
	}

	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if !seen[root] {
				seen[root] = true
				files = append(files, root)
			}
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if path != root && shouldExclude(d.Name(), path) {
					return filepath.SkipDir
				}
				return nil
			}
			if filepath.Ext(path) != ".nix" {
				return nil
			}
			if shouldExclude(d.Name(), path) {
				return nil
			}
			if !seen[path] {
				seen[path] = true
				files = append(files, path)
				if maxFiles > 0 && len(files) >= maxFiles {
					return filepath.SkipAll
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

// cachedFilePayload is the gob-serializable per-file lint result stored in the
// incremental disk cache. It includes ParseErrors, Diagnostics, Bytes, and
// cross-file GraphFacts so cached runs produce identical diagnostics (including
// cross-file PERF079/PERF230/PERF240/PERF241) to uncached runs.
type cachedFilePayload struct {
	ParseErrors []nixparse.ParseError
	Diagnostics []Diagnostic
	Bytes       int
	GraphFacts  fileGraphFacts
}

func optionsFingerprint(opts Options) string {
	h := sha256.New()
	fmt.Fprintf(h, "min=%d;rules=%d\x00", opts.MinSeverity, len(catalog))
	if len(opts.EnabledRules) > 0 {
		h.Write([]byte("en_nonempty;"))
		keys := make([]string, 0, len(opts.EnabledRules))
		for k, v := range opts.EnabledRules {
			if v {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			h.Write([]byte(k))
			h.Write([]byte{','})
		}
	}
	h.Write([]byte{0})
	if len(opts.DisabledRules) > 0 {
		keys := make([]string, 0, len(opts.DisabledRules))
		for k, v := range opts.DisabledRules {
			if v {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		h.Write([]byte("dis:"))
		for _, k := range keys {
			h.Write([]byte(k))
			h.Write([]byte{','})
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func auxFileStat(path string) (mtime int64, size int64) {
	if filepath.Base(path) != "flake.nix" {
		return 0, 0
	}
	if info, err := os.Stat(filepath.Join(filepath.Dir(path), "flake.lock")); err == nil {
		return info.ModTime().UnixNano(), info.Size()
	}
	return 0, 0
}

// RunPaths lints all .nix files under paths concurrently using a worker pool.
func RunPaths(paths []string, opts RunOptions) (*RunResult, error) {
	start := time.Now()
	files, err := CollectNixFiles(paths, opts.Excludes, opts.MaxFiles)
	if err != nil {
		return nil, err
	}

	var store *cache.Store[cachedFilePayload]
	if opts.UseCache && !opts.Fix && !opts.FixDryRun && !opts.ShowDiff {
		store = cache.Open[cachedFilePayload](opts.CacheDir, optionsFingerprint(opts.Lint), paths)
	}

	return runFilesWithStore(files, opts, store, start), nil
}

func runFilesWithStore(files []string, opts RunOptions, store *cache.Store[cachedFilePayload], start time.Time) *RunResult {
	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	if workers > len(files) && len(files) > 0 {
		workers = len(files)
	}
	if workers < 1 {
		workers = 1
	}

	results := make([]FileResult, len(files))
	jobs := make(chan int, len(files))
	for i := range files {
		jobs <- i
	}
	close(jobs)

	var cacheHits atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if store != nil {
					fr, hit := processFileCached(files[idx], opts, store)
					results[idx] = fr
					if hit {
						cacheHits.Add(1)
					}
				} else {
					results[idx] = processFile(files[idx], opts)
				}
			}
		}()
	}
	wg.Wait()

	if store != nil {
		if opts.MaxFiles == 0 && store.Len() > len(files) {
			keep := make(map[string]bool, len(files))
			for _, f := range files {
				keep[f] = true
			}
			store.Prune(keep)
		}
		_ = store.Save()
	}

	out := &RunResult{
		FilesScanned: len(files),
		CacheHits:    int(cacheHits.Load()),
		FileResults:  results,
	}
	for _, fr := range results {
		out.BytesScanned += int64(fr.Bytes)
		out.ParseErrors += len(fr.ParseErrors)
		out.AppliedFixes += fr.AppliedFixes
		if fr.Diff != "" {
			out.Diffs = append(out.Diffs, fr.Diff)
		}
		out.Diagnostics = append(out.Diagnostics, fr.Diagnostics...)
	}

	// Cross-file graph pass (PERF079: repeated cross-file nixpkgs/parameterized local imports).
	out.Diagnostics = append(out.Diagnostics, analyzeCrossFileGraph(results, opts.Lint)...)
	out.Diagnostics = deduplicateSameSpan(out.Diagnostics)

	sort.Slice(out.Diagnostics, func(i, j int) bool {
		a, b := out.Diagnostics[i], out.Diagnostics[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		return a.RuleID < b.RuleID
	})

	out.Duration = time.Since(start)
	return out
}

func processFileCached(path string, opts RunOptions, store *cache.Store[cachedFilePayload]) (FileResult, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return processFile(path, opts), false
	}
	auxMtime, auxSize := auxFileStat(path)

	if payload, ok := store.LookupStat(path, info, auxMtime, auxSize); ok {
		return FileResult{
			Path:        path,
			ParseErrors: payload.ParseErrors,
			Diagnostics: payload.Diagnostics,
			Bytes:       payload.Bytes,
			graphFacts:  payload.GraphFacts,
		}, true
	}

	src, err := os.ReadFile(path)
	if err != nil {
		return FileResult{
			Path: path,
			ParseErrors: []nixparse.ParseError{{
				Message: err.Error(),
			}},
		}, false
	}

	if payload, sum, ok := store.LookupContent(path, info, src, auxMtime, auxSize); ok {
		return FileResult{
			Path:        path,
			ParseErrors: payload.ParseErrors,
			Diagnostics: payload.Diagnostics,
			Bytes:       payload.Bytes,
			graphFacts:  payload.GraphFacts,
		}, true
	} else {
		parsed := nixparse.ParseBytes(path, src)
		diags := AnalyzeFile(parsed, opts.Lint)
		supp := parseSuppressions(parsed)
		gFacts := collectFileGraphFacts(parsed, supp)
		newPayload := cachedFilePayload{
			ParseErrors: parsed.Errors,
			Diagnostics: diags,
			Bytes:       len(src),
			GraphFacts:  gFacts,
		}
		store.Put(path, info, sum, auxMtime, auxSize, newPayload)
		return FileResult{
			Path:        path,
			ParseErrors: parsed.Errors,
			Diagnostics: diags,
			Bytes:       len(src),
			graphFacts:  gFacts,
		}, false
	}
}

type watchFileState struct {
	mtime    int64
	size     int64
	auxMtime int64
	auxSize  int64
	hash     [32]byte
	hasHash  bool
}

func snapshotWatchFiles(files []string, recentCutoff int64) map[string]watchFileState {
	snap := make(map[string]watchFileState, len(files))
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		auxM, auxS := auxFileStat(f)
		st := watchFileState{
			mtime:    info.ModTime().UnixNano(),
			size:     info.Size(),
			auxMtime: auxM,
			auxSize:  auxS,
		}
		// Guard against coarse filesystem clock ticks for very recently modified files.
		if st.mtime >= recentCutoff {
			if src, rerr := os.ReadFile(f); rerr == nil {
				st.hash = sha256.Sum256(src)
				st.hasHash = true
			}
		}
		snap[f] = st
	}
	return snap
}

func diffWatchSnapshots(prev, curr map[string]watchFileState) []string {
	var changed []string
	for f, c := range curr {
		p, ok := prev[f]
		if !ok {
			changed = append(changed, f)
			continue
		}
		if p.mtime != c.mtime || p.size != c.size || p.auxMtime != c.auxMtime || p.auxSize != c.auxSize {
			changed = append(changed, f)
			continue
		}
		if c.hasHash && p.hasHash && p.hash != c.hash {
			changed = append(changed, f)
		}
	}
	for f := range prev {
		if _, ok := curr[f]; !ok {
			changed = append(changed, f)
		}
	}
	sort.Strings(changed)
	return changed
}

// WatchPaths watches paths for .nix file additions, edits, and deletions using
// a zero-dependency mtime/size poller backed by the incremental lint cache.
// It runs an initial lint immediately, invokes onUpdate on the initial run and
// on each subsequent change batch, and exits cleanly returning nil on ctx.Done().
func WatchPaths(ctx context.Context, paths []string, opts RunOptions, interval time.Duration, onUpdate func(changed []string, res *RunResult)) error {
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	if ctx.Err() != nil {
		return nil
	}

	watchOpts := opts
	watchOpts.UseCache = true

	var store *cache.Store[cachedFilePayload]
	if !watchOpts.Fix && !watchOpts.FixDryRun && !watchOpts.ShowDiff {
		store = cache.Open[cachedFilePayload](watchOpts.CacheDir, optionsFingerprint(watchOpts.Lint), paths)
	}

	const watchRacyWindow = 25 * time.Millisecond

	start := time.Now()
	files, err := CollectNixFiles(paths, watchOpts.Excludes, watchOpts.MaxFiles)
	if err != nil {
		return err
	}
	prevSnap := snapshotWatchFiles(files, time.Now().Add(-watchRacyWindow).UnixNano())
	res := runFilesWithStore(files, watchOpts, store, start)
	if onUpdate != nil {
		onUpdate(files, res)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			tickStart := time.Now()
			nextFiles, err := CollectNixFiles(paths, watchOpts.Excludes, watchOpts.MaxFiles)
			if err != nil {
				continue
			}
			nextSnap := snapshotWatchFiles(nextFiles, time.Now().Add(-watchRacyWindow).UnixNano())
			changed := diffWatchSnapshots(prevSnap, nextSnap)
			if len(changed) == 0 {
				continue
			}
			prevSnap = nextSnap
			res := runFilesWithStore(nextFiles, watchOpts, store, tickStart)
			if onUpdate != nil {
				onUpdate(changed, res)
			}
		}
	}
}

func processFile(path string, opts RunOptions) FileResult {
	src, err := os.ReadFile(path)
	if err != nil {
		return FileResult{
			Path: path,
			ParseErrors: []nixparse.ParseError{{
				Message: err.Error(),
			}},
		}
	}
	parsed := nixparse.ParseBytes(path, src)
	diags := AnalyzeFile(parsed, opts.Lint)
	supp := parseSuppressions(parsed)
	gFacts := collectFileGraphFacts(parsed, supp)

	fr := FileResult{
		Path:        path,
		ParseErrors: parsed.Errors,
		Diagnostics: diags,
		Bytes:       len(src),
		graphFacts:  gFacts,
	}

	if (opts.Fix || opts.FixDryRun || opts.ShowDiff) && len(diags) > 0 {
		newSrc, finalDiags, applied, skipped := ApplyFixesConverge(path, src, diags, opts.Lint, opts.FixUnsafe, 5)
		fr.AppliedFixes = applied
		fr.SkippedFixes = skipped
		if applied > 0 {
			if opts.ShowDiff || opts.FixDryRun {
				fr.Diff = UnifiedDiff(path, src, newSrc)
			}
			if opts.Fix && !opts.FixDryRun {
				if writeErr := os.WriteFile(path, newSrc, 0o644); writeErr == nil {
					fr.Diagnostics = finalDiags
				}
			}
		}
	}
	return fr
}
