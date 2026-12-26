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
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/profile"
)

// Options configures a deterministic empirical asymptotic complexity sweep.
type Options struct {
	Expr         string // Nix function of N: e.g. `n: ...`
	File         string // Nix file evaluating to a function of N (or attrset if Attr is set)
	Attr         string // optional attribute inside File
	Installable  string // optional flake installable evaluating to a function of N
	Evaluator    string // "nix" (default) or "iets"
	Sizes        []int  // input sizes to sweep (default [20, 40, 80, 160])
	Strict       bool   // pass --strict to nix-instantiate / iets eval (default true)
	Impure       bool
	TopN         int
	WorkDir      string
	Timeout      time.Duration
}

// MetricScaling holds scaling analysis for a single global Nix evaluator metric.
type MetricScaling struct {
	Name string        `json:"name"`
	Fit  ComplexityFit `json:"fit"`
}

// FunctionScaling holds exact deterministic call-count scaling for a specific Nix function.
type FunctionScaling struct {
	Display     string        `json:"display"`
	File        string        `json:"file,omitempty"`
	Line        int           `json:"line,omitempty"`
	Column      int           `json:"column,omitempty"`
	Name        string        `json:"name"`
	MaxCount    int64         `json:"max_count"`
	Fit         ComplexityFit `json:"fit"`
	Snippet     string        `json:"snippet,omitempty"`
	StaticHints []string      `json:"static_hints,omitempty"`
}

// PrimOpScaling holds exact deterministic scaling for a Nix builtin primop.
type PrimOpScaling struct {
	Name     string        `json:"name"`
	MaxCount int64         `json:"max_count"`
	Fit      ComplexityFit `json:"fit"`
}

// Report is the complete empirical asymptotic complexity analysis output.
type Report struct {
	Target              string            `json:"target"`
	Evaluator           string            `json:"evaluator,omitempty"`
	Sizes               []int             `json:"sizes"`
	OverallBigO         string            `json:"overall_big_o"`
	HasSuperlinear      bool              `json:"has_superlinear"`
	GlobalMetrics       []MetricScaling   `json:"global_metrics"`
	SuperlinearFuncs    []FunctionScaling `json:"superlinear_functions"`
	TopFunctions        []FunctionScaling `json:"top_functions"`
	SuperlinearPrimOps  []PrimOpScaling   `json:"superlinear_primops,omitempty"`
	DurationMs          float64           `json:"duration_ms"`
}

