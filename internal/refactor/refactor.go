package refactor

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/lint"
)

// Options configures structural auto-refactoring and optional flake.lock simulation.
type Options struct {
	Paths             []string
	Excludes          []string
	Apply             bool // write refactored .nix files to disk (NEVER writes flake.nix for PERF078!)
	DryRun            bool // compute diffs without writing files (takes precedence over Apply)
	IncludeFlakeAudit bool // discover and simulate flake.lock .follows impact (strictly advisory)
	MaxFiles          int
}

// FileRefactor holds structural refactoring results for a single .nix file.
type FileRefactor struct {
	Path       string   `json:"path"`
	Changes    []Change `json:"changes"`
	Diff       string   `json:"diff,omitempty"`
	Applied    bool     `json:"applied"`
	Original   string   `json:"-"`
	Refactored string   `json:"-"`
}

// Report summarizes all structural refactorings and advisory flake.lock simulations.
type Report struct {
	FilesScanned int                 `json:"files_scanned"`
	FilesChanged int                 `json:"files_changed"`
	TotalChanges int                 `json:"total_changes"`
	Applied      bool                `json:"applied"`
	DryRun       bool                `json:"dry_run"`
	DurationMs   float64             `json:"duration_ms"`
	Files        []FileRefactor      `json:"files"`
	FlakeAudits  []*FlakeAuditReport `json:"flake_audits,omitempty"`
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

// RefactorFile analyzes and optionally rewrites a single Nix file in place.
func RefactorFile(path string, apply bool) (*FileRefactor, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	newSrc, changes, err := RefactorSource(path, src)
	if err != nil {
		return nil, err
	}
	fr := &FileRefactor{
		Path:       path,
		Changes:    changes,
		Original:   string(src),
		Refactored: string(newSrc),
	}
	if len(changes) > 0 && string(newSrc) != string(src) {
		fr.Diff = lint.UnifiedDiff(path, src, newSrc)
		if apply {
			mode := info.Mode().Perm()
			if mode == 0 {
				mode = 0o644
			}
			if err := os.WriteFile(path, newSrc, mode); err != nil {
				return nil, err
			}
			fr.Applied = true
		}
	}
	return fr, nil
}

// Run executes structural refactoring across opts.Paths and (when IncludeFlakeAudit is set)
// performs strictly advisory flake.lock `.follows` impact simulation.
// HARD CONSTRAINT: PERF078 (`flake.lock` `.follows`) NEVER modifies `flake.nix`.
func Run(opts Options) (*Report, error) {
	start := time.Now()
	if len(opts.Paths) == 0 {
		return nil, fmt.Errorf("refactor: at least one path is required")
	}

	effectiveApply := opts.Apply && !opts.DryRun

	// Separate direct flake.lock arguments from .nix / directory paths so callers can pass either.
	var nixRoots []string
	for _, p := range opts.Paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && filepath.Base(p) == "flake.lock" {
			continue
		}
		nixRoots = append(nixRoots, p)
	}

	var nixFiles []string
	if len(nixRoots) > 0 {
		collected, err := lint.CollectNixFiles(nixRoots, opts.Excludes, opts.MaxFiles)
		if err != nil {
			return nil, err
		}
		nixFiles = collected
	}

	rep := &Report{
		FilesScanned: len(nixFiles),
		Applied:      effectiveApply,
		DryRun:       opts.DryRun || !effectiveApply,
		Files:        []FileRefactor{},
	}

	for _, path := range nixFiles {
		fr, err := RefactorFile(path, effectiveApply)
		if err != nil {
			return nil, err
		}
		if len(fr.Changes) > 0 && fr.Diff != "" {
			rep.Files = append(rep.Files, *fr)
			rep.FilesChanged++
			rep.TotalChanges += len(fr.Changes)
		}
	}

	if opts.IncludeFlakeAudit {
		lockPaths, err := collectFlakeLocks(opts.Paths, opts.Excludes)
		if err != nil {
			return nil, err
		}
		for _, lp := range lockPaths {
			audit, err := AuditFlakeLock(lp)
			if err != nil {
				continue
			}
			rep.FlakeAudits = append(rep.FlakeAudits, audit)
		}
	}

	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func collectFlakeLocks(paths []string, extraExcludes []string) ([]string, error) {
	seen := make(map[string]bool)
	var locks []string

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

	addLock := func(p string) {
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			locks = append(locks, clean)
		}
	}

	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			base := filepath.Base(root)
			if base == "flake.lock" {
				addLock(root)
			} else if base == "flake.nix" {
				sibling := filepath.Join(filepath.Dir(root), "flake.lock")
				if st, err := os.Stat(sibling); err == nil && !st.IsDir() {
					addLock(sibling)
				}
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
			if d.Name() == "flake.lock" && !shouldExclude(d.Name(), path) {
				addLock(path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(locks)
	return locks, nil
}

// FormatJSON formats a refactoring report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	if rep == nil {
		return "{}", nil
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b) + "\n", nil
}

// FormatText formats a refactoring report for human terminal output.
func FormatText(rep *Report) string {
	if rep == nil {
		return ""
	}
	var b strings.Builder
	mode := "dry-run"
	if rep.Applied {
		mode = "applied"
	}
	fmt.Fprintf(&b, "Refactored %d/%d file(s) (%d transform(s), mode=%s) in %.1f ms\n",
		rep.FilesChanged, rep.FilesScanned, rep.TotalChanges, mode, rep.DurationMs)

	for _, fr := range rep.Files {
		fmt.Fprintf(&b, "\n%s (%d change(s)):\n", fr.Path, len(fr.Changes))
		for _, ch := range fr.Changes {
			fmt.Fprintf(&b, "  [%s/%s] line %d:%d: %s\n", ch.RuleID, ch.Kind, ch.Line, ch.Col, ch.Description)
		}
		if fr.Diff != "" {
			b.WriteString(fr.Diff)
		}
	}

	for _, fa := range rep.FlakeAudits {
		b.WriteString("\n")
		formatFlakeAuditText(&b, fa)
	}
	return b.String()
}

func formatFlakeAuditText(b *strings.Builder, fa *FlakeAuditReport) {
	fmt.Fprintf(b, "Flake Lock Impact Audit (ADVISORY ONLY — never edits flake.nix): %s\n", fa.LockPath)
	fmt.Fprintf(b, "  Total lock nodes: %d | nixpkgs nodes: %d (%d distinct rev(s)) | duplicate nixpkgs: %d\n",
		fa.TotalNodes, fa.TotalNixpkgsNodes, fa.DistinctNixpkgsRevs, fa.DuplicateNixpkgsCount)
	if fa.DuplicateNixpkgsCount > 0 {
		fmt.Fprintf(b, "  Estimated eval RAM saved: ~%d–%d MiB (C++ Nix) / ~%d–%d MiB (iets)\n",
			fa.EstimatedRAMSaveCppMin, fa.EstimatedRAMSaveCppMax,
			fa.EstimatedRAMSaveIetsMin, fa.EstimatedRAMSaveIetsMax)
		for _, dup := range fa.NixpkgsDuplicates {
			fmt.Fprintf(b, "  - [%s RISK] %s -> %s (%s, %.1fd %s, %d consumer(s))\n",
				dup.Risk, dup.InputPath, dup.TargetNode, dup.RevShort, dup.AgeDeltaDays, dup.AgeDirection, dup.SharedConsumers)
			fmt.Fprintf(b, "      suggest: %s\n", dup.SuggestedFollows)
		}
	}
	for _, grp := range fa.OtherDuplicates {
		fmt.Fprintf(b, "  - Other duplicate `%s`: %d node(s) (%d distinct rev(s), max spread %.1fd)\n",
			grp.Family, grp.TotalNodes, grp.DistinctRevs, grp.MaxAgeDeltaDays)
	}
}

// FormatLLM formats a refactoring report into crisp, token-efficient Markdown for LLMs and PR comments.
func FormatLLM(rep *Report) string {
	if rep == nil {
		return ""
	}
	var b strings.Builder
	mode := "dry-run (no files modified)"
	if rep.Applied {
		mode = "applied"
	}
	b.WriteString("# Nix Structural Refactoring Report\n\n")
	fmt.Fprintf(&b, "- **Mode**: %s\n", mode)
	fmt.Fprintf(&b, "- **Files scanned**: %d (%d changed, %d structural transform(s) in %.1f ms)\n\n",
		rep.FilesScanned, rep.FilesChanged, rep.TotalChanges, rep.DurationMs)

	if len(rep.Files) == 0 {
		b.WriteString("No structural hoisting or parse consolidation opportunities found.\n")
	} else {
		b.WriteString("## Structural Refactors\n\n")
		for _, fr := range rep.Files {
			fmt.Fprintf(&b, "### `%s` (%d transform(s))\n", fr.Path, len(fr.Changes))
			for _, ch := range fr.Changes {
				fmt.Fprintf(&b, "- **[`%s` / `%s`]** at line %d:%d — %s\n", ch.RuleID, ch.Kind, ch.Line, ch.Col, ch.Description)
			}
			if fr.Diff != "" {
				b.WriteString("\n```diff\n")
				b.WriteString(fr.Diff)
				if !strings.HasSuffix(fr.Diff, "\n") {
					b.WriteByte('\n')
				}
				b.WriteString("```\n\n")
			}
		}
	}

	if len(rep.FlakeAudits) > 0 {
		b.WriteString("\n## Flake Lock `.follows` Impact Simulation (Advisory Only)\n\n")
		b.WriteString("> **Note (`PERF078`)**: `.follows` changes package versions and can affect binary cache hits. `nixperf` never auto-edits `flake.nix`; test builds before adopting any suggestion below.\n\n")
		for _, fa := range rep.FlakeAudits {
			fmt.Fprintf(&b, "### `%s`\n", fa.LockPath)
			fmt.Fprintf(&b, "- **Lock graph**: %d total node(s), %d `nixpkgs` node(s) (%d distinct revision(s), %d duplicate)\n",
				fa.TotalNodes, fa.TotalNixpkgsNodes, fa.DistinctNixpkgsRevs, fa.DuplicateNixpkgsCount)
			if fa.RootNixpkgsRev != "" {
				short := fa.RootNixpkgsRev
				if len(short) > 7 {
					short = short[:7]
				}
				fmt.Fprintf(&b, "- **Root `nixpkgs`**: `%s` (`%s`)\n", fa.RootNixpkgsNode, short)
			}
			if fa.DuplicateNixpkgsCount > 0 {
				fmt.Fprintf(&b, "- **Estimated eval RAM saved**: **%d–%d MiB** on C++ Nix, **%d–%d MiB** on `iets`\n\n",
					fa.EstimatedRAMSaveCppMin, fa.EstimatedRAMSaveCppMax,
					fa.EstimatedRAMSaveIetsMin, fa.EstimatedRAMSaveIetsMax)
				b.WriteString("| Risk | Input Path | Node (`rev`) | Age Delta | Consumers | Suggested `.follows` |\n")
				b.WriteString("|------|------------|--------------|-----------|-----------|----------------------|\n")
				for _, dup := range fa.NixpkgsDuplicates {
					deltaStr := "unknown"
					if dup.AgeDirection != "unknown" {
						deltaStr = fmt.Sprintf("%.1fd %s", dup.AgeDeltaDays, dup.AgeDirection)
					}
					fmt.Fprintf(&b, "| **%s** | `%s` | `%s` (`%s`) | %s | %d | `%s` |\n",
						dup.Risk, dup.InputPath, dup.TargetNode, dup.RevShort, deltaStr, dup.SharedConsumers, dup.SuggestedFollows)
				}
				b.WriteString("\n")
			} else {
				b.WriteString("- No duplicate `nixpkgs` revisions detected.\n\n")
			}
			if len(fa.OtherDuplicates) > 0 {
				b.WriteString("**Other duplicated inputs:**\n")
				for _, grp := range fa.OtherDuplicates {
					fmt.Fprintf(&b, "- `%s`: %d nodes (%d distinct rev(s), max age spread %.1fd)",
						grp.Family, grp.TotalNodes, grp.DistinctRevs, grp.MaxAgeDeltaDays)
					if len(grp.SuggestedFollows) > 0 {
						fmt.Fprintf(&b, " — e.g. `%s`", grp.SuggestedFollows[0])
					}
					b.WriteByte('\n')
				}
				b.WriteByte('\n')
			}
		}
	}

	return b.String()
}
