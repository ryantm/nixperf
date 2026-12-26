package complexity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ryantm/nixperf/internal/nixparse"
)

// HuntOptions configures an autonomous Nix library complexity hunt.
type HuntOptions struct {
	File           string        // Path to the Nix file exporting an attrset of functions (or `{ lib }: ...`)
	LibFile        string        // Optional path to nixpkgs-style lib/default.nix (auto-detected if sibling default.nix exists)
	ImportExpr     string        // Optional custom Nix expression evaluating to the module attrset
	Evaluator      string        // "nix" (default) or "iets"
	Sizes          []int         // Input sizes to sweep per function (default [20, 40, 80, 160])
	Include        []string      // Optional allowlist of exported function names (empty = all)
	Exclude        []string      // Optional denylist of exported function names
	MaxFuncs       int           // Optional cap on number of functions to benchmark (0 = unlimited)
	TopN           int           // Maximum functions to highlight in summaries (default 20)
	Workers        int           // Concurrency for probing/benchmarking (default min(4, NumCPU))
	Strict         bool          // Pass --strict to evaluator (harnesses also force deep evaluation)
	Impure         bool          // Pass --impure where supported
	WorkDir        string        // Working directory for subprocesses
	PerFuncTimeout time.Duration // Per-function evaluation timeout (default 4s)
	Timeout        time.Duration // Overall hunt timeout (0 = none)
}

// HuntFinding holds the empirical asymptotic complexity result for a single exported function.
type HuntFinding struct {
	Name           string        `json:"name"`
	Line           int           `json:"line,omitempty"`
	Params         []string      `json:"params,omitempty"`
	InferredShapes []string      `json:"inferred_shapes,omitempty"`
	Harness        string        `json:"harness"`
	Sizes          []int         `json:"sizes"`
	OverallBigO    string        `json:"overall_big_o"`
	Superlinear    bool          `json:"superlinear"`
	DominantMetric string        `json:"dominant_metric"`
	DominantFit    ComplexityFit `json:"dominant_fit"`
	DurationMs     float64       `json:"duration_ms"`
	Report         *Report       `json:"report,omitempty"`
}

// HuntSkipped records an exported function that could not be safely auto-harnessed or evaluated.
type HuntSkipped struct {
	Name   string   `json:"name"`
	Line   int      `json:"line,omitempty"`
	Params []string `json:"params,omitempty"`
	Reason string   `json:"reason"`
}

// HuntReport is the ranked output of RunHunt.
type HuntReport struct {
	File             string        `json:"file"`
	Evaluator        string        `json:"evaluator"`
	Sizes            []int         `json:"sizes"`
	TotalExported    int           `json:"total_exported"`
	TestedCount      int           `json:"tested_count"`
	SkippedCount     int           `json:"skipped_count"`
	SuperlinearCount int           `json:"superlinear_count"`
	Superlinear      []HuntFinding `json:"superlinear"`
	LinearBaselines  []HuntFinding `json:"linear_baselines"`
	Skipped          []HuntSkipped `json:"skipped,omitempty"`
	DurationMs       float64       `json:"duration_ms"`
}

// inputShape describes a synthesized size-parameterized Nix argument.
type inputShape struct {
	label  string
	expr   string
	scales bool // true if expr depends on `n`
}

var (
	shapeListInt    = inputShape{label: "list<int>", expr: "(builtins.genList (i: i) n)", scales: true}
	shapeListIntAlt = inputShape{label: "list<int>(disjoint)", expr: "(builtins.genList (i: i + n) n)", scales: true}
	shapeListStr    = inputShape{label: "list<str>", expr: `(builtins.genList (i: "s${toString i}") n)`, scales: true}
	shapeListList   = inputShape{label: "list<list<int>>", expr: "(builtins.genList (i: [ i ]) n)", scales: true}
	shapeAttrsInt   = inputShape{label: "attrs<int>", expr: `(builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = i; }) n))`, scales: true}
	shapeAttrsList  = inputShape{label: "attrs<list<int>>", expr: `(builtins.listToAttrs (builtins.genList (i: { name = "k${toString i}"; value = [ i ]; }) n))`, scales: true}
	shapeStr        = inputShape{label: "str(len=n)", expr: `(builtins.concatStringsSep "" (builtins.genList (_: "a") n))`, scales: true}
	shapeStrConst   = inputShape{label: "str(const)", expr: `","`, scales: false}
	shapeIntN       = inputShape{label: "int(n)", expr: "n", scales: true}
	shapeIntZero    = inputShape{label: "int(0)", expr: "0", scales: false}
	shapeIntHalf    = inputShape{label: "int(n/2)", expr: "(n / 2)", scales: true}
	shapeIntNeg     = inputShape{label: "int(-1)", expr: "(-1)", scales: false}
	shapeBoolTrue   = inputShape{label: "bool(true)", expr: "true", scales: false}
	shapePred       = inputShape{label: "pred(x: x > 0)", expr: "(x: x > 0)", scales: false}
	shapePredFalse  = inputShape{label: "pred(x: x < 0)", expr: "(x: x < 0)", scales: false}
	shapePredTrue   = inputShape{label: "pred(x: x >= 0)", expr: "(x: x >= 0)", scales: false}
	shapeFn1Int     = inputShape{label: "fn(x: x + 1)", expr: "(x: x + 1)", scales: false}
	shapeFn1List    = inputShape{label: "fn(x: [x])", expr: "(x: [ x ])", scales: false}
	shapeFn1Str     = inputShape{label: `fn(x: "k...")`, expr: `(x: "k${toString x}")`, scales: false}
	shapeFn2Cmp     = inputShape{label: "cmp(a: b: a < b)", expr: "(a: b: a < b)", scales: false}
	shapeFn2Op      = inputShape{label: "op(a: b: a + b)", expr: "(a: b: a + b)", scales: false}
	shapeFn2Pred    = inputShape{label: "fn(i: x: x > 0)", expr: "(i: x: x > 0)", scales: false}
	shapeFn2StrInt  = inputShape{label: "fn(k: v: v + 1)", expr: "(k: v: v + 1)", scales: false}
	shapeFn2StrPred = inputShape{label: "fn(k: v: v > 0)", expr: "(k: v: v > 0)", scales: false}
	shapeInitInt    = inputShape{label: "init(0)", expr: "0", scales: false}
)

type astFuncMeta struct {
	Name          string
	Line          int
	Params        []string
	HasFormalArg  bool
	FormalNames   []string
	Body          nixparse.Expr
	TrailingHints []inputShape
	DirectBuiltin string
}

type astModuleMeta struct {
	ExpectsLib  bool
	HasFormals  bool
	HasEllipsis bool
	Funcs       map[string]*astFuncMeta
}

