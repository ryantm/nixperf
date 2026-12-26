package autotune

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/egraph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/superopt"
)

// Options configures a closed-loop autonomous speculative optimization session.
type Options struct {
	TargetFile    string        // path to the .nix file to optimize (required)
	EvalExpr      string        // optional Nix expression to evaluate (e.g. importing TargetFile)
	EvalFile      string        // optional separate Nix file to evaluate (if empty and EvalExpr empty, evaluates TargetFile)
	EvalAttr      string        // optional attribute inside EvalFile / TargetFile (or EvalExpr) to evaluate
	Evaluator     string        // "nix" (default) or "iets"
	Target        string        // E-Graph cost model target: "nix", "iets", or "both" (defaults to Evaluator)
	IncludeUnsafe bool          // also try opt-in advisory lint fixes (e.g. PERF233)
	Strict        bool          // pass --strict to iets eval for deep value parity checking
	Apply         bool          // write the winning parity-verified patch to TargetFile (unless DryRun is true)
	DryRun        bool          // never modify TargetFile permanently; preview unified diff only
	MaxCandidates int           // maximum candidate patch sets to evaluate (0 = default 8)
	Runs          int           // measured evaluation runs per baseline/candidate (0 = default 1)
	Impure        bool          // pass --impure to evaluator
	WorkDir       string        // working directory for evaluation (defaults to cwd)
	Timeout       time.Duration // optional per-evaluation timeout

	// ExtraCandidates injects caller-supplied speculative patches (e.g. LLM-proposed or test patches)
	// into the differential parity oracle and benchmark tournament.
	ExtraCandidates []PatchSpec
}

// PatchSpec describes one speculative candidate patch to test in the autotune loop.
type PatchSpec struct {
	Name        string   `json:"name"`
	Strategy    string   `json:"strategy"` // "lint-safe", "superopt", "lint-unsafe", "combined", "combined-unsafe", "custom"
	Description string   `json:"description"`
	Rules       []string `json:"rules,omitempty"`
	Source      []byte   `json:"-"`
}

// CandidateResult records the differential parity verification and benchmark outcome for one candidate patch.
type CandidateResult struct {
	Name           string                 `json:"name"`
	Strategy       string                 `json:"strategy"`
	Description    string                 `json:"description"`
	Rules          []string               `json:"rules,omitempty"`
	Status         string                 `json:"status"` // "selected", "verified_improved", "no_improvement", "regressed", "rejected_parity", "rejected_error"
	ParityPassed   bool                   `json:"parity_passed"`
	ExitCode       int                    `json:"exit_code"`
	BaselineHash   string                 `json:"baseline_hash"`
	CandidateHash  string                 `json:"candidate_hash"`
	RejectedReason string                 `json:"rejected_reason,omitempty"`
	Score          float64                `json:"score"`
	WallDeltaPct   float64                `json:"wall_delta_pct"`
	AllocDeltaPct  float64                `json:"alloc_delta_pct"`
	CallsDeltaPct  float64                `json:"calls_delta_pct"`
	ThunksDeltaPct float64                `json:"thunks_delta_pct"`
	Diff           string                 `json:"diff,omitempty"`
	Profile        *profile.ProfileResult `json:"profile,omitempty"`
	Comparison     *compare.Result        `json:"comparison,omitempty"`
	Source         []byte                 `json:"-"`
}

// Report is the complete output of an autonomous speculative optimization run.
type Report struct {
	SchemaVersion string                 `json:"schema_version"`
	Timestamp     string                 `json:"timestamp"`
	TargetFile    string                 `json:"target_file"`
	EvalTarget    string                 `json:"eval_target"`
	Evaluator     string                 `json:"evaluator"`
	CostTarget    string                 `json:"cost_target"`
	Applied       bool                   `json:"applied"`
	DryRun        bool                   `json:"dry_run"`
	Baseline      *profile.ProfileResult `json:"baseline"`
	Candidates    []CandidateResult      `json:"candidates"`
	Winner        *CandidateResult       `json:"winner,omitempty"`
	DurationMs    float64                `json:"duration_ms"`
}

