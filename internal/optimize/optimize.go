package optimize

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
)

// Options configures a combined dynamic profile + static lint optimization pass.
type Options struct {
	Profile        profile.Options
	LintPaths      []string // optional additional files/directories to lint
	SaveBaseline   string   // optional path to save raw ProfileResult JSON
	Superopt       bool     // run E-Graph superoptimization on hot user files/lines
	SuperoptTarget string   // E-Graph cost model target: "nix" (default), "iets", or "both"
}

// CorrelatedFinding links a static lint finding with measured runtime heat.
type CorrelatedFinding struct {
	Diagnostic  lint.Diagnostic `json:"diagnostic"`
	HotFrame    string          `json:"hot_frame"`
	RuntimePct  float64         `json:"runtime_pct"`
	Correlation string          `json:"correlation"` // "line_match" or "file_hot"
}

// Report combines dynamic profiling with static pathological pattern detection.
type Report struct {
	Profile            *profile.ProfileResult `json:"profile"`
	ConfirmedHot       []CorrelatedFinding    `json:"confirmed_hot"`
	ProfileGuided      []ProfileGuidedFinding `json:"profile_guided,omitempty"`
	SuperoptCandidates []HotSuperopt          `json:"superopt_candidates,omitempty"`
	StaticFindings     []lint.Diagnostic      `json:"static_findings"`
	FilesAnalyzed      []string               `json:"files_analyzed"`
	BaselineSavedTo    string                 `json:"baseline_saved_to,omitempty"`
}