type harnessCandidate struct {
	shapes []inputShape
	call   string // Nix call expression using `mod` and `n`, e.g. `mod."unique" (builtins.genList (i: i) n)`
}

// RunHunt autonomously discovers exported functions in a Nix library file, infers
// safe size-parameterized input harnesses from AST/name heuristics and runtime probes,
// sweeps each function's deterministic complexity counters, and returns a ranked HuntReport.
func RunHunt(ctx context.Context, opts HuntOptions) (*HuntReport, error) {
	start := time.Now()
	if opts.File == "" && opts.ImportExpr == "" {
		return nil, fmt.Errorf("hunt requires File or ImportExpr")
	}

	sizes := opts.Sizes
	if len(sizes) == 0 {
		sizes = []int{20, 40, 80, 160}
	}
	if len(sizes) < 3 {
		return nil, fmt.Errorf("hunt requires at least 3 input sizes (got %d)", len(sizes))
	}
	sortedSizes := make([]int, len(sizes))
	copy(sortedSizes, sizes)
	sort.Ints(sortedSizes)

	evalKind := strings.ToLower(strings.TrimSpace(opts.Evaluator))
	if evalKind != "iets" {
		evalKind = "nix"
	}

	if opts.WorkDir == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.WorkDir = wd
		}
	}
	if opts.TopN <= 0 {
		opts.TopN = 20
	}
	if opts.PerFuncTimeout <= 0 {
		opts.PerFuncTimeout = 4 * time.Second
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 4 {
			workers = 4
		}
		if workers < 1 {
			workers = 1
		}
	}

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	var absFile string
	var astMeta *astModuleMeta
	if opts.File != "" {
		var err error
		absFile, err = filepath.Abs(opts.File)
		if err != nil {
			return nil, fmt.Errorf("resolve file path: %w", err)
		}
		if _, err := os.Stat(absFile); err != nil {
			return nil, fmt.Errorf("stat file %s: %w", absFile, err)
		}
		astMeta = parseLibraryAST(absFile)
	}

	moduleExpr, err := buildModuleImportExpr(absFile, opts.LibFile, opts.ImportExpr, astMeta)
	if err != nil {
		return nil, err
	}

	// iets defaults to pure evaluation mode, which blocks importing local files by absolute path.
	impure := opts.Impure || (evalKind == "iets" && opts.File != "")

	// Discover callable exported function names via runtime inspection.
	exportedNames, err := discoverExportedFunctions(ctx, evalKind, moduleExpr, opts.WorkDir, impure)
	if err != nil {
		return nil, fmt.Errorf("discover exported functions: %w", err)
	}

	includeSet := make(map[string]bool, len(opts.Include))
	for _, s := range opts.Include {
		if t := strings.TrimSpace(s); t != "" {
			includeSet[t] = true
		}
	}
	excludeSet := make(map[string]bool, len(opts.Exclude))
	for _, s := range opts.Exclude {
		if t := strings.TrimSpace(s); t != "" {
			excludeSet[t] = true
		}
	}

	var targetNames []string
	for _, name := range exportedNames {
		if len(includeSet) > 0 && !includeSet[name] {
			continue
		}
		if excludeSet[name] {
			continue
		}
		targetNames = append(targetNames, name)
	}
	if opts.MaxFuncs > 0 && len(targetNames) > opts.MaxFuncs {
		targetNames = targetNames[:opts.MaxFuncs]
	}

	type funcOutcome struct {
		finding *HuntFinding
		skipped *HuntSkipped
	}
	outcomes := make([]funcOutcome, len(targetNames))

	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for idx, fnName := range targetNames {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				outcomes[i] = funcOutcome{skipped: &HuntSkipped{Name: name, Reason: "cancelled"}}
				return
			}

			var meta *astFuncMeta
			if astMeta != nil {
				meta = astMeta.Funcs[name]
			}
			fnOpts := opts
			fnOpts.Impure = impure
			finding, skipped := huntSingleFunction(ctx, name, meta, moduleExpr, evalKind, sortedSizes, fnOpts)
			outcomes[i] = funcOutcome{finding: finding, skipped: skipped}
		}(idx, fnName)
	}
	wg.Wait()

	rep := &HuntReport{
		File:          opts.File,
		Evaluator:     evalKind,
		Sizes:         sortedSizes,
		TotalExported: len(exportedNames),
	}
	if rep.File == "" {
		rep.File = opts.ImportExpr
	}

	for _, o := range outcomes {
		if o.finding != nil {
			rep.TestedCount++
			if o.finding.Superlinear {
				rep.Superlinear = append(rep.Superlinear, *o.finding)
			} else {
				rep.LinearBaselines = append(rep.LinearBaselines, *o.finding)
			}
		} else if o.skipped != nil {
			rep.Skipped = append(rep.Skipped, *o.skipped)
		}
	}
	rep.SkippedCount = len(rep.Skipped)
	rep.SuperlinearCount = len(rep.Superlinear)

	// Rank superlinear findings worst-first: exponential -> higher exponent -> higher predicted 10K -> name.
	sort.Slice(rep.Superlinear, func(i, j int) bool {
		a, b := rep.Superlinear[i], rep.Superlinear[j]
		aExp := a.DominantFit.ExpBase > 0
		bExp := b.DominantFit.ExpBase > 0
		if aExp != bExp {
			return aExp
		}
		if aExp && bExp && a.DominantFit.ExpBase != b.DominantFit.ExpBase {
			return a.DominantFit.ExpBase > b.DominantFit.ExpBase
		}
		sa := math.Max(a.DominantFit.Exponent, a.DominantFit.TailExponent)
		sb := math.Max(b.DominantFit.Exponent, b.DominantFit.TailExponent)
		if math.Abs(sa-sb) > 0.05 {
			return sa > sb
		}
		if a.DominantFit.Predicted10K != b.DominantFit.Predicted10K {
			return a.DominantFit.Predicted10K > b.DominantFit.Predicted10K
		}
		return a.Name < b.Name
	})

	sort.Slice(rep.LinearBaselines, func(i, j int) bool {
		a, b := rep.LinearBaselines[i], rep.LinearBaselines[j]
		sa := math.Max(a.DominantFit.Exponent, a.DominantFit.TailExponent)
		sb := math.Max(b.DominantFit.Exponent, b.DominantFit.TailExponent)
		if math.Abs(sa-sb) > 0.05 {
			return sa > sb
		}
		return a.Name < b.Name
	})

	sort.Slice(rep.Skipped, func(i, j int) bool {
		return rep.Skipped[i].Name < rep.Skipped[j].Name
	})

	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func huntSingleFunction(
	ctx context.Context,
	name string,
	meta *astFuncMeta,
	moduleExpr string,
	evalKind string,
	sizes []int,
	opts HuntOptions,
) (*HuntFinding, *HuntSkipped) {
	fnStart := time.Now()
	candidates := synthesizeCandidates(name, meta)
	if len(candidates) == 0 {
		return nil, &HuntSkipped{Name: name, Line: metaLine(meta), Params: metaParams(meta), Reason: "no candidate harness synthesized"}
	}

	probeTimeout := opts.PerFuncTimeout
	if probeTimeout > 2*time.Second {
		probeTimeout = 2 * time.Second
	}

	var chosen *harnessCandidate
	var lastErr string
	for i := range candidates {
		c := &candidates[i]
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		ok, reason := probeCandidate(pctx, evalKind, moduleExpr, c.call, opts.WorkDir, opts.Impure)
		cancel()
		if ok {
			chosen = c
			break
		}
		lastErr = reason
		if ctx.Err() != nil {
			return nil, &HuntSkipped{Name: name, Line: metaLine(meta), Params: metaParams(meta), Reason: "cancelled"}
		}
	}

	if chosen == nil {
		if lastErr == "" {
			lastErr = "no candidate harness evaluated to a saturated value"
		}
		return nil, &HuntSkipped{
			Name:   name,
			Line:   metaLine(meta),
			Params: metaParams(meta),
			Reason: lastErr,
		}
	}

	harnessExpr := fmt.Sprintf("n: let mod = %s; in builtins.deepSeq (%s) true", moduleExpr, chosen.call)

	runSizes := sizes
	rctx, cancel := context.WithTimeout(ctx, opts.PerFuncTimeout)
	compRep, err := Run(rctx, Options{
		Expr:      harnessExpr,
		Evaluator: evalKind,
		Sizes:     runSizes,
		Strict:    true,
		Impure:    opts.Impure,
		TopN:      5,
		WorkDir:   opts.WorkDir,
	})
	cancel()

	// If full sweep timed out (e.g. exponential/cubic blowup at N=160), retry once on small sizes [4, 7, 10, 13]!
	if err != nil && ctx.Err() == nil && (rctx.Err() == context.DeadlineExceeded || strings.Contains(err.Error(), "deadline exceeded") || strings.Contains(err.Error(), "killed")) {
		smallSizes := []int{4, 7, 10, 13}
		rctx2, cancel2 := context.WithTimeout(ctx, opts.PerFuncTimeout)
		compRep2, err2 := Run(rctx2, Options{
			Expr:      harnessExpr,
			Evaluator: evalKind,
			Sizes:     smallSizes,
			Strict:    true,
			Impure:    opts.Impure,
			TopN:      5,
			WorkDir:   opts.WorkDir,
		})
		cancel2()
		if err2 == nil {
			compRep = compRep2
			runSizes = smallSizes
			err = nil
		}
	}

	if err != nil {
		reason := err.Error()
		if len(reason) > 160 {
			reason = reason[:157] + "..."
		}
		return nil, &HuntSkipped{
			Name:   name,
			Line:   metaLine(meta),
			Params: metaParams(meta),
			Reason: reason,
		}
	}

	domMetric, domFit, overallBigO, isSuper := pickDominantComplexity(compRep)
	sanitizeFit(&domFit)
	sanitizeReport(compRep)

	shapeLabels := make([]string, len(chosen.shapes))
	for i, s := range chosen.shapes {
		shapeLabels[i] = s.label
	}

	return &HuntFinding{
		Name:           name,
		Line:           metaLine(meta),
		Params:         metaParams(meta),
		InferredShapes: shapeLabels,
		Harness:        harnessExpr,
		Sizes:          runSizes,
		OverallBigO:    overallBigO,
		Superlinear:    isSuper,
		DominantMetric: domMetric,
		DominantFit:    domFit,
		DurationMs:     float64(time.Since(fnStart).Microseconds()) / 1000.0,
		Report:         compRep,
	}, nil
}