// Run executes the closed-loop autonomous speculative optimization pipeline:
//  1. Measures the baseline evaluation via profile.Run (capturing StdoutHash + deterministic counters + wall time).
//  2. Generates candidate patch sets (lint safe, superopt E-Graph, opt-in lint unsafe, combined, plus ExtraCandidates).
//  3. Safely evaluates each candidate without leaving TargetFile corrupted on error/failure.
//  4. Enforces a strict differential parity oracle (ExitCode == 0 && StdoutHash == baseline.StdoutHash).
//  5. Compares surviving candidates via compare.Compare and selects the best strictly improving candidate.
//  6. Optionally writes the winning patch to TargetFile if Apply && !DryRun.
func Run(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()

	if strings.TrimSpace(opts.TargetFile) == "" {
		return nil, fmt.Errorf("autotune: TargetFile is required")
	}
	absTarget, err := filepath.Abs(opts.TargetFile)
	if err != nil {
		return nil, fmt.Errorf("autotune: resolve target path: %w", err)
	}
	st, err := os.Stat(absTarget)
	if err != nil {
		return nil, fmt.Errorf("autotune: stat %s: %w", absTarget, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("autotune: TargetFile %s is a directory, expected a .nix file", absTarget)
	}
	origSrc, err := os.ReadFile(absTarget)
	if err != nil {
		return nil, fmt.Errorf("autotune: read %s: %w", absTarget, err)
	}
	origMode := st.Mode().Perm()
	if origMode == 0 {
		origMode = 0o644
	}

	evaluator := normalizeEvaluator(opts.Evaluator)
	costTarget := resolveCostTarget(opts.Target, evaluator)
	if opts.MaxCandidates <= 0 {
		opts.MaxCandidates = 8
	}
	if opts.Runs <= 0 {
		opts.Runs = 1
	}
	if opts.WorkDir == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.WorkDir = wd
		}
	}

	// Determine whether we can evaluate candidates via temporary sibling copies (when evaluating
	// TargetFile directly) or must temporarily swap TargetFile with guaranteed defer restore.
	useTempCopy := canUseTempCopy(absTarget, opts)

	// Step 1: Measure baseline evaluation.
	baseProfOpts := buildProfileOptions(opts, evaluator, absTarget)
	baseline, err := profile.Run(ctx, baseProfOpts)
	if err != nil {
		return nil, fmt.Errorf("autotune: baseline evaluation failed: %w", err)
	}
	if baseline.ExitCode != 0 {
		return nil, fmt.Errorf("autotune: baseline evaluation exited with code %d: %s", baseline.ExitCode, baseline.StderrPreview)
	}

	rep := &Report{
		SchemaVersion: "1",
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
		TargetFile:    opts.TargetFile,
		EvalTarget:    describeEvalTarget(opts),
		Evaluator:     evaluator,
		CostTarget:    costTarget,
		DryRun:        opts.DryRun,
		Baseline:      baseline,
	}

	// Step 2: Generate candidate patch sets.
	specs := generateCandidates(ctx, absTarget, origSrc, opts, costTarget)

	// Step 3 & 4 & 5: Evaluate each candidate safely, apply strict differential parity oracle, and score.
	bestIdx := -1
	for _, spec := range specs {
		res := evaluateCandidate(ctx, absTarget, origSrc, origMode, useTempCopy, opts, evaluator, baseline, spec)
		rep.Candidates = append(rep.Candidates, res)
		idx := len(rep.Candidates) - 1
		if res.Status == "verified_improved" {
			if bestIdx < 0 || betterCandidate(rep.Candidates[idx], rep.Candidates[bestIdx]) {
				bestIdx = idx
			}
		}
	}

	if bestIdx >= 0 {
		rep.Candidates[bestIdx].Status = "selected"
		winnerCopy := rep.Candidates[bestIdx]
		rep.Winner = &winnerCopy

		if opts.Apply && !opts.DryRun {
			if err := os.WriteFile(absTarget, winnerCopy.Source, origMode); err != nil {
				return nil, fmt.Errorf("autotune: write winning patch to %s: %w", absTarget, err)
			}
			rep.Applied = true
		}
	}

	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func normalizeEvaluator(ev string) string {
	if strings.ToLower(strings.TrimSpace(ev)) == "iets" {
		return "iets"
	}
	return "nix"
}

