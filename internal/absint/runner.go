package absint

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
// runs whole-repository inter-procedural symbolic cost propagation, strictness,
// and NixOS module static analysis in parallel across workers.
func AnalyzePaths(paths []string, excludes []string) (*Report, error) {
	return AnalyzeRepo(paths, excludes)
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