func pickDominantComplexity(rep *Report) (metric string, fit ComplexityFit, bigO string, superlinear bool) {
	if rep == nil {
		return "", ComplexityFit{BigO: "O(1)"}, "O(1)", false
	}
	bestScore := -1.0
	bigO = rep.OverallBigO
	if bigO == "" {
		bigO = "O(1)"
	}

	consider := func(name string, f ComplexityFit) {
		score := math.Max(f.Exponent, f.TailExponent)
		if f.ExpBase > 0 {
			score = 100.0 + f.ExpBase
		}
		if f.Superlinear && !superlinear {
			superlinear = true
			bestScore = score
			metric = name
			fit = f
			bigO = f.BigO
			return
		}
		if f.Superlinear == superlinear && score > bestScore {
			bestScore = score
			metric = name
			fit = f
			bigO = f.BigO
		}
	}

	for _, gm := range rep.GlobalMetrics {
		if gm.Name == "wall_ms" || gm.Name == "gc.totalBytes" {
			continue
		}
		consider(gm.Name, gm.Fit)
	}
	for _, fn := range rep.SuperlinearFuncs {
		consider("fn:"+fn.Name, fn.Fit)
	}
	for _, po := range rep.SuperlinearPrimOps {
		consider("primop:"+po.Name, po.Fit)
	}

	if metric == "" && len(rep.GlobalMetrics) > 0 {
		metric = rep.GlobalMetrics[0].Name
		fit = rep.GlobalMetrics[0].Fit
		bigO = fit.BigO
	}
	return metric, fit, bigO, superlinear
}

// sanitizeFit ensures all float64 values are finite so encoding/json never fails on +Inf/NaN.
func sanitizeFit(f *ComplexityFit) {
	clamp := func(v float64) float64 {
		if math.IsNaN(v) {
			return 0
		}
		if math.IsInf(v, 1) {
			return 1e300
		}
		if math.IsInf(v, -1) {
			return -1e300
		}
		return v
	}
	f.Exponent = clamp(f.Exponent)
	f.TailExponent = clamp(f.TailExponent)
	f.Coeff = clamp(f.Coeff)
	f.R2 = clamp(f.R2)
	f.ExpBase = clamp(f.ExpBase)
	f.Predicted1K = clamp(f.Predicted1K)
	f.Predicted10K = clamp(f.Predicted10K)
	for i := range f.Samples {
		f.Samples[i] = clamp(f.Samples[i])
	}
}

func sanitizeReport(rep *Report) {
	if rep == nil {
		return
	}
	for i := range rep.GlobalMetrics {
		sanitizeFit(&rep.GlobalMetrics[i].Fit)
	}
	for i := range rep.SuperlinearFuncs {
		sanitizeFit(&rep.SuperlinearFuncs[i].Fit)
	}
	for i := range rep.TopFunctions {
		sanitizeFit(&rep.TopFunctions[i].Fit)
	}
	for i := range rep.SuperlinearPrimOps {
		sanitizeFit(&rep.SuperlinearPrimOps[i].Fit)
	}
}

func metaLine(m *astFuncMeta) int {
	if m == nil {
		return 0
	}
	return m.Line
}