func resolveCostTarget(req, evaluator string) string {
	t := strings.ToLower(strings.TrimSpace(req))
	if t == "" {
		if evaluator == "iets" {
			t = egraph.TargetIets
		} else {
			t = egraph.TargetNix
		}
	}
	return egraph.CostModelForTarget(t).Target
}

func canUseTempCopy(absTarget string, opts Options) bool {
	if strings.TrimSpace(opts.EvalExpr) != "" {
		return false
	}
	if strings.TrimSpace(opts.EvalFile) == "" {
		return true
	}
	absEval, err := filepath.Abs(opts.EvalFile)
	if err != nil {
		return false
	}
	return filepath.Clean(absEval) == filepath.Clean(absTarget)
}

func describeEvalTarget(opts Options) string {
	switch {
	case strings.TrimSpace(opts.EvalExpr) != "":
		if opts.EvalAttr != "" {
			return fmt.Sprintf("(%s).%s", opts.EvalExpr, opts.EvalAttr)
		}
		return opts.EvalExpr
	case strings.TrimSpace(opts.EvalFile) != "":
		if opts.EvalAttr != "" {
			return fmt.Sprintf("%s#%s", opts.EvalFile, opts.EvalAttr)
		}
		return opts.EvalFile
	default:
		if opts.EvalAttr != "" {
			return fmt.Sprintf("%s#%s", opts.TargetFile, opts.EvalAttr)
		}
		return opts.TargetFile
	}
}

func buildProfileOptions(opts Options, evaluator, evalFilePath string) profile.Options {
	po := profile.Options{
		Evaluator:    evaluator,
		UseEvalCache: false,
		Impure:       opts.Impure,
		Freq:         99,
		AutoResample: false,
		TraceIFD:     true,
		Runs:         opts.Runs,
		TopN:         15,
		WorkDir:      opts.WorkDir,
		Timeout:      opts.Timeout,
	}

	var extra []string
	if evaluator == "iets" && opts.Strict {
		extra = append(extra, "--strict")
	}

	switch {
	case strings.TrimSpace(opts.EvalExpr) != "":
		expr := opts.EvalExpr
		if strings.TrimSpace(opts.EvalAttr) != "" {
			expr = fmt.Sprintf("(%s).%s", expr, strings.TrimSpace(opts.EvalAttr))
		}
		po.Expr = expr
	default:
		fileToEval := evalFilePath
		if strings.TrimSpace(opts.EvalFile) != "" {
			// If evaluating a different wrapper file, keep EvalFile; if evaluating TargetFile directly, use evalFilePath.
			if absEval, err := filepath.Abs(opts.EvalFile); err == nil {
				if absT, err2 := filepath.Abs(opts.TargetFile); err2 == nil && filepath.Clean(absEval) != filepath.Clean(absT) {
					fileToEval = absEval
				}
			}
		}
		po.File = fileToEval
		if attr := strings.TrimSpace(opts.EvalAttr); attr != "" {
			if evaluator == "iets" {
				extra = append(extra, "--attr", attr)
			} else {
				po.Installable = attr
			}
		}
	}

	po.ExtraNixArgs = extra
	return po
}

