package lint

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// RunOptions controls directory scanning, parallelism, and auto-fixing.
type RunOptions struct {
	Lint          Options
	Excludes      []string
	Workers       int
	Fix           bool
	FixUnsafe     bool
	FixDryRun     bool
	ShowDiff      bool
	MaxFiles      int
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

// RunPaths lints all .nix files under paths concurrently using a worker pool.
func RunPaths(paths []string, opts RunOptions) (*RunResult, error) {
	start := time.Now()
	files, err := CollectNixFiles(paths, opts.Excludes, opts.MaxFiles)
	if err != nil {
		return nil, err
	}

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

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				results[idx] = processFile(files[idx], opts)
			}
		}()
	}
	wg.Wait()

	out := &RunResult{
		FilesScanned: len(files),
		Duration:     time.Since(start),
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

	return out, nil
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
		newSrc, applied, skipped := ApplyFixes(src, diags, opts.FixUnsafe)
		fr.AppliedFixes = applied
		fr.SkippedFixes = skipped
		if applied > 0 {
			if opts.ShowDiff || opts.FixDryRun {
				fr.Diff = UnifiedDiff(path, src, newSrc)
			}
			if opts.Fix && !opts.FixDryRun {
				if writeErr := os.WriteFile(path, newSrc, 0o644); writeErr == nil {
					// Re-analyze updated file so reported remaining diagnostics are accurate.
					reparsed := nixparse.ParseBytes(path, newSrc)
					fr.Diagnostics = AnalyzeFile(reparsed, opts.Lint)
				}
			}
		}
	}
	return fr
}