// Run executes profiling, discovers all user-code Nix files touched by the evaluation,
// lints them, and cross-references runtime hotspots with static findings.
func Run(ctx context.Context, opts Options) (*Report, error) {
	profRes, err := profile.Run(ctx, opts.Profile)
	if err != nil {
		return nil, err
	}

	rep := &Report{Profile: profRes}

	if opts.SaveBaseline != "" {
		raw, err := profile.FormatJSON(profRes)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(opts.SaveBaseline, []byte(raw), 0o644); err != nil {
			return nil, fmt.Errorf("failed to save baseline %s: %w", opts.SaveBaseline, err)
		}
		rep.BaselineSavedTo = opts.SaveBaseline
	}

	// Collect candidate user files from profile hotspots + explicit file/lint paths.
	fileSet := make(map[string]bool)
	addExistingFile := func(p string) {
		if p == "" || strings.HasPrefix(p, "/nix/store/") || strings.HasPrefix(p, "«") {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if st, err := os.Stat(abs); err == nil && !st.IsDir() && filepath.Ext(abs) == ".nix" {
			fileSet[abs] = true
		}
	}

	if opts.Profile.File != "" {
		addExistingFile(opts.Profile.File)
	}
	if profRes.Flamegraph != nil {
		for _, h := range profRes.Flamegraph.UserHotspots {
			addExistingFile(h.File)
		}
		for _, f := range profRes.Flamegraph.TopFiles {
			if f.Scope == "user" {
				addExistingFile(f.OrigFile)
			}
		}
	}
	for _, fn := range profRes.Derived.TopFunctions {
		if fn.Scope == "user" {
			addExistingFile(fn.File)
		}
	}

	var lintTargets []string
	for f := range fileSet {
		lintTargets = append(lintTargets, f)
	}
	lintTargets = append(lintTargets, opts.LintPaths...)
	sort.Strings(lintTargets)

	var allDiags []lint.Diagnostic
	if len(lintTargets) > 0 {
		lintRes, err := lint.RunPaths(lintTargets, lint.RunOptions{})
		if err == nil {
			allDiags = append(allDiags, lintRes.Diagnostics...)
			for _, fr := range lintRes.FileResults {
				rep.FilesAnalyzed = append(rep.FilesAnalyzed, fr.Path)
			}
		}
	}

	// Also lint inline `--expr` directly if provided!
	if opts.Profile.Expr != "" {
		parsed := nixparse.ParseBytes("<expr>", []byte(opts.Profile.Expr))
		if len(parsed.Errors) == 0 {
			exprDiags := lint.AnalyzeFile(parsed, lint.Options{})
			allDiags = append(allDiags, exprDiags...)
		}
	}

	// Build runtime heat map per file and per (file, line)
	fileHeat := make(map[string]float64)
	lineHeats := make(map[string][]lineHeatEntry)

	if profRes.Flamegraph != nil {
		addHotEntry := func(h profile.HotspotEntry) {
			key := canonicalFile(h.File)
			if h.Scope == "expr" {
				key = "<expr>"
			}
			pct := h.InclPct
			if h.BoundaryPct > pct {
				pct = h.BoundaryPct
			}
			if pct > fileHeat[key] {
				fileHeat[key] = pct
			}
			lineHeats[key] = append(lineHeats[key], lineHeatEntry{line: h.Line, pct: pct, disp: h.Display})
		}
		for _, h := range profRes.Flamegraph.UserHotspots {
			addHotEntry(h)
		}
		for _, h := range profRes.Flamegraph.TopInclusive {
			if h.Scope == "user" || h.Scope == "expr" {
				addHotEntry(h)
			}
		}
		for _, h := range profRes.Flamegraph.TopSelf {
			if h.Scope == "user" || h.Scope == "expr" {
				addHotEntry(h)
			}
		}
	}

	// Partition static findings into ConfirmedHot vs remaining StaticFindings
	for _, d := range allDiags {
		key := canonicalFile(d.File)
		bestPct := 0.0
		bestFrame := ""
		corrType := ""
		// Exact span match (within [d.Line-1, d.EndLine+1]) first.
		for _, lh := range lineHeats[key] {
			if lh.line >= d.Line-1 && lh.line <= d.EndLine+1 && lh.pct > bestPct {
				bestPct = lh.pct
				bestFrame = lh.disp
				corrType = "line_match"
			}
		}
		if corrType == "" && fileHeat[key] >= 5.0 {
			bestPct = fileHeat[key]
			bestFrame = filepath.Base(d.File) + " (hot file)"
			corrType = "file_hot"
		}
		if corrType != "" {
			rep.ConfirmedHot = append(rep.ConfirmedHot, CorrelatedFinding{
				Diagnostic:  d,
				HotFrame:    bestFrame,
				RuntimePct:  bestPct,
				Correlation: corrType,
			})
		} else {
			rep.StaticFindings = append(rep.StaticFindings, d)
		}
	}

	sort.Slice(rep.ConfirmedHot, func(i, j int) bool {
		// Prioritize direct line matches over file-level correlation, then runtime share.
		if (rep.ConfirmedHot[i].Correlation == "line_match") != (rep.ConfirmedHot[j].Correlation == "line_match") {
			return rep.ConfirmedHot[i].Correlation == "line_match"
		}
		if rep.ConfirmedHot[i].RuntimePct != rep.ConfirmedHot[j].RuntimePct {
			return rep.ConfirmedHot[i].RuntimePct > rep.ConfirmedHot[j].RuntimePct
		}
		return rep.ConfirmedHot[i].Diagnostic.Severity > rep.ConfirmedHot[j].Diagnostic.Severity
	})

	// Profile-guided dynamic-only diagnostics for remaining hot lines (>= 2% runtime share).
	rep.ProfileGuided = analyzeProfileGuidedHotspots(profRes, opts.Profile.Expr, rep.ConfirmedHot)

	// Profile-guided E-Graph superoptimization over hot user files/lines when enabled.
	if opts.Superopt {
		costTarget := resolveSuperoptTarget(opts.SuperoptTarget, opts.Profile.Evaluator)
		rep.SuperoptCandidates = analyzeProfileGuidedSuperopt(ctx, lintTargets, opts.Profile.Expr, costTarget, fileHeat, lineHeats)
	}

	return rep, nil
}

func canonicalFile(p string) string {
	if p == "<expr>" || p == "" {
		return "<expr>"
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// FormatLLM emits a unified, prioritized optimization dossier for an LLM.
func FormatLLM(rep *Report) string {
	var b strings.Builder
	b.WriteString("# Nix Performance Optimization Dossier (Static + Dynamic)\n\n")

	// Priority 1: Confirmed-Hot Static Pathologies
	if len(rep.ConfirmedHot) > 0 {
		fmt.Fprintf(&b, "## Priority 1: Confirmed-Hot Pathological Patterns (%d)\n\n", len(rep.ConfirmedHot))
		b.WriteString("*These static anti-patterns were directly correlated with active runtime hotspots in the evaluation trace.*\n\n")
		for i, cf := range rep.ConfirmedHot {
			d := cf.Diagnostic
			fixNote := ""
			if d.Fix != nil && d.Fix.Safe {
				fixNote = " **[deterministic auto-fix available via `nixperf lint --fix`]**"
			}
			docsURL := d.DocsURL
			if docsURL == "" {
				docsURL = lint.RuleDocURL(d.RuleID)
			}
			fmt.Fprintf(&b, "%d. **[`%s`](%s) (%s)** at `%s:%d:%d` — **%.1f%% runtime share** (`%s`)%s\n",
				i+1, d.RuleID, docsURL, d.RuleName, d.File, d.Line, d.Col, cf.RuntimePct, cf.HotFrame, fixNote)
			fmt.Fprintf(&b, "   - **Issue**: %s\n", d.Message)
			if d.Snippet != "" {
				fmt.Fprintf(&b, "   - **Code**: `%s`\n", d.Snippet)
			}
			fmt.Fprintf(&b, "   - **Fix**: %s\n\n", d.Suggestion)
		}
	}

	// Priority 1b: Profile-Guided Dynamic-Only Hotspots
	if len(rep.ProfileGuided) > 0 {
		fmt.Fprintf(&b, "## Priority 1b: Profile-Guided Dynamic Hotspots (%d)\n\n", len(rep.ProfileGuided))
		b.WriteString("*These patterns are harmless on tiny inputs (so not flagged statically) but are confirmed hot in this evaluation trace.*\n\n")
		for i, pg := range rep.ProfileGuided {
			fmt.Fprintf(&b, "%d. **`%s` (%s)** at `%s:%d` — **%.1f%% runtime share** (`%s`)\n",
				i+1, pg.Code, pg.Title, pg.File, pg.Line, pg.RuntimePct, pg.HotFrame)
			fmt.Fprintf(&b, "   - **Issue**: %s\n", pg.Message)
			if pg.Snippet != "" {
				fmt.Fprintf(&b, "   - **Code**: `%s`\n", pg.Snippet)
			}
			fmt.Fprintf(&b, "   - **Suggestion**: %s\n\n", pg.Suggestion)
		}
	}

	// Priority 1c: Profile-Guided E-Graph Superoptimizations
	if len(rep.SuperoptCandidates) > 0 {
		fmt.Fprintf(&b, "## Priority 1c: Profile-Guided E-Graph Superoptimizations (%d)\n\n", len(rep.SuperoptCandidates))
		b.WriteString("*E-Graph equality-saturation rewrites discovered on hot user files/lines, ranked by `RuntimePct * (OriginalCost - BestCost)`.*\n\n")
		for i, hs := range rep.SuperoptCandidates {
			o := hs.Optimization
			fmt.Fprintf(&b, "%d. **`%s:%d:%d`** — **%.1f%% runtime share** (`%s`, `%s`) | Cost `%.0f` -> `%.0f` (**-%.1f%%**, impact score `%.0f`)\n",
				i+1, o.File, o.Line, o.Col, hs.RuntimePct, hs.HotFrame, hs.Correlation, o.OriginalCost, o.BestCost, o.CostSavedPct, hs.ImpactScore)
			fmt.Fprintf(&b, "   - **Before**: `%s`\n", o.Original)
			fmt.Fprintf(&b, "   - **After**:  `%s`\n", o.Optimized)
			if len(o.RulesFired) > 0 {
				names := make([]string, len(o.RulesFired))
				for j, r := range o.RulesFired {
					names[j] = r.Rule
				}
				fmt.Fprintf(&b, "   - **Derivation**: `%s`\n", strings.Join(names, " -> "))
			}
			b.WriteString("\n")
		}
	}

	// Dynamic profile section
	b.WriteString(profile.FormatLLM(rep.Profile))

	// Additional static findings not directly matched to a hot frame
	if len(rep.StaticFindings) > 0 {
		fmt.Fprintf(&b, "## Additional Static Lint Findings (%d)\n\n", len(rep.StaticFindings))
		limit := min(15, len(rep.StaticFindings))
		for _, d := range rep.StaticFindings[:limit] {
			fixNote := ""
			if d.Fix != nil && d.Fix.Safe {
				fixNote = " [autofix]"
			}
			docsURL := d.DocsURL
			if docsURL == "" {
				docsURL = lint.RuleDocURL(d.RuleID)
			}
			fmt.Fprintf(&b, "- [[`%s`](%s)/%s] `%s:%d:%d`%s: %s -> %s\n",
				d.RuleID, docsURL, d.RuleName, d.File, d.Line, d.Col, fixNote, d.Message, d.Suggestion)
		}
		if len(rep.StaticFindings) > limit {
			fmt.Fprintf(&b, "- *... and %d more (run `nixperf lint --format llm` for full list)*\n", len(rep.StaticFindings)-limit)
		}
		b.WriteString("\n")
	}

	// Verification loop hint for LLM
	b.WriteString("## Recommended LLM Optimization Loop\n\n")
	if rep.BaselineSavedTo != "" {
		fmt.Fprintf(&b, "1. Baseline profile saved to `%s`.\n", rep.BaselineSavedTo)
		b.WriteString("2. Apply deterministic fixes (`nixperf lint --fix <paths>`) and manual hotspot refactors above.\n")
		fmt.Fprintf(&b, "3. Re-profile and verify gains:\n   ```bash\n   nixperf profile ... -json-out after.json && nixperf compare %s after.json\n   ```\n", rep.BaselineSavedTo)
	} else {
		b.WriteString("1. Re-run with `-save-baseline before.json` to capture a comparable baseline.\n")
		b.WriteString("2. Apply deterministic fixes (`nixperf lint --fix <paths>`) and refactor the top hotspots.\n")
		b.WriteString("3. Re-profile to `after.json` and run `nixperf compare before.json after.json`.\n")
	}
	return b.String()
}

// FormatJSON renders Report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