// generateCandidates builds a deduplicated list of speculative patch sets:
// (a) deterministic lint safe fixes, (b) superopt E-Graph rewrites, (c) opt-in lint unsafe fixes,
// (d) combined lint + superopt patches, and (e) caller-supplied ExtraCandidates.
func generateCandidates(ctx context.Context, absTarget string, origSrc []byte, opts Options, costTarget string) []PatchSpec {
	var specs []PatchSpec
	seen := map[string]bool{string(origSrc): true}

	addAuto := func(spec PatchSpec) {
		if len(spec.Source) == 0 {
			return
		}
		key := string(spec.Source)
		if seen[key] {
			return
		}
		// Only auto-generated candidates must parse cleanly before entering the tournament;
		// ExtraCandidates bypass this check so tests/callers can verify parity rejection on broken patches.
		chk := nixparse.ParseBytes(absTarget, spec.Source)
		if len(chk.Errors) > 0 || chk.Root == nil {
			return
		}
		seen[key] = true
		specs = append(specs, spec)
	}

	parsed := nixparse.ParseBytes(absTarget, origSrc)
	var initialDiags []lint.Diagnostic
	if len(parsed.Errors) == 0 && parsed.Root != nil {
		initialDiags = lint.AnalyzeFile(parsed, lint.Options{})
	}

	// (a) Deterministic lint safe fixes.
	var lintSafeSrc []byte
	var lintSafeRules []string
	if len(initialDiags) > 0 {
		lintSafeRules = collectFixRules(initialDiags, false)
		nextSrc, _, applied, _ := lint.ApplyFixesConverge(absTarget, origSrc, initialDiags, lint.Options{}, false, 5)
		if applied > 0 && string(nextSrc) != string(origSrc) {
			lintSafeSrc = nextSrc
			addAuto(PatchSpec{
				Name:        "lint-safe",
				Strategy:    "lint-safe",
				Description: fmt.Sprintf("Deterministic safe lint auto-fixes (%d edits: %s)", applied, joinLimited(lintSafeRules, 6)),
				Rules:       lintSafeRules,
				Source:      lintSafeSrc,
			})
		}
	}

	// (b) E-Graph superoptimization rewrites targeting costTarget.
	superSrc, superRules, superApplied, superDrop := runSuperoptOnBytes(ctx, absTarget, origSrc, costTarget)
	if superApplied > 0 && string(superSrc) != string(origSrc) {
		addAuto(PatchSpec{
			Name:        "superopt-" + costTarget,
			Strategy:    "superopt",
			Description: fmt.Sprintf("E-Graph superoptimization for %s (%d rewrites, est. cost drop %.0f)", costTarget, superApplied, superDrop),
			Rules:       superRules,
			Source:      superSrc,
		})
	}

	// (c) Opt-in lint unsafe fixes (e.g. PERF233 foldl' WHNF seq insertion).
	var lintUnsafeSrc []byte
	var lintUnsafeRules []string
	if opts.IncludeUnsafe && len(initialDiags) > 0 {
		lintUnsafeRules = collectFixRules(initialDiags, true)
		nextSrc, _, applied, _ := lint.ApplyFixesConverge(absTarget, origSrc, initialDiags, lint.Options{}, true, 5)
		if applied > 0 && string(nextSrc) != string(origSrc) {
			lintUnsafeSrc = nextSrc
			addAuto(PatchSpec{
				Name:        "lint-unsafe",
				Strategy:    "lint-unsafe",
				Description: fmt.Sprintf("Safe + opt-in advisory lint fixes (%d edits: %s)", applied, joinLimited(lintUnsafeRules, 6)),
				Rules:       lintUnsafeRules,
				Source:      lintUnsafeSrc,
			})
		}
	}

	// (d) Combined patches: lint -> superopt -> lint, and superopt -> lint.
	if len(lintSafeSrc) > 0 {
		combSrc, combSuperRules, combSuperApplied, _ := runSuperoptOnBytes(ctx, absTarget, lintSafeSrc, costTarget)
		if combSuperApplied > 0 {
			// Run one more safe lint convergence pass in case superopt unlocked a new lint fix.
			if rp := nixparse.ParseBytes(absTarget, combSrc); len(rp.Errors) == 0 && rp.Root != nil {
				d2 := lint.AnalyzeFile(rp, lint.Options{})
				if s2, _, a2, _ := lint.ApplyFixesConverge(absTarget, combSrc, d2, lint.Options{}, false, 3); a2 > 0 {
					combSrc = s2
				}
			}
			mergedRules := mergeUniqueStrings(lintSafeRules, combSuperRules)
			addAuto(PatchSpec{
				Name:        "combined",
				Strategy:    "combined",
				Description: fmt.Sprintf("Combined lint-safe + E-Graph superopt (%s)", costTarget),
				Rules:       mergedRules,
				Source:      combSrc,
			})
		}
	}
	if len(superSrc) > 0 {
		if rp := nixparse.ParseBytes(absTarget, superSrc); len(rp.Errors) == 0 && rp.Root != nil {
			d2 := lint.AnalyzeFile(rp, lint.Options{})
			if s2, _, a2, _ := lint.ApplyFixesConverge(absTarget, superSrc, d2, lint.Options{}, false, 5); a2 > 0 {
				mergedRules := mergeUniqueStrings(superRules, collectFixRules(d2, false))
				addAuto(PatchSpec{
					Name:        "superopt-then-lint",
					Strategy:    "combined",
					Description: fmt.Sprintf("Combined E-Graph superopt (%s) -> lint-safe", costTarget),
					Rules:       mergedRules,
					Source:      s2,
				})
			}
		}
	}
	if opts.IncludeUnsafe && len(lintUnsafeSrc) > 0 {
		combSrc, combSuperRules, combSuperApplied, _ := runSuperoptOnBytes(ctx, absTarget, lintUnsafeSrc, costTarget)
		if combSuperApplied > 0 {
			if rp := nixparse.ParseBytes(absTarget, combSrc); len(rp.Errors) == 0 && rp.Root != nil {
				d2 := lint.AnalyzeFile(rp, lint.Options{})
				if s2, _, a2, _ := lint.ApplyFixesConverge(absTarget, combSrc, d2, lint.Options{}, true, 3); a2 > 0 {
					combSrc = s2
				}
			}
			mergedRules := mergeUniqueStrings(lintUnsafeRules, combSuperRules)
			addAuto(PatchSpec{
				Name:        "combined-unsafe",
				Strategy:    "combined-unsafe",
				Description: fmt.Sprintf("Combined lint-unsafe + E-Graph superopt (%s)", costTarget),
				Rules:       mergedRules,
				Source:      combSrc,
			})
		}
	}

	// Trim auto-generated candidates if needed, while preserving room for explicit ExtraCandidates.
	maxAuto := opts.MaxCandidates - len(opts.ExtraCandidates)
	if maxAuto < 0 {
		maxAuto = 0
	}
	if len(specs) > maxAuto {
		specs = specs[:maxAuto]
	}

	// (e) Append caller-provided ExtraCandidates (including synthetic/broken patches for parity tests).
	for i, ex := range opts.ExtraCandidates {
		if len(specs) >= opts.MaxCandidates {
			break
		}
		if ex.Name == "" {
			ex.Name = fmt.Sprintf("custom-%d", i+1)
		}
		if ex.Strategy == "" {
			ex.Strategy = "custom"
		}
		specs = append(specs, ex)
	}

	return specs
}

