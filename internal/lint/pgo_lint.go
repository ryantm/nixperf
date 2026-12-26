package lint

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ryantm/nixperf/internal/profile"
)

// HotLineThresholdPct is the minimum runtime profile sample share (%) at which
// a lint finding on a line is promoted to SeverityError and tagged [HOT X.X%].
const HotLineThresholdPct = 2.0

// ApplyProfileHeat enriches and optionally filters lint diagnostics using runtime
// flamegraph heat from a ProfileResult:
//   - Maps per-(canonicalFile, line) and per-file runtime heat from prof.Flamegraph
//     (UserHotspots, TopInclusive, TopSelf, and TopFiles).
//   - Promotes findings intersecting hot lines (>= 2.0% sample share) to SeverityError
//     and prefixes Message with "[HOT %.1f%%] ".
//   - When suppressColdInfo is true, suppresses SeverityInfo findings in files with
//     0% runtime heat.
//
// If prof or prof.Flamegraph is nil (or has zero samples), returns a copy of diags unchanged.
func ApplyProfileHeat(diags []Diagnostic, prof *profile.ProfileResult, suppressColdInfo bool) []Diagnostic {
	if len(diags) == 0 {
		return nil
	}
	if prof == nil || prof.Flamegraph == nil || prof.Flamegraph.TotalSamples == 0 {
		out := make([]Diagnostic, len(diags))
		copy(out, diags)
		return out
	}

	workDir := prof.WorkDir
	if workDir != "" {
		if abs, err := filepath.Abs(workDir); err == nil {
			workDir = abs
		}
		if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
			workDir = resolved
		}
	}
	cwd, _ := os.Getwd()

	lineHeat := make(map[string]map[int]float64)
	fileHeat := make(map[string]float64)

	recordLine := func(keys []string, line int, pct float64) {
		if pct <= 0 {
			return
		}
		for _, k := range keys {
			if k == "" {
				continue
			}
			if pct > fileHeat[k] {
				fileHeat[k] = pct
			}
			if line > 0 {
				lm := lineHeat[k]
				if lm == nil {
					lm = make(map[int]float64)
					lineHeat[k] = lm
				}
				if pct > lm[line] {
					lm[line] = pct
				}
			}
		}
	}

	ingestEntries := func(entries []profile.HotspotEntry) {
		for _, e := range entries {
			pct := maxFloat3(e.BoundaryPct, e.InclPct, e.SelfPct)
			if pct <= 0 {
				continue
			}
			keys := pgoCanonicalKeys(e.File, e.NormFile, workDir, cwd)
			recordLine(keys, e.Line, pct)
		}
	}

	fg := prof.Flamegraph
	ingestEntries(fg.UserHotspots)
	ingestEntries(fg.TopInclusive)
	ingestEntries(fg.TopSelf)

	for _, f := range fg.TopFiles {
		pct := f.InclPct
		if f.SelfPct > pct {
			pct = f.SelfPct
		}
		if pct <= 0 {
			continue
		}
		keys := pgoCanonicalKeys(f.OrigFile, f.NormFile, workDir, cwd)
		for _, k := range keys {
			if k != "" && pct > fileHeat[k] {
				fileHeat[k] = pct
			}
		}
	}

	out := make([]Diagnostic, 0, len(diags))
	for _, d := range diags {
		keys := pgoCanonicalKeys(d.File, "", workDir, cwd)

		startLine := d.Line
		endLine := d.EndLine
		if endLine < startLine {
			endLine = startLine
		}

		bestLinePct := 0.0
		bestFilePct := 0.0
		for _, k := range keys {
			if fp := fileHeat[k]; fp > bestFilePct {
				bestFilePct = fp
			}
			if lm := lineHeat[k]; lm != nil {
				for ln := startLine; ln <= endLine; ln++ {
					if lp := lm[ln]; lp > bestLinePct {
						bestLinePct = lp
					}
				}
			}
		}

		if bestLinePct >= HotLineThresholdPct {
			d.Severity = SeverityError
			if !strings.HasPrefix(d.Message, "[HOT ") {
				d.Message = fmt.Sprintf("[HOT %.1f%%] %s", bestLinePct, d.Message)
			}
			out = append(out, d)
			continue
		}

		if suppressColdInfo && d.Severity == SeverityInfo && bestFilePct == 0 {
			continue
		}

		out = append(out, d)
	}
	return out
}

func pgoCanonicalKeys(filePath, normFile, workDir, cwd string) []string {
	seen := make(map[string]bool, 6)
	var keys []string
	add := func(s string) {
		s = filepath.ToSlash(strings.TrimSpace(s))
		for strings.HasPrefix(s, "./") {
			s = strings.TrimPrefix(s, "./")
		}
		if s == "" || s == "." {
			return
		}
		if !strings.HasPrefix(s, "<") && !strings.HasPrefix(s, "«") {
			s = path.Clean(s)
		}
		if !seen[s] {
			seen[s] = true
			keys = append(keys, s)
		}
	}

	addPathVariants := func(raw string) {
		if raw == "" {
			return
		}
		add(raw)
		if strings.HasPrefix(raw, "<") || strings.HasPrefix(raw, "«") {
			return
		}
		// Resolve absolute / symlink-resolved forms and relative forms against workDir & cwd.
		var abs string
		if filepath.IsAbs(raw) {
			abs = filepath.Clean(raw)
		} else if workDir != "" {
			abs = filepath.Join(workDir, raw)
		} else if cwd != "" {
			abs = filepath.Join(cwd, raw)
		}
		if abs != "" {
			add(abs)
			if resolved, err := filepath.EvalSymlinks(abs); err == nil {
				add(resolved)
				abs = resolved
			}
			if workDir != "" {
				if rel, err := filepath.Rel(workDir, abs); err == nil && !strings.HasPrefix(rel, "..") {
					add(rel)
				}
			}
			if cwd != "" {
				if rel, err := filepath.Rel(cwd, abs); err == nil && !strings.HasPrefix(rel, "..") {
					add(rel)
				}
			}
		}
	}

	addPathVariants(filePath)
	addPathVariants(normFile)
	return keys
}

func maxFloat3(a, b, c float64) float64 {
	m := a
	if b > m {
		m = b
	}
	if c > m {
		m = c
	}
	return m
}