// Run executes the Nix target across all Sizes, collects exact NIX_SHOW_STATS + NIX_COUNT_CALLS
// counters, fits asymptotic complexity models per metric, function, and primop, and correlates
// superlinear bottlenecks with static AST lint rules.
func Run(ctx context.Context, opts Options) (*Report, error) {
	start := time.Now()
	if len(opts.Sizes) == 0 {
		opts.Sizes = []int{20, 40, 80, 160}
	}
	if len(opts.Sizes) < 3 {
		return nil, fmt.Errorf("complexity profiling requires at least 3 input sizes (got %d)", len(opts.Sizes))
	}
	sizes := make([]int, len(opts.Sizes))
	copy(sizes, opts.Sizes)
	sort.Ints(sizes)

	if opts.TopN <= 0 {
		opts.TopN = 15
	}
	if opts.WorkDir == "" {
		if wd, err := os.Getwd(); err == nil {
			opts.WorkDir = wd
		}
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	evalKind := strings.ToLower(strings.TrimSpace(opts.Evaluator))
	if evalKind != "iets" {
		evalKind = "nix"
	}

	statsPerSize := make([]*profile.NixStats, len(sizes))
	ietsPerSize := make([]*profile.IetsStats, len(sizes))
	wallMsPerSize := make([]float64, len(sizes))

	for i, n := range sizes {
		st, ist, wallMs, err := evalAtSize(ctx, opts, evalKind, n)
		if err != nil {
			return nil, fmt.Errorf("evaluation failed at N=%d: %w", n, err)
		}
		statsPerSize[i] = st
		ietsPerSize[i] = ist
		wallMsPerSize[i] = wallMs
	}

	rep := &Report{
		Target:    describeTarget(opts),
		Evaluator: evalKind,
		Sizes:     sizes,
	}

	// 1. Fit global evaluator metrics
	extractGlobal := func(name string, fn func(i int, s *profile.NixStats) float64) MetricScaling {
		vals := make([]float64, len(sizes))
		for i, s := range statsPerSize {
			if s != nil {
				vals[i] = fn(i, s)
			}
		}
		return MetricScaling{Name: name, Fit: FitComplexity(sizes, vals)}
	}

	if evalKind == "iets" {
		extractIets := func(name string, fn func(i int, s *profile.IetsStats) float64) MetricScaling {
			vals := make([]float64, len(sizes))
			for i, s := range ietsPerSize {
				if s != nil {
					vals[i] = fn(i, s)
				}
			}
			return MetricScaling{Name: name, Fit: FitComplexity(sizes, vals)}
		}
		rep.GlobalMetrics = []MetricScaling{
			extractIets("arena_bytes", func(_ int, s *profile.IetsStats) float64 { return float64(s.ArenaBytes) }),
			extractIets("calls", func(_ int, s *profile.IetsStats) float64 { return float64(s.Calls) }),
			extractGlobal("thunks", func(_ int, s *profile.NixStats) float64 { return float64(s.NrThunks) }),
			extractIets("env.bytes", func(_ int, s *profile.IetsStats) float64 { return float64(s.Buckets["env"].Bytes) }),
			extractIets("list_concat.bytes", func(_ int, s *profile.IetsStats) float64 { return float64(s.Buckets["list_concat"].Bytes) }),
			extractIets("attrs_upd.bytes", func(_ int, s *profile.IetsStats) float64 { return float64(s.Buckets["attrs_upd"].Bytes) }),
			extractIets("str_bytes.bytes", func(_ int, s *profile.IetsStats) float64 { return float64(s.Buckets["str_bytes"].Bytes) }),
			extractGlobal("wall_ms", func(i int, _ *profile.NixStats) float64 { return wallMsPerSize[i] }),
		}
	} else {
		rep.GlobalMetrics = []MetricScaling{
			extractGlobal("nrFunctionCalls", func(_ int, s *profile.NixStats) float64 { return float64(s.NrFunctionCalls) }),
			extractGlobal("values.number", func(_ int, s *profile.NixStats) float64 { return float64(s.Values.Number) }),
			extractGlobal("envs.number", func(_ int, s *profile.NixStats) float64 { return float64(s.Envs.Number) }),
			extractGlobal("list.elements", func(_ int, s *profile.NixStats) float64 { return float64(s.List.Elements) }),
			extractGlobal("sets.elements", func(_ int, s *profile.NixStats) float64 { return float64(s.Sets.Elements) }),
			extractGlobal("nrOpUpdateValuesCopied", func(_ int, s *profile.NixStats) float64 { return float64(s.NrOpUpdateValuesCopied) }),
			extractGlobal("nrThunks", func(_ int, s *profile.NixStats) float64 { return float64(s.NrThunks) }),
			extractGlobal("gc.totalBytes", func(_ int, s *profile.NixStats) float64 { return float64(s.GC.TotalBytes) }),
			extractGlobal("wall_ms", func(i int, _ *profile.NixStats) float64 { return wallMsPerSize[i] }),
		}
	}

	// Determine overall Big-O from the dominant deterministic work counters.
	worstExp := 0.0
	rep.OverallBigO = "O(1)"
	for _, gm := range rep.GlobalMetrics {
		if gm.Name == "wall_ms" || gm.Name == "gc.totalBytes" {
			continue // exclude noisy wall clock & GC step-function from headline deterministic Big-O
		}
		if gm.Fit.Superlinear {
			rep.HasSuperlinear = true
		}
		score := math.Max(gm.Fit.Exponent, gm.Fit.TailExponent)
		if gm.Fit.ExpBase > 0 {
			score = 100.0
		}
		if score > worstExp {
			worstExp = score
			rep.OverallBigO = gm.Fit.BigO
		}
	}

	// 2. Per-function exact call-count scaling
	type funcSeries struct {
		file   string
		line   int
		col    int
		name   string
		counts []float64
	}
	fnMap := make(map[string]*funcSeries)
	for i, st := range statsPerSize {
		if st == nil {
			continue
		}
		for _, fn := range st.Functions {
			name := "<anon>"
			if fn.Name != nil && *fn.Name != "" {
				name = *fn.Name
			}
			key := fmt.Sprintf("%s:%d:%d:%s", fn.File, fn.Line, fn.Column, name)
			fs, ok := fnMap[key]
			if !ok {
				fs = &funcSeries{
					file:   fn.File,
					line:   fn.Line,
					col:    fn.Column,
					name:   name,
					counts: make([]float64, len(sizes)),
				}
				fnMap[key] = fs
			}
			fs.counts[i] += float64(fn.Count)
		}
	}

	var allFuncs []FunctionScaling
	for _, fs := range fnMap {
		maxC := int64(fs.counts[len(fs.counts)-1])
		if maxC < 5 {
			continue
		}
		fit := FitComplexity(sizes, fs.counts)
		disp := fs.name
		if fs.file != "" && !strings.HasPrefix(fs.file, "«") {
			rel := fs.file
			if r, err := filepath.Rel(opts.WorkDir, fs.file); err == nil && !strings.HasPrefix(r, "..") {
				rel = r
			}
			disp = fmt.Sprintf("%s:%d:%d (%s)", rel, fs.line, fs.col, fs.name)
		} else if fs.line > 0 {
			disp = fmt.Sprintf("<expr>:%d:%d (%s)", fs.line, fs.col, fs.name)
		}
		entry := FunctionScaling{
			Display:  disp,
			File:     fs.file,
			Line:     fs.line,
			Column:   fs.col,
			Name:     fs.name,
			MaxCount: maxC,
			Fit:      fit,
			Snippet:  readSourceLine(fs.file, fs.line),
		}
		allFuncs = append(allFuncs, entry)
		if fit.Superlinear {
			rep.HasSuperlinear = true
			rep.SuperlinearFuncs = append(rep.SuperlinearFuncs, entry)
		}
	}

	sort.Slice(rep.SuperlinearFuncs, func(i, j int) bool {
		if rep.SuperlinearFuncs[i].Fit.Exponent != rep.SuperlinearFuncs[j].Fit.Exponent {
			return rep.SuperlinearFuncs[i].Fit.Exponent > rep.SuperlinearFuncs[j].Fit.Exponent
		}
		return rep.SuperlinearFuncs[i].MaxCount > rep.SuperlinearFuncs[j].MaxCount
	})
	if len(rep.SuperlinearFuncs) > opts.TopN {
		rep.SuperlinearFuncs = rep.SuperlinearFuncs[:opts.TopN]
	}

	// Cross-correlate superlinear user files with nixperf static lint findings!
	attachStaticLintHints(rep.SuperlinearFuncs)

	sort.Slice(allFuncs, func(i, j int) bool {
		return allFuncs[i].MaxCount > allFuncs[j].MaxCount
	})
	if len(allFuncs) > opts.TopN {
		allFuncs = allFuncs[:opts.TopN]
	}
	rep.TopFunctions = allFuncs

	// 3. Per-primop exact scaling
	primMap := make(map[string][]float64)
	for i, st := range statsPerSize {
		if st == nil {
			continue
		}
		for name, count := range st.PrimOps {
			arr, ok := primMap[name]
			if !ok {
				arr = make([]float64, len(sizes))
				primMap[name] = arr
			}
			arr[i] = float64(count)
		}
	}
	for name, counts := range primMap {
		maxC := int64(counts[len(counts)-1])
		if maxC < 10 {
			continue
		}
		fit := FitComplexity(sizes, counts)
		if fit.Superlinear {
			rep.SuperlinearPrimOps = append(rep.SuperlinearPrimOps, PrimOpScaling{
				Name:     name,
				MaxCount: maxC,
				Fit:      fit,
			})
		}
	}
	sort.Slice(rep.SuperlinearPrimOps, func(i, j int) bool {
		if rep.SuperlinearPrimOps[i].Fit.Exponent != rep.SuperlinearPrimOps[j].Fit.Exponent {
			return rep.SuperlinearPrimOps[i].Fit.Exponent > rep.SuperlinearPrimOps[j].Fit.Exponent
		}
		return rep.SuperlinearPrimOps[i].MaxCount > rep.SuperlinearPrimOps[j].MaxCount
	})

	rep.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return rep, nil
}

func evalAtSize(ctx context.Context, opts Options, evalKind string, n int) (*profile.NixStats, *profile.IetsStats, float64, error) {
	if evalKind == "iets" {
		return evalAtSizeIets(ctx, opts, n)
	}
	tmpDir, err := os.MkdirTemp("", "nixperf-complexity-*")
	if err != nil {
		return nil, nil, 0, err
	}
	defer os.RemoveAll(tmpDir)
	statsPath := filepath.Join(tmpDir, "stats.json")

	var cmd *exec.Cmd
	if opts.Installable != "" {
		args := []string{"eval", "--no-eval-cache", "--apply", fmt.Sprintf("f: f %d", n)}
		if opts.Impure {
			args = append(args, "--impure")
		}
		args = append(args, opts.Installable)
		cmd = exec.CommandContext(ctx, "nix", args...)
	} else {
		var evalExpr string
		if opts.Expr != "" {
			evalExpr = fmt.Sprintf("(%s) %d", opts.Expr, n)
		} else if opts.File != "" {
			abs, err := filepath.Abs(opts.File)
			if err != nil {
				abs = opts.File
			}
			base := fmt.Sprintf("(import %s)", abs)
			if opts.Attr != "" {
				base = fmt.Sprintf("(%s.%s)", base, opts.Attr)
			}
			evalExpr = fmt.Sprintf("(%s) %d", base, n)
		} else {
			return nil, nil, 0, fmt.Errorf("provide -expr, -file, or an installable")
		}
		args := []string{"--eval", "--option", "eval-cache", "false"}
		if opts.Strict {
			args = append(args, "--strict")
		}
		args = append(args, "-E", evalExpr)
		cmd = exec.CommandContext(ctx, "nix-instantiate", args...)
	}

	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(),
		"NIX_SHOW_STATS=1",
		"NIX_COUNT_CALLS=1",
		"NIX_SHOW_STATS_PATH="+statsPath,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	t0 := time.Now()
	if err := cmd.Run(); err != nil {
		return nil, nil, 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	wallMs := float64(time.Since(t0).Microseconds()) / 1000.0

	raw, err := os.ReadFile(statsPath)
	if err != nil {
		return nil, nil, wallMs, err
	}
	st, err := profile.ParseNixStats(raw)
	if err != nil {
		return nil, nil, wallMs, err
	}
	return st, nil, wallMs, nil
}

func evalAtSizeIets(ctx context.Context, opts Options, n int) (*profile.NixStats, *profile.IetsStats, float64, error) {
	var evalExpr string
	if opts.Expr != "" {
		evalExpr = fmt.Sprintf("(%s) %d", opts.Expr, n)
	} else if opts.File != "" {
		abs, err := filepath.Abs(opts.File)
		if err != nil {
			abs = opts.File
		}
		base := fmt.Sprintf("(import %s)", abs)
		if opts.Attr != "" {
			base = fmt.Sprintf("(%s.%s)", base, opts.Attr)
		}
		evalExpr = fmt.Sprintf("(%s) %d", base, n)
	} else if opts.Installable != "" {
		return nil, nil, 0, fmt.Errorf("iets complexity currently supports -expr or -file (installable --apply is Nix-only)")
	} else {
		return nil, nil, 0, fmt.Errorf("provide -expr or -file")
	}

	args := []string{"eval", "--no-cache", "--workers", "1"}
	if opts.Strict {
		args = append(args, "--strict")
	}
	if opts.Impure {
		args = append(args, "--impure")
	}
	args = append(args, "-E", evalExpr)

	cmd := exec.CommandContext(ctx, "iets", args...)
	cmd.Dir = opts.WorkDir
	cmd.Env = append(os.Environ(), "IETS_STATS=1", "IETS_PROGRESS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	t0 := time.Now()
	if err := cmd.Run(); err != nil {
		return nil, nil, 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	wallMs := float64(time.Since(t0).Microseconds()) / 1000.0

	ist, synth := profile.ParseIetsStats(stderr.Bytes())
	if ist == nil {
		return nil, nil, wallMs, fmt.Errorf("failed to parse IETS_STATS output")
	}
	return synth, ist, wallMs, nil
}

func attachStaticLintHints(funcs []FunctionScaling) {
	fileCache := make(map[string][]lint.Diagnostic)
	for i := range funcs {
		f := funcs[i].File
		if f == "" || strings.HasPrefix(f, "/nix/store/") || strings.HasPrefix(f, "«") {
			continue
		}
		diags, ok := fileCache[f]
		if !ok {
			if res, err := lint.RunPaths([]string{f}, lint.RunOptions{}); err == nil {
				diags = res.Diagnostics
			}
			fileCache[f] = diags
		}
		for _, d := range diags {
			if funcs[i].Line >= d.Line-2 && funcs[i].Line <= d.EndLine+2 {
				funcs[i].StaticHints = append(funcs[i].StaticHints,
					fmt.Sprintf("%s (%s): %s -> %s", d.RuleID, d.RuleName, d.Message, d.Suggestion))
			}
		}
	}
}

func readSourceLine(file string, line int) string {
	if file == "" || line <= 0 || strings.HasPrefix(file, "«") {
		return ""
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(raw), "\n")
	if line > len(lines) {
		return ""
	}
	s := strings.TrimSpace(lines[line-1])
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

func describeTarget(opts Options) string {
	if opts.Installable != "" {
		return opts.Installable
	}
	if opts.File != "" {
		if opts.Attr != "" {
			return opts.File + "#" + opts.Attr
		}
		return opts.File
	}
	s := strings.TrimSpace(opts.Expr)
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

// FormatLLM renders an LLM-ready asymptotic complexity scaling report.
func FormatLLM(rep *Report) string {
	var b strings.Builder
	b.WriteString("# nixperf Empirical Asymptotic Complexity Report\n\n")
	sizeStrs := make([]string, len(rep.Sizes))
	for i, s := range rep.Sizes {
		sizeStrs[i] = fmt.Sprintf("%d", s)
	}
	verdict := "Linear / Sublinear"
	if rep.HasSuperlinear {
		verdict = "**SUPERLINEAR BOTTLENECK DETECTED**"
	}
	fmt.Fprintf(&b, "- **Target**: `%s`\n", rep.Target)
	if rep.Evaluator != "" && rep.Evaluator != "nix" {
		fmt.Fprintf(&b, "- **Evaluator**: `%s`\n", rep.Evaluator)
	}
	fmt.Fprintf(&b, "- **Input sizes swept**: `[%s]` (%.1f ms total)\n", strings.Join(sizeStrs, ", "), rep.DurationMs)
	fmt.Fprintf(&b, "- **Dominant deterministic complexity**: **`%s`** (%s)\n\n", rep.OverallBigO, verdict)

	b.WriteString("## Global Evaluator Counter Scaling\n\n")
	b.WriteString("| Metric | Big-O | Exponent (α / tail) | R² | Observed Samples | Forecast @ N=10,000 |\n")
	b.WriteString("| :--- | :--- | ---: | ---: | :--- | ---: |\n")
	for _, m := range rep.GlobalMetrics {
		mark := ""
		if m.Fit.Superlinear {
			mark = " (!)"
		}
		fmt.Fprintf(&b, "| `%s` | **%s**%s | %.2f / %.2f | %.4f | %s | %s |\n",
			m.Name, m.Fit.BigO, mark, m.Fit.Exponent, m.Fit.TailExponent, m.Fit.R2,
			formatSampleList(m.Fit.Samples), formatForecast(m.Fit.Predicted10K))
	}
	b.WriteString("\n")

	if len(rep.SuperlinearFuncs) > 0 {
		fmt.Fprintf(&b, "## Superlinear Function Bottlenecks (%d)\n\n", len(rep.SuperlinearFuncs))
		b.WriteString("*These exact function definitions exhibit superlinear call-count growth as N increases.*\n\n")
		for i, fn := range rep.SuperlinearFuncs {
			fmt.Fprintf(&b, "%d. **`%s`** — **`%s`** (α=%.2f, tail=%.2f, R²=%.4f, @N=10K ≈ `%s` calls)\n",
				i+1, fn.Display, fn.Fit.BigO, fn.Fit.Exponent, fn.Fit.TailExponent, fn.Fit.R2, formatForecast(fn.Fit.Predicted10K))
			fmt.Fprintf(&b, "   - **Calls across N**: `%s`\n", formatSampleList(fn.Fit.Samples))
			if fn.Snippet != "" {
				fmt.Fprintf(&b, "   - **Code**: `%s`\n", fn.Snippet)
			}
			for _, h := range fn.StaticHints {
				fmt.Fprintf(&b, "   - **Static lint match**: %s\n", h)
			}
		}
		b.WriteString("\n")
	}

	if len(rep.SuperlinearPrimOps) > 0 {
		fmt.Fprintf(&b, "## Superlinear Builtin PrimOps (%d)\n\n", len(rep.SuperlinearPrimOps))
		for _, po := range rep.SuperlinearPrimOps {
			fmt.Fprintf(&b, "- `builtins.%s`: **%s** (α=%.2f, samples: `%s`, @N=10K ≈ `%s`)\n",
				po.Name, po.Fit.BigO, po.Fit.Exponent, formatSampleList(po.Fit.Samples), formatForecast(po.Fit.Predicted10K))
		}
		b.WriteString("\n")
	}

	return b.String()
}

func formatSampleList(vals []float64) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		if v == math.Trunc(v) {
			parts[i] = fmt.Sprintf("%.0f", v)
		} else {
			parts[i] = fmt.Sprintf("%.1f", v)
		}
	}
	return strings.Join(parts, " -> ")
}

func formatForecast(v float64) string {
	if math.IsInf(v, 0) || math.IsNaN(v) || v > 1e15 {
		return ">1e15 (blowup)"
	}
	switch {
	case v >= 1e9:
		return fmt.Sprintf("%.2fB", v/1e9)
	case v >= 1e6:
		return fmt.Sprintf("%.2fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

// FormatJSON renders Report as indented JSON.
func FormatJSON(rep *Report) (string, error) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