func runSuperoptOnBytes(ctx context.Context, origPath string, src []byte, costTarget string) ([]byte, []string, int, float64) {
	tmpDir, err := os.MkdirTemp("", "nixperf-autotune-superopt-*")
	if err != nil {
		return nil, nil, 0, 0
	}
	defer os.RemoveAll(tmpDir)

	tmpFile := filepath.Join(tmpDir, filepath.Base(origPath))
	if err := os.WriteFile(tmpFile, src, 0o600); err != nil {
		return nil, nil, 0, 0
	}

	srep, err := superopt.Run(ctx, superopt.Options{
		Paths:  []string{tmpFile},
		Target: costTarget,
		Fix:    true,
	})
	if err != nil || srep == nil || srep.AppliedFixes == 0 {
		return nil, nil, 0, 0
	}

	out, err := os.ReadFile(tmpFile)
	if err != nil {
		return nil, nil, 0, 0
	}
	ruleSet := make(map[string]bool)
	var totalDrop float64
	for _, o := range srep.Optimizations {
		totalDrop += (o.OriginalCost - o.BestCost)
		for _, r := range o.RulesFired {
			ruleSet[r.Rule] = true
		}
	}
	var rules []string
	for r := range ruleSet {
		rules = append(rules, r)
	}
	sort.Strings(rules)
	return out, rules, srep.AppliedFixes, totalDrop
}