func metaParams(m *astFuncMeta) []string {
	if m == nil || len(m.Params) == 0 {
		return nil
	}
	out := make([]string, len(m.Params))
	copy(out, m.Params)
	return out
}

// nixPathExpr produces a safe Nix path expression `/. + "/abs/path"` that works
// for arbitrary absolute paths (including spaces or special characters) in both Nix and iets.
func nixPathExpr(absPath string) string {
	cleaned := filepath.Clean(absPath)
	return fmt.Sprintf("(/. + %s)", nixStringLiteral(cleaned))
}

func nixStringLiteral(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				b.WriteString(`\$`)
			} else {
				b.WriteByte('$')
			}
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func buildModuleImportExpr(absFile, libFile, importExpr string, astMeta *astModuleMeta) (string, error) {
	if strings.TrimSpace(importExpr) != "" {
		return "(" + importExpr + ")", nil
	}
	fileExpr := nixPathExpr(absFile)
	if astMeta != nil && astMeta.ExpectsLib {
		resolvedLib := libFile
		if resolvedLib == "" {
			sibling := filepath.Join(filepath.Dir(absFile), "default.nix")
			if filepath.Base(absFile) != "default.nix" {
				if _, err := os.Stat(sibling); err == nil {
					resolvedLib = sibling
				}
			}
		}
		if resolvedLib != "" {
			absLib, err := filepath.Abs(resolvedLib)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("(let _lib = import %s; in (import %s) { lib = _lib; })", nixPathExpr(absLib), fileExpr), nil
		}
		return fmt.Sprintf("((import %s) { lib = {}; })", fileExpr), nil
	}
	if astMeta != nil && astMeta.HasFormals {
		return fmt.Sprintf("((import %s) {})", fileExpr), nil
	}
	return fmt.Sprintf("(let _raw = import %s; in if builtins.isFunction _raw then _raw {} else _raw)", fileExpr), nil
}

func discoverExportedFunctions(ctx context.Context, evalKind, moduleExpr, workDir string, impure bool) ([]string, error) {
	expr := fmt.Sprintf(
		`let mod = %s; in builtins.filter (k: let r = builtins.tryEval (builtins.isFunction mod.${k}); in r.success && r.value) (builtins.attrNames mod)`,
		moduleExpr,
	)
	out, err := evalJSONExpr(ctx, evalKind, expr, workDir, impure)
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		return nil, fmt.Errorf("parse exported function names (%s): %w", strings.TrimSpace(string(out)), err)
	}
	sort.Strings(names)
	return names, nil
}

func probeCandidate(ctx context.Context, evalKind, moduleExpr, callExpr, workDir string, impure bool) (bool, string) {
	expr := fmt.Sprintf(
		`let n = 4; mod = %s; r = builtins.tryEval (let v = %s; in if builtins.isFunction v then false else builtins.deepSeq v true); in r.success && r.value`,
		moduleExpr, callExpr,
	)
	out, err := evalRawExpr(ctx, evalKind, expr, workDir, impure)
	if err != nil {
		msg := strings.TrimSpace(err.Error())
		if idx := strings.LastIndex(msg, "error:"); idx >= 0 {
			msg = strings.TrimSpace(msg[idx:])
		}
		if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
			msg = strings.TrimSpace(msg[:nl])
		}
		if len(msg) > 140 {
			msg = msg[:137] + "..."
		}
		return false, msg
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "true" {
		return true, ""
	}
	return false, "probe returned " + trimmed + " (unsatisfied arity or threw)"
}

