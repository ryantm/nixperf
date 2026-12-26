package absint

import (
	"fmt"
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

// AnalyzeExpr parses a Nix expression string and runs symbolic cost & strictness analysis.
func AnalyzeExpr(expr string) (*FileCostReport, error) {
	parsed := nixparse.ParseBytes("<expr>", []byte(expr))
	rep := AnalyzeFile(parsed)
	if len(parsed.Errors) > 0 {
		return rep, fmt.Errorf("parse error: %s", parsed.Errors[0].Error())
	}
	return rep, nil
}

// AnalyzePaths discovers all .nix files under paths (honoring excludes) and
// runs symbolic cost & strictness analysis in parallel across workers.
func AnalyzePaths(paths []string, excludes []string) (*Report, error) {
	start := time.Now()
	files, err := collectNixFiles(paths, excludes)
	if err != nil {
		return nil, err
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > len(files) && len(files) > 0 {
		workers = len(files)
	}
	if workers < 1 {
		workers = 1
	}

	type fileOut struct {
		report FileCostReport
		bytes  int64
	}
	results := make([]fileOut, len(files))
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
				src, readErr := os.ReadFile(p)
				if readErr != nil {
					results[idx] = fileOut{
						report: FileCostReport{
							File:        p,
							ParseErrors: 1,
							BigO:        "O(1)",
							Polynomial:  "0",
							Findings:    []Finding{},
						},
					}
					continue
				}
				parsed := nixparse.ParseBytes(p, src)
				fr := AnalyzeFile(parsed)
				results[idx] = fileOut{
					report: *fr,
					bytes:  int64(len(src)),
				}
			}
		}()
	}
	wg.Wait()

	rep := &Report{
		FilesScanned: len(files),
		Duration:     time.Since(start),
		Files:        make([]FileCostReport, 0, len(files)),
		Findings:     []Finding{},
	}
	for _, r := range results {
		rep.BytesScanned += r.bytes
		rep.ParseErrors += r.report.ParseErrors
		rep.Files = append(rep.Files, r.report)
		rep.Findings = append(rep.Findings, r.report.Findings...)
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
		return a.Kind < b.Kind
	})

	return rep, nil
}

func collectNixFiles(paths []string, extraExcludes []string) ([]string, error) {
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