// evaluateCandidate runs one candidate patch safely, verifies strict behavioral parity,
// and compares performance metrics against the baseline.
func evaluateCandidate(
	ctx context.Context,
	absTarget string,
	origSrc []byte,
	origMode os.FileMode,
	useTempCopy bool,
	opts Options,
	evaluator string,
	baseline *profile.ProfileResult,
	spec PatchSpec,
) CandidateResult {
	res := CandidateResult{
		Name:         spec.Name,
		Strategy:     spec.Strategy,
		Description:  spec.Description,
		Rules:        spec.Rules,
		BaselineHash: baseline.StdoutHash,
		Diff:         lint.UnifiedDiff(opts.TargetFile, origSrc, spec.Source),
		Source:       spec.Source,
	}

	candProf, evalErr := runProfileForCandidate(ctx, absTarget, origSrc, origMode, useTempCopy, opts, evaluator, spec.Source)
	if evalErr != nil {
		res.Status = "rejected_error"
		res.ParityPassed = false
		res.ExitCode = -1
		res.RejectedReason = fmt.Sprintf("evaluation execution error: %v", evalErr)
		return res
	}

	res.Profile = candProf
	res.ExitCode = candProf.ExitCode
	res.CandidateHash = candProf.StdoutHash

	// Strict Differential Parity Oracle:
	// Reject ANY candidate with non-zero ExitCode OR mismatched StdoutHash.
	if candProf.ExitCode != 0 {
		res.Status = "rejected_error"
		res.ParityPassed = false
		msg := strings.TrimSpace(candProf.StderrPreview)
		if msg == "" {
			msg = "evaluation failed"
		}
		res.RejectedReason = fmt.Sprintf("non-zero exit code %d: %s", candProf.ExitCode, firstLine(msg))
		return res
	}
	if candProf.StdoutHash != baseline.StdoutHash {
		res.Status = "rejected_parity"
		res.ParityPassed = false
		res.RejectedReason = fmt.Sprintf("stdout hash mismatch (baseline=%s, candidate=%s)",
			shortHash(baseline.StdoutHash), shortHash(candProf.StdoutHash))
		return res
	}

	res.ParityPassed = true
	comp := compare.Compare(baseline, candProf, compare.Thresholds{})
	res.Comparison = comp

	score, improved, regressed, deltas := scoreCandidate(baseline, candProf, comp)
	res.Score = score
	res.WallDeltaPct = deltas.wallDeltaPct
	res.AllocDeltaPct = deltas.allocDeltaPct
	res.CallsDeltaPct = deltas.callsDeltaPct
	res.ThunksDeltaPct = deltas.thunksDeltaPct

	switch {
	case improved:
		res.Status = "verified_improved"
	case regressed:
		res.Status = "regressed"
		res.RejectedReason = fmt.Sprintf("performance regressed (alloc %+.1f%%, calls %+.1f%%, wall %+.1f%%)",
			deltas.allocDeltaPct, deltas.callsDeltaPct, deltas.wallDeltaPct)
	default:
		res.Status = "no_improvement"
		res.RejectedReason = "no strict reduction in allocations, calls, or wall time"
	}
	return res
}