func evalJSONExpr(ctx context.Context, evalKind, expr, workDir string, impure bool) ([]byte, error) {
	var cmd *exec.Cmd
	if evalKind == "iets" {
		args := []string{"eval", "--no-cache", "--workers", "1", "--strict", "--json"}
		if impure {
			args = append(args, "--impure")
		}
		args = append(args, "-E", expr)
		cmd = exec.CommandContext(ctx, "iets", args...)
		cmd.Env = append(os.Environ(), "IETS_PROGRESS=0")
	} else {
		args := []string{"--eval", "--strict", "--json", "--option", "eval-cache", "false", "-E", expr}
		cmd = exec.CommandContext(ctx, "nix-instantiate", args...)
	}
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func evalRawExpr(ctx context.Context, evalKind, expr, workDir string, impure bool) ([]byte, error) {
	var cmd *exec.Cmd
	if evalKind == "iets" {
		args := []string{"eval", "--no-cache", "--workers", "1", "--strict"}
		if impure {
			args = append(args, "--impure")
		}
		args = append(args, "-E", expr)
		cmd = exec.CommandContext(ctx, "iets", args...)
		cmd.Env = append(os.Environ(), "IETS_PROGRESS=0")
	} else {
		args := []string{"--eval", "--strict", "--option", "eval-cache", "false", "-E", expr}
		cmd = exec.CommandContext(ctx, "nix-instantiate", args...)
	}
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// parseLibraryAST extracts top-level exported function parameter metadata from a Nix file.
func parseLibraryAST(path string) *astModuleMeta {
	f, err := nixparse.ParseFile(path)
	if err != nil || f == nil || f.Root == nil {
		return nil
	}
	meta := &astModuleMeta{
		Funcs: make(map[string]*astFuncMeta),
	}

	cur := nixparse.UnwrapParen(f.Root)
	if lam, ok := cur.(*nixparse.LambdaExpr); ok {
		if lam.HasFormals {
			meta.HasFormals = true
			meta.HasEllipsis = lam.HasEllipsis
			for _, formal := range lam.Formals {
				if formal.Name == "lib" {
					meta.ExpectsLib = true
				}
			}
		}
		cur = nixparse.UnwrapParen(lam.Body)
	}

	// Collect any let-bound expressions so exported aliases/inherits can resolve their definitions.
	letBindings := make(map[string]nixparse.Expr)
	for {
		cur = nixparse.UnwrapParen(cur)
		switch n := cur.(type) {
		case *nixparse.LetExpr:
			for _, b := range n.Bindings {
				if ab, ok := b.(*nixparse.AttrBinding); ok && len(ab.Path) == 1 && !ab.Path[0].IsDynamic {
					letBindings[ab.Path[0].Static] = ab.Value
				}
			}
			cur = n.Body
		case *nixparse.WithExpr:
			cur = n.Body
		case *nixparse.AssertExpr:
			cur = n.Body
		default:
			goto doneUnwrap
		}
	}
doneUnwrap:

	attrSet, ok := cur.(*nixparse.AttrSetExpr)
	if !ok {
		return meta
	}

	lineOf := func(sp nixparse.Span) int {
		if f.Lines == nil {
			return 0
		}
		return f.Lines.LineCol(sp.Start).Line
	}

	for _, b := range attrSet.Bindings {
		switch nb := b.(type) {
		case *nixparse.AttrBinding:
			if len(nb.Path) != 1 || nb.Path[0].IsDynamic {
				continue
			}
			name := nb.Path[0].Static
			fm := extractFuncMeta(name, lineOf(nb.Span), nb.Value, letBindings)
			meta.Funcs[name] = fm
		case *nixparse.InheritBinding:
			fromBuiltins := false
			if nb.From != nil {
				if p, ok := nixparse.StaticCallPath(nb.From); ok && p == "builtins" {
					fromBuiltins = true
				}
			}
			for _, seg := range nb.Attrs {
				if seg.IsDynamic || seg.Static == "" {
					continue
				}
				name := seg.Static
				if fromBuiltins {
					meta.Funcs[name] = &astFuncMeta{
						Name:          name,
						Line:          lineOf(nb.Span),
						DirectBuiltin: name,
					}
				} else if expr, ok := letBindings[name]; ok {
					meta.Funcs[name] = extractFuncMeta(name, lineOf(nb.Span), expr, letBindings)
				}
			}
		}
	}

	return meta
}

func extractFuncMeta(name string, line int, val nixparse.Expr, letBindings map[string]nixparse.Expr) *astFuncMeta {
	fm := &astFuncMeta{
		Name: name,
		Line: line,
	}

	cur := nixparse.UnwrapParen(val)
	// Resolve simple alias to let-binding.
	if id, ok := cur.(*nixparse.Ident); ok {
		if target, exists := letBindings[id.Name]; exists {
			cur = nixparse.UnwrapParen(target)
		}
	}

	// Unwrap nested lambdas.
	for {
		cur = nixparse.UnwrapParen(cur)
		lam, ok := cur.(*nixparse.LambdaExpr)
		if !ok {
			break
		}
		if lam.HasFormals {
			fm.HasFormalArg = true
			for _, f := range lam.Formals {
				fm.FormalNames = append(fm.FormalNames, f.Name)
			}
			cur = lam.Body
			break
		}
		fm.Params = append(fm.Params, lam.Param)
		cur = lam.Body
	}
	fm.Body = cur

	// Check for direct builtin alias like `concatMap = builtins.concatMap;`
	if path, ok := nixparse.StaticCallPath(cur); ok && len(fm.Params) == 0 {
		if strings.HasPrefix(path, "builtins.") {
			fm.DirectBuiltin = strings.TrimPrefix(path, "builtins.")
		}
	}

	// Check for point-free partial application at the tail of the body!
	fm.TrailingHints = inferTrailingPointFreeShapes(cur)
	return fm
}

func inferTrailingPointFreeShapes(body nixparse.Expr) []inputShape {
	fnExpr, args := nixparse.FlattenApp(body)
	callPath, ok := nixparse.StaticCallPath(fnExpr)
	if !ok {
		return nil
	}
	short := callPath
	if idx := strings.LastIndex(short, "."); idx >= 0 {
		short = short[idx+1:]
	}
	switch short {
	case "foldl'", "foldl", "foldr":
		if len(args) == 2 {
			return []inputShape{shapeListInt}
		}
	case "filter", "map", "concatMap", "partition", "any", "all", "sort", "groupBy", "remove":
		if len(args) == 1 {
			return []inputShape{shapeListInt}
		}
	case "zipListsWith":
		if len(args) == 1 {
			return []inputShape{shapeListInt, shapeListIntAlt}
		}
	case "mapAttrs", "filterAttrs":
		if len(args) == 1 {
			return []inputShape{shapeAttrsInt}
		}
	case "concatStringsSep":
		if len(args) == 1 {
			return []inputShape{shapeListStr}
		}
	case "splitString":
		if len(args) == 1 {
			return []inputShape{shapeStr}
		}
	}
	return nil
}

type paramUsage struct {
	listScore      int
	listStrScore   int
	listListScore  int
	attrsScore     int
	attrsListScore int
	strScore       int
	intScore       int
	boolScore      int
	fnArity        int
	fnIsPred       bool
	fnIsCmp        bool
	fnReturnsList  bool
	fnReturnsStr   bool
}

func analyzeBodyParamUsages(body nixparse.Expr, params []string) map[string]*paramUsage {
	usages := make(map[string]*paramUsage, len(params))
	for _, p := range params {
		usages[p] = &paramUsage{}
	}
	if body == nil || len(params) == 0 {
		return usages
	}

	identOf := func(e nixparse.Expr) string {
		e = nixparse.UnwrapParen(e)
		if id, ok := e.(*nixparse.Ident); ok {
			return id.Name
		}
		return ""
	}

	nixparse.Walk(body, func(node nixparse.Expr) bool {
		switch n := node.(type) {
		case *nixparse.BinaryExpr:
			l := identOf(n.Left)
			r := identOf(n.Right)
			switch n.Op {
			case nixparse.TokConcat:
				if u := usages[l]; u != nil {
					u.listScore += 3
				}
				if u := usages[r]; u != nil {
					u.listScore += 3
				}
			case nixparse.TokUpdate:
				if u := usages[l]; u != nil {
					u.attrsScore += 3
				}
				if u := usages[r]; u != nil {
					u.attrsScore += 3
				}
			case nixparse.TokMinus, nixparse.TokStar, nixparse.TokSlash, nixparse.TokLt, nixparse.TokLeq, nixparse.TokGt, nixparse.TokGeq:
				if u := usages[l]; u != nil {
					u.intScore += 2
				}
				if u := usages[r]; u != nil {
					u.intScore += 2
				}
			case nixparse.TokPlus:
				// Check if either operand is a string literal.
				_, lStr := nixparse.UnwrapParen(n.Left).(*nixparse.StringExpr)
				_, rStr := nixparse.UnwrapParen(n.Right).(*nixparse.StringExpr)
				if lStr || rStr {
					if u := usages[l]; u != nil {
						u.strScore += 2
					}
					if u := usages[r]; u != nil {
						u.strScore += 2
					}
				} else {
					if u := usages[l]; u != nil {
						u.intScore++
					}
					if u := usages[r]; u != nil {
						u.intScore++
					}
				}
			case nixparse.TokAndAnd, nixparse.TokOrOr:
				if u := usages[l]; u != nil {
					u.boolScore += 2
				}
				if u := usages[r]; u != nil {
					u.boolScore += 2
				}
			}
		case *nixparse.UnaryExpr:
			if n.Op == nixparse.TokNot {
				if u := usages[identOf(n.Expr)]; u != nil {
					u.boolScore += 2
				}
			}
		case *nixparse.IfExpr:
			if u := usages[identOf(n.Cond)]; u != nil {
				u.boolScore += 3
			}
			// Check if condition directly calls a parameter function: `if pred x then ...`
			fnExpr, args := nixparse.FlattenApp(n.Cond)
			if u := usages[identOf(fnExpr)]; u != nil && len(args) > 0 {
				if len(args) > u.fnArity {
					u.fnArity = len(args)
				}
				if len(args) >= 2 {
					u.fnIsCmp = true
				} else {
					u.fnIsPred = true
				}
			}
		case *nixparse.HasAttrExpr:
			if u := usages[identOf(n.Target)]; u != nil {
				u.attrsScore += 3
			}
		case *nixparse.SelectExpr:
			if u := usages[identOf(n.Target)]; u != nil {
				u.attrsScore += 2
			}
		case *nixparse.StringExpr:
			for _, part := range n.Parts {
				if part.IsExpr {
					if u := usages[identOf(part.Expr)]; u != nil {
						u.strScore += 2
					}
				}
			}
		case *nixparse.AppExpr:
			fnExpr, args := nixparse.FlattenApp(n)
			if u := usages[identOf(fnExpr)]; u != nil && len(args) > 0 {
				if len(args) > u.fnArity {
					u.fnArity = len(args)
				}
			}
			if path, ok := nixparse.StaticCallPath(fnExpr); ok {
				short := path
				if idx := strings.LastIndex(short, "."); idx >= 0 {
					short = short[idx+1:]
				}
				recordBuiltinCallUsage(short, args, usages, identOf)
			}
		}
		return true
	})

	return usages
}

func recordBuiltinCallUsage(fn string, args []nixparse.Expr, usages map[string]*paramUsage, identOf func(nixparse.Expr) string) {
	argUsage := func(i int) *paramUsage {
		if i < len(args) {
			return usages[identOf(args[i])]
		}
		return nil
	}
	switch fn {
	case "length", "head", "tail", "isList", "reverseList", "unique", "init", "last":
		if u := argUsage(0); u != nil {
			u.listScore += 4
		}
	case "concatLists":
		if u := argUsage(0); u != nil {
			u.listListScore += 4
		}
		// Check `concatLists (attrValues set)` -> attrs_list
		if len(args) > 0 {
			innerFn, innerArgs := nixparse.FlattenApp(args[0])
			if p, ok := nixparse.StaticCallPath(innerFn); ok && (p == "attrValues" || strings.HasSuffix(p, ".attrValues")) && len(innerArgs) > 0 {
				if u := usages[identOf(innerArgs[0])]; u != nil {
					u.attrsListScore += 5
				}
			}
		}
	case "elemAt":
		if u := argUsage(0); u != nil {
			u.listScore += 4
		}
		if u := argUsage(1); u != nil {
			u.intScore += 3
		}
	case "elem":
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "genList":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 1)
		}
		if u := argUsage(1); u != nil {
			u.intScore += 4
		}
	case "map":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 1)
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "concatMap":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 1)
			u.fnReturnsList = true
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "filter", "partition", "any", "all":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 1)
			u.fnIsPred = true
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "groupBy":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 1)
			u.fnReturnsStr = true
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
			// `groupBy id list` requires strings!
			if len(args) > 0 && identOf(args[0]) == "id" {
				u.listStrScore += 5
			}
		}
	case "sort":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 2)
			u.fnIsCmp = true
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "foldl", "foldl'", "foldr":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 2)
		}
		if u := argUsage(2); u != nil {
			u.listScore += 4
		}
	case "take", "drop", "takeEnd", "dropEnd":
		if u := argUsage(0); u != nil {
			u.intScore += 3
		}
		if u := argUsage(1); u != nil {
			u.listScore += 4
		}
	case "attrNames", "attrValues":
		if u := argUsage(0); u != nil {
			u.attrsScore += 4
		}
	case "mapAttrs", "filterAttrs":
		if u := argUsage(0); u != nil {
			u.fnArity = maxInt(u.fnArity, 2)
		}
		if u := argUsage(1); u != nil {
			u.attrsScore += 4
		}
	case "stringLength", "stringToCharacters", "toLower", "toUpper":
		if u := argUsage(0); u != nil {
			u.strScore += 4
		}
	case "substring":
		if u := argUsage(0); u != nil {
			u.intScore += 2
		}
		if u := argUsage(1); u != nil {
			u.intScore += 2
		}
		if u := argUsage(2); u != nil {
			u.strScore += 4
		}
	case "concatStringsSep":
		if u := argUsage(0); u != nil {
			u.strScore += 3
		}
		if u := argUsage(1); u != nil {
			u.listStrScore += 5
		}
	case "splitString", "hasPrefix", "hasSuffix", "removePrefix", "removeSuffix":
		if u := argUsage(1); u != nil && fn == "splitString" {
			u.strScore += 4
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func synthesizeCandidates(fnName string, meta *astFuncMeta) []harnessCandidate {
	var out []harnessCandidate
	seen := make(map[string]bool)

	add := func(shapes []inputShape) {
		if len(shapes) == 0 {
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "mod.%s", nixStringLiteral(fnName))
		for _, s := range shapes {
			b.WriteByte(' ')
			b.WriteString(s.expr)
		}
		call := b.String()
		if !seen[call] {
			seen[call] = true
			out = append(out, harnessCandidate{shapes: shapes, call: call})
		}
	}

	// 1. Direct builtin aliases (e.g. `inherit (builtins) length filter map ...;`).
	if meta != nil && meta.DirectBuiltin != "" {
		if shapes := builtinShapes(meta.DirectBuiltin); len(shapes) > 0 {
			add(shapes)
		}
	}

	// 2. AST parameter + body-usage inference.
	if meta != nil && (len(meta.Params) > 0 || len(meta.TrailingHints) > 0) {
		usages := analyzeBodyParamUsages(meta.Body, meta.Params)
		inferred := inferShapesFromParams(fnName, meta.Params, usages, meta.TrailingHints)
		if len(inferred) > 0 {
			add(inferred)
			// Also add string-list and list-of-list variants if inferred contains list<int>.
			if alt := swapListShape(inferred, shapeListStr); alt != nil {
				add(alt)
			}
			if alt := swapListShape(inferred, shapeListList); alt != nil {
				add(alt)
			}
		}
	}

	// 3. Function-name specific safe fallbacks (also covers functions without AST metadata or complex wrappers).
	lowerFn := strings.ToLower(fnName)
	switch {
	case strings.Contains(lowerFn, "string") || strings.Contains(lowerFn, "natural"):
		add([]inputShape{shapeListStr})
		add([]inputShape{shapeStr})
		add([]inputShape{shapeStrConst, shapeStr})
	case strings.Contains(lowerFn, "attr"):
		add([]inputShape{shapeAttrsInt})
		add([]inputShape{shapeAttrsList})
		add([]inputShape{shapeFn2StrInt, shapeAttrsInt})
		add([]inputShape{shapeFn2StrPred, shapeAttrsInt})
	}

	// 4. General safe fallbacks for point-free or unparsed functions.
	add([]inputShape{shapeListInt})
	add([]inputShape{shapeListStr})
	add([]inputShape{shapeListList})
	add([]inputShape{shapeAttrsInt})
	add([]inputShape{shapeStr})
	add([]inputShape{shapeIntN})
	add([]inputShape{shapeListInt, shapeListIntAlt})
	add([]inputShape{shapePred, shapeListInt})
	add([]inputShape{shapeFn1Int, shapeListInt})
	add([]inputShape{shapeFn2Cmp, shapeListInt})
	add([]inputShape{shapeFn2Op, shapeInitInt, shapeListInt})

	return out
}

func builtinShapes(b string) []inputShape {
	switch b {
	case "length", "head", "tail", "isList":
		return []inputShape{shapeListInt}
	case "concatLists":
		return []inputShape{shapeListList}
	case "elemAt":
		return []inputShape{shapeListInt, shapeIntZero}
	case "elem":
		return []inputShape{shapeIntNeg, shapeListInt}
	case "filter", "partition":
		return []inputShape{shapePred, shapeListInt}
	case "any":
		return []inputShape{shapePredFalse, shapeListInt}
	case "all":
		return []inputShape{shapePredTrue, shapeListInt}
	case "map":
		return []inputShape{shapeFn1Int, shapeListInt}
	case "concatMap":
		return []inputShape{shapeFn1List, shapeListInt}
	case "genList":
		return []inputShape{shapeFn1Int, shapeIntN}
	case "sort":
		return []inputShape{shapeFn2Cmp, shapeListInt}
	case "foldl'":
		return []inputShape{shapeFn2Op, shapeInitInt, shapeListInt}
	case "attrNames", "attrValues":
		return []inputShape{shapeAttrsInt}
	case "stringLength":
		return []inputShape{shapeStr}
	}
	return nil
}

func inferShapesFromParams(fnName string, params []string, usages map[string]*paramUsage, trailing []inputShape) []inputShape {
	lowerFn := strings.ToLower(fnName)
	preferStrList := strings.Contains(lowerFn, "strings") || strings.Contains(lowerFn, "naturalsort")
	preferStr := strings.Contains(lowerFn, "string") && !strings.Contains(lowerFn, "strings") && !strings.Contains(lowerFn, "tostring")

	shapes := make([]inputShape, 0, len(params)+len(trailing))
	listCount := 0
	for i, p := range params {
		u := usages[p]
		s := inferSingleParamShape(lowerFn, p, i, len(params), u, preferStrList, preferStr, &listCount)
		shapes = append(shapes, s)
	}
	for _, t := range trailing {
		if t.label == shapeListInt.label {
			listCount++
			if listCount >= 2 {
				t = shapeListIntAlt
			} else if preferStrList {
				t = shapeListStr
			}
		}
		shapes = append(shapes, t)
	}

	// Guarantee at least one argument scales with `n`.
	hasScaling := false
	for _, s := range shapes {
		if s.scales {
			hasScaling = true
			break
		}
	}
	if !hasScaling && len(shapes) > 0 {
		// Upgrade the last parameter to scale with n.
		last := len(shapes) - 1
		if shapes[last].label == shapeIntNeg.label || shapes[last].label == shapeIntZero.label || shapes[last].label == shapeInitInt.label {
			shapes[last] = shapeIntN
		} else if shapes[last].label == shapeStrConst.label {
			shapes[last] = shapeStr
		}
	}
	return shapes
}

func inferSingleParamShape(
	lowerFn, param string,
	idx, total int,
	u *paramUsage,
	preferStrList, preferStr bool,
	listCount *int,
) inputShape {
	lp := strings.ToLower(strings.TrimLeft(param, "_"))

	nextList := func() inputShape {
		*listCount++
		if preferStrList {
			return shapeListStr
		}
		if *listCount >= 2 {
			return shapeListIntAlt
		}
		return shapeListInt
	}

	// 1. Strong body-usage signals first.
	if u != nil {
		if u.fnArity >= 2 || u.fnIsCmp {
			if u.fnIsCmp || strings.Contains(lp, "cmp") || strings.Contains(lp, "comp") || strings.Contains(lp, "before") || strings.Contains(lp, "less") {
				return shapeFn2Cmp
			}
			if strings.Contains(lowerFn, "ifilter") {
				return shapeFn2Pred
			}
			return shapeFn2Op
		}
		if u.fnArity == 1 || u.fnIsPred || u.fnReturnsList || u.fnReturnsStr {
			if u.fnReturnsList {
				return shapeFn1List
			}
			if u.fnReturnsStr {
				return shapeFn1Str
			}
			if u.fnIsPred {
				if strings.Contains(lowerFn, "any") || strings.Contains(lowerFn, "find") {
					return shapePredFalse
				}
				if strings.Contains(lowerFn, "all") {
					return shapePredTrue
				}
				return shapePred
			}
			return shapeFn1Int
		}
		if u.attrsListScore >= 4 {
			return shapeAttrsList
		}
		if u.listStrScore >= 4 {
			return shapeListStr
		}
		if u.listListScore >= 4 {
			return shapeListList
		}
		if u.attrsScore >= 2 && u.attrsScore >= u.listScore && u.attrsScore >= u.strScore {
			return shapeAttrsInt
		}
		if u.listScore >= 2 && u.listScore >= u.strScore && u.listScore >= u.intScore {
			return nextList()
		}
		if u.strScore >= 2 && u.strScore >= u.intScore {
			if lp == "sep" || lp == "prefix" || lp == "suffix" || lp == "delim" {
				return shapeStrConst
			}
			return shapeStr
		}
		if u.boolScore >= 2 && u.intScore == 0 && u.listScore == 0 {
			return shapeBoolTrue
		}
		if u.intScore >= 2 && u.listScore == 0 {
			if lp == "first" || lp == "start" || lp == "from" || lp == "idx" || lp == "index" || lp == "pos" || lp == "i" {
				return shapeIntZero
			}
			if lp == "count" && total >= 2 {
				return shapeIntHalf
			}
			return shapeIntN
		}
	}

	// 2. Parameter name heuristics.
	switch lp {
	case "strs", "strings", "strlist", "names", "words", "lines":
		return shapeListStr
	case "lists", "xss", "listoflists", "nested":
		return shapeListList
	case "list", "list1", "list2", "xs", "ys", "zs", "elems", "items", "values", "arr", "ls", "l", "a", "b":
		if (lp == "a" || lp == "b") && (strings.Contains(lowerFn, "list") || strings.Contains(lowerFn, "exclusive") || strings.Contains(lowerFn, "prefix")) {
			return nextList()
		}
		if lp != "a" && lp != "b" {
			return nextList()
		}
	case "attrs", "set", "attrset", "as", "obj", "dict", "record", "s1", "s2":
		return shapeAttrsInt
	case "sep", "delim", "prefix", "suffix", "needle", "pat", "pattern":
		return shapeStrConst
	case "str", "s", "string", "text", "haystack", "input":
		return shapeStr
	case "n", "len", "length", "count", "size", "num", "last", "end", "k", "m":
		return shapeIntN
	case "first", "start", "from", "idx", "index", "pos", "i", "offset":
		return shapeIntZero
	case "cond", "flag", "bool", "enabled":
		return shapeBoolTrue
	case "pred", "p", "test", "condfn", "filterfn":
		if strings.Contains(lowerFn, "groupby") {
			return shapeFn1Str
		}
		if strings.Contains(lowerFn, "any") || strings.Contains(lowerFn, "find") {
			return shapePredFalse
		}
		if strings.Contains(lowerFn, "all") {
			return shapePredTrue
		}
		return shapePred
	case "cmp", "comp", "comparator", "before", "lt", "lessthan", "order":
		return shapeFn2Cmp
	case "op", "combine", "merge", "reducer":
		return shapeFn2Op
	case "f", "fn", "func", "g", "mapper", "transform":
		if strings.Contains(lowerFn, "concatmap") {
			return shapeFn1List
		}
		if strings.Contains(lowerFn, "groupby") {
			return shapeFn1Str
		}
		if strings.Contains(lowerFn, "zip") || strings.Contains(lowerFn, "imap") || strings.Contains(lowerFn, "fold") {
			return shapeFn2Op
		}
		return shapeFn1Int
	case "nul", "init", "acc", "zero", "default", "def", "fallback":
		return shapeInitInt
	case "e", "elem", "el", "val", "v", "item", "target":
		return shapeIntNeg
	}

	// Substring fallbacks on param name.
	switch {
	case strings.Contains(lp, "list"):
		return nextList()
	case strings.Contains(lp, "str"):
		return shapeStr
	case strings.Contains(lp, "attr") || strings.Contains(lp, "set"):
		return shapeAttrsInt
	case strings.Contains(lp, "pred"):
		return shapePred
	case strings.Contains(lp, "cmp") || strings.Contains(lp, "comp"):
		return shapeFn2Cmp
	case strings.Contains(lp, "count") || strings.Contains(lp, "len") || strings.Contains(lp, "size"):
		return shapeIntN
	case preferStr:
		return shapeStr
	case idx == total-1:
		return shapeIntN
	default:
		return shapeIntNeg
	}
}

func swapListShape(shapes []inputShape, replacement inputShape) []inputShape {
	changed := false
	cp := make([]inputShape, len(shapes))
	for i, s := range shapes {
		if s.label == shapeListInt.label || s.label == shapeListIntAlt.label {
			cp[i] = replacement
			changed = true
		} else {
			cp[i] = s
		}
	}
	if !changed {
		return nil
	}
	return cp
}

// FormatHuntLLM renders an LLM-ready markdown report of an autonomous library complexity hunt.
func FormatHuntLLM(rep *HuntReport) string {
	var b strings.Builder
	b.WriteString("# nixperf Autonomous Complexity Hunt Report\n\n")
	sizeStrs := make([]string, len(rep.Sizes))
	for i, s := range rep.Sizes {
		sizeStrs[i] = fmt.Sprintf("%d", s)
	}
	fmt.Fprintf(&b, "- **Target library**: `%s`\n", rep.File)
	fmt.Fprintf(&b, "- **Evaluator**: `%s`\n", rep.Evaluator)
	fmt.Fprintf(&b, "- **Sizes swept**: `[%s]` (%.1f ms total)\n", strings.Join(sizeStrs, ", "), rep.DurationMs)
	fmt.Fprintf(&b, "- **Coverage**: %d exported functions -> %d benchmarked (%d **superlinear**, %d linear/sublinear), %d skipped\n\n",
		rep.TotalExported, rep.TestedCount, rep.SuperlinearCount, len(rep.LinearBaselines), rep.SkippedCount)

	if len(rep.Superlinear) > 0 {
		fmt.Fprintf(&b, "## Superlinear Bottlenecks Discovered (%d)\n\n", len(rep.Superlinear))
		b.WriteString("| Rank | Function | Line | Big-O | Exponent (α / tail) | Dominant Metric | Observed Samples | Forecast @ N=10,000 | Inferred Inputs |\n")
		b.WriteString("| ---: | :--- | ---: | :--- | ---: | :--- | :--- | ---: | :--- |\n")
		for i, f := range rep.Superlinear {
			lineStr := "-"
			if f.Line > 0 {
				lineStr = fmt.Sprintf("%d", f.Line)
			}
			fmt.Fprintf(&b, "| %d | `%s` | %s | **%s** | %.2f / %.2f | `%s` | %s | %s | `%s` |\n",
				i+1, f.Name, lineStr, f.OverallBigO, f.DominantFit.Exponent, f.DominantFit.TailExponent,
				f.DominantMetric, formatSampleList(f.DominantFit.Samples), formatForecast(f.DominantFit.Predicted10K),
				strings.Join(f.InferredShapes, ", "))
		}
		b.WriteString("\n### Reproducible Harnesses\n\n")
		for _, f := range rep.Superlinear {
			fmt.Fprintf(&b, "- **`%s`** (%s): `%s`\n", f.Name, f.OverallBigO, f.Harness)
		}
		b.WriteString("\n")
	} else {
		b.WriteString("## Superlinear Bottlenecks Discovered (0)\n\nNo superlinear functions detected across benchmarked exports.\n\n")
	}

	if len(rep.LinearBaselines) > 0 {
		fmt.Fprintf(&b, "## Linear / Sublinear Baselines (%d)\n\n", len(rep.LinearBaselines))
		b.WriteString("| Function | Big-O | Exponent (α / tail) | Dominant Metric | Inferred Inputs |\n")
		b.WriteString("| :--- | :--- | ---: | :--- | :--- |\n")
		for _, f := range rep.LinearBaselines {
			fmt.Fprintf(&b, "| `%s` | %s | %.2f / %.2f | `%s` | `%s` |\n",
				f.Name, f.OverallBigO, f.DominantFit.Exponent, f.DominantFit.TailExponent,
				f.DominantMetric, strings.Join(f.InferredShapes, ", "))
		}
		b.WriteString("\n")
	}

	if len(rep.Skipped) > 0 {
		fmt.Fprintf(&b, "## Skipped Functions (%d)\n\n", len(rep.Skipped))
		for _, s := range rep.Skipped {
			fmt.Fprintf(&b, "- `%s`: %s\n", s.Name, s.Reason)
		}
		b.WriteString("\n")
	}

	return b.String()
}

// FormatHuntJSON renders HuntReport as indented JSON.
func FormatHuntJSON(rep *HuntReport) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