// runProfileForCandidate evaluates candidateSrc safely:
//   - If useTempCopy is true, writes candidateSrc to a temporary sibling file (preserving relative imports)
//     and never modifies absTarget.
//   - Otherwise (when EvalExpr or another EvalFile imports absTarget), writes candidateSrc to absTarget
//     and unconditionally restores origSrc via defer so absTarget is NEVER left corrupted.
func runProfileForCandidate(
	ctx context.Context,
	absTarget string,
	origSrc []byte,
	origMode os.FileMode,
	useTempCopy bool,
	opts Options,
	evaluator string,
	candidateSrc []byte,
) (*profile.ProfileResult, error) {
	if useTempCopy {
		tmpPath, cleanup, err := writeTempSibling(absTarget, candidateSrc)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		po := buildProfileOptions(opts, evaluator, tmpPath)
		return profile.Run(ctx, po)
	}

	// External eval target imports absTarget directly: swap safely and unconditionally restore on exit.
	if err := os.WriteFile(absTarget, candidateSrc, origMode); err != nil {
		return nil, fmt.Errorf("write candidate to %s: %w", absTarget, err)
	}
	defer func() {
		_ = os.WriteFile(absTarget, origSrc, origMode)
	}()

	po := buildProfileOptions(opts, evaluator, absTarget)
	return profile.Run(ctx, po)
}

func writeTempSibling(absTarget string, content []byte) (string, func(), error) {
	dir := filepath.Dir(absTarget)
	f, err := os.CreateTemp(dir, ".nixperf-autotune-*.nix")
	if err == nil {
		path := f.Name()
		if _, werr := f.Write(content); werr != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return "", nil, werr
		}
		if cerr := f.Close(); cerr != nil {
			_ = os.Remove(path)
			return "", nil, cerr
		}
		return path, func() { _ = os.Remove(path) }, nil
	}

	// Fallback to system temp dir if target directory is read-only.
	tmpDir, derr := os.MkdirTemp("", "nixperf-autotune-*")
	if derr != nil {
		return "", nil, derr
	}
	path := filepath.Join(tmpDir, filepath.Base(absTarget))
	if werr := os.WriteFile(path, content, 0o600); werr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", nil, werr
	}
	return path, func() { _ = os.RemoveAll(tmpDir) }, nil
}

type metricDeltas struct {
	wallDeltaPct   float64
	allocDeltaPct  float64
	callsDeltaPct  float64
	thunksDeltaPct float64
}

// scoreCandidate computes a noise-resistant composite improvement score prioritizing
// deterministic evaluator counters (GC/arena bytes, function calls, thunks) alongside wall time.
func scoreCandidate(base, cand *profile.ProfileResult, comp *compare.Result) (float64, bool, bool, metricDeltas) {
	var d metricDeltas
	d.wallDeltaPct = pctDeltaFloat(base.WallMs, cand.WallMs)

	baseAlloc := base.Derived.GCTotalBytes
	candAlloc := cand.Derived.GCTotalBytes
	if baseAlloc == 0 && base.Derived.StructuredBytesTotal > 0 {
		baseAlloc = base.Derived.StructuredBytesTotal
		candAlloc = cand.Derived.StructuredBytesTotal
	}
	d.allocDeltaPct = pctDeltaInt64(baseAlloc, candAlloc)

	var baseCalls, candCalls, baseThunks, candThunks int64
	var baseVals, candVals, baseConcats, candConcats, baseCopies, candCopies int64
	if base.NixStats != nil && cand.NixStats != nil {
		baseCalls, candCalls = base.NixStats.NrFunctionCalls, cand.NixStats.NrFunctionCalls
		baseThunks, candThunks = base.NixStats.NrThunks, cand.NixStats.NrThunks
		baseVals, candVals = base.NixStats.Values.Number, cand.NixStats.Values.Number
		baseConcats, candConcats = base.NixStats.List.Concats, cand.NixStats.List.Concats
		baseCopies, candCopies = base.NixStats.NrOpUpdateValuesCopied, cand.NixStats.NrOpUpdateValuesCopied
	}
	d.callsDeltaPct = pctDeltaInt64(baseCalls, candCalls)
	d.thunksDeltaPct = pctDeltaInt64(baseThunks, candThunks)

	// Weighted reduction score (positive = better; e.g. -50% delta => +50.0 reduction).
	totalWeight := 0.0
	weightedSum := 0.0
	addTerm := func(weight float64, beforePositive bool, deltaPct float64) {
		if !beforePositive {
			return
		}
		totalWeight += weight
		weightedSum += weight * (-deltaPct)
	}
	addTerm(0.40, baseAlloc > 0, d.allocDeltaPct)
	addTerm(0.25, baseCalls > 0, d.callsDeltaPct)
	addTerm(0.15, baseThunks > 0, d.thunksDeltaPct)
	addTerm(0.20, base.WallMs > 0, d.wallDeltaPct)

	score := 0.0
	if totalWeight > 0 {
		score = weightedSum / totalWeight
	}

	detReduced := (baseAlloc > 0 && candAlloc < baseAlloc) ||
		(baseCalls > 0 && candCalls < baseCalls) ||
		(baseThunks > 0 && candThunks < baseThunks) ||
		(baseVals > 0 && candVals < baseVals) ||
		(baseConcats > 0 && candConcats < baseConcats) ||
		(baseCopies > 0 && candCopies < baseCopies)

	severeDetRegression := (baseAlloc > 0 && d.allocDeltaPct > 5.0) ||
		(baseCalls > 0 && d.callsDeltaPct > 5.0) ||
		(baseThunks > 0 && d.thunksDeltaPct > 5.0)

	wallStrictWin := base.WallMs > 0 && d.wallDeltaPct <= -5.0 &&
		(baseAlloc == 0 || d.allocDeltaPct <= 2.0) &&
		(baseCalls == 0 || d.callsDeltaPct <= 2.0) &&
		(baseThunks == 0 || d.thunksDeltaPct <= 2.0)

	improved := score > 0.0 && !severeDetRegression && (detReduced || wallStrictWin)
	regressed := !improved && (score < -1.0 || severeDetRegression || (comp != nil && comp.Verdict == "REGRESSED"))
	return score, improved, regressed, d
}

func betterCandidate(a, b CandidateResult) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if a.AllocDeltaPct != b.AllocDeltaPct {
		return a.AllocDeltaPct < b.AllocDeltaPct
	}
	if a.CallsDeltaPct != b.CallsDeltaPct {
		return a.CallsDeltaPct < b.CallsDeltaPct
	}
	if a.WallDeltaPct != b.WallDeltaPct {
		return a.WallDeltaPct < b.WallDeltaPct
	}
	return len(a.Diff) < len(b.Diff)
}

func collectFixRules(diags []lint.Diagnostic, includeUnsafe bool) []string {
	seen := make(map[string]bool)
	var out []string
	for _, d := range diags {
		if d.Fix == nil || len(d.Fix.Edits) == 0 {
			continue
		}
		if !d.Fix.Safe && !includeUnsafe {
			continue
		}
		if !seen[d.RuleID] {
			seen[d.RuleID] = true
			out = append(out, d.RuleID)
		}
	}
	sort.Strings(out)
	return out
}

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func joinLimited(items []string, limit int) string {
	if len(items) == 0 {
		return "none"
	}
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(items[:limit], ", "), len(items)-limit)
}

func pctDeltaFloat(before, after float64) float64 {
	if before == 0 {
		return 0
	}
	return 100.0 * (after - before) / before
}

func pctDeltaInt64(before, after int64) float64 {
	if before == 0 {
		return 0
	}
	return 100.0 * float64(after-before) / float64(before)
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	if h == "" {
		return "<empty>"
	}
	return h
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}
