package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/complexity"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/optimize"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/superopt"
)

const version = "0.1.0"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}
	switch args[0] {
	case "lint":
		return cmdLint(args[1:])
	case "profile":
		return cmdProfile(args[1:])
	case "compare":
		return cmdCompare(args[1:])
	case "optimize":
		return cmdOptimize(args[1:])
	case "superopt":
		return cmdSuperopt(args[1:])
	case "complexity":
		return cmdComplexity(args[1:])
	case "rules":
		return cmdRules(args[1:])
	case "version", "-v", "--version":
		fmt.Printf("nixperf %s\n", version)
		return 0
	case "help", "-h", "--help":
		printUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "nixperf: unknown subcommand %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Print(`nixperf — Nix evaluation profiler, LLM trace generator, and fast pathological-pattern linter

Usage:
  nixperf <command> [flags] [args...]

Commands:
  lint       Ultra-fast static linter & deterministic auto-fixer for pathological Nix patterns (CI-ready)
  profile    Profile Nix evaluation (time, CPU, peak RSS, GC, flamegraph, dominators, call trace) with LLM-digestible output
  optimize   Combined profile + static lint with runtime-to-code hotspot correlation for LLMs
  superopt   E-Graph equality-saturation superoptimizer with calibrated Nix cost model & live verification
  complexity Deterministic empirical Big-O scaling profiler pinpointing O(N^2)/O(b^N) functions & primops
  compare    Diff two profile JSON snapshots (metrics, function/primop deltas, dominators) with CI regression gates
  rules      List and document all pathological Nix lint rules
  version    Print nixperf version

Run 'nixperf <command> -h' for command-specific flags and examples.
`)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func cmdLint(args []string) int {
	fs := flag.NewFlagSet("lint", flag.ContinueOnError)
	format := fs.String("format", "text", "Output format: text, llm, json, sarif, github")
	fix := fs.Bool("fix", false, "Apply safe deterministic fixes in place")
	fixUnsafe := fs.Bool("fix-unsafe", false, "Also apply advisory (non-provably-safe) fixes when -fix is set")
	fixDryRun := fs.Bool("fix-dry-run", false, "Preview deterministic fixes as unified diffs without writing")
	showDiff := fs.Bool("diff", false, "Print unified diffs for fixes")
	failOn := fs.String("fail-on", "warning", "Exit 1 on findings at/above severity: error, warning, info, none")
	minSev := fs.String("min-severity", "info", "Minimum severity to report: error, warning, info")
	enable := fs.String("enable", "", "Comma-separated rule IDs/names to enable exclusively")
	disable := fs.String("disable", "", "Comma-separated rule IDs/names to disable")
	workers := fs.Int("workers", 0, "Number of parallel worker goroutines (0 = GOMAXPROCS)")
	useStdin := fs.Bool("stdin", false, "Read a single Nix expression from stdin")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf lint [flags] [paths...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	lintOpts := lint.Options{}
	if sev, ok := lint.ParseSeverity(*minSev); ok {
		lintOpts.MinSeverity = sev
	} else {
		fmt.Fprintf(os.Stderr, "nixperf lint: invalid -min-severity %q\n", *minSev)
		return 2
	}
	if *enable != "" {
		lintOpts.EnabledRules = make(map[string]bool)
		for _, tok := range strings.Split(*enable, ",") {
			if r, ok := lint.LookupRule(tok); ok {
				lintOpts.EnabledRules[r.ID] = true
			} else {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q\n", tok)
				return 2
			}
		}
	}
	if *disable != "" {
		lintOpts.DisabledRules = make(map[string]bool)
		for _, tok := range strings.Split(*disable, ",") {
			if r, ok := lint.LookupRule(tok); ok {
				lintOpts.DisabledRules[r.ID] = true
			} else {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q\n", tok)
				return 2
			}
		}
	}

	var res *lint.RunResult
	if *useStdin {
		start := time.Now()
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: read stdin: %v\n", err)
			return 2
		}
		parsed := nixparse.ParseBytes("<stdin>", src)
		diags := lint.AnalyzeFile(parsed, lintOpts)
		res = &lint.RunResult{
			FilesScanned: 1,
			BytesScanned: int64(len(src)),
			ParseErrors:  len(parsed.Errors),
			Diagnostics:  diags,
			Duration:     time.Since(start),
		}
		if (*fix || *fixDryRun || *showDiff) && len(diags) > 0 {
			newSrc, finalDiags, applied, _ := lint.ApplyFixesConverge("<stdin>", src, diags, lintOpts, *fixUnsafe, 5)
			res.AppliedFixes = applied
			if *fix && !*fixDryRun {
				fmt.Print(string(newSrc))
				return 0
			}
			res.Diagnostics = finalDiags
			if applied > 0 {
				res.Diffs = []string{lint.UnifiedDiff("<stdin>", src, newSrc)}
			}
		}
	} else {
		paths := fs.Args()
		if len(paths) == 0 {
			paths = []string{"."}
		}
		var err error
		res, err = lint.RunPaths(paths, lint.RunOptions{
			Lint:      lintOpts,
			Excludes:  excludes,
			Workers:   *workers,
			Fix:       *fix,
			FixUnsafe: *fixUnsafe,
			FixDryRun: *fixDryRun,
			ShowDiff:  *showDiff,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
	}

	switch strings.ToLower(*format) {
	case "text":
		fmt.Print(lint.FormatText(res))
	case "llm", "md", "markdown":
		fmt.Print(lint.FormatLLM(res))
	case "json":
		out, err := lint.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
		fmt.Print(out)
	case "sarif":
		out, err := lint.FormatSARIF(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
		fmt.Print(out)
	case "github", "gha":
		fmt.Print(lint.FormatGitHub(res))
	default:
		fmt.Fprintf(os.Stderr, "nixperf lint: unknown format %q\n", *format)
		return 2
	}

	if strings.ToLower(*failOn) == "none" {
		return 0
	}
	failSev, ok := lint.ParseSeverity(*failOn)
	if !ok {
		fmt.Fprintf(os.Stderr, "nixperf lint: invalid -fail-on %q\n", *failOn)
		return 2
	}
	for _, d := range res.Diagnostics {
		if d.Severity >= failSev {
			return 1
		}
	}
	return 0
}

func splitPassthroughArgs(args []string) (flagArgs []string, extraNixArgs []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func cmdProfile(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("profile", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate")
	file := fs.String("file", "", "Nix file to evaluate")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	profileMode := fs.String("profile-mode", "eval", "iets flamegraph mode: eval (time) or alloc (arena bytes)")
	format := fs.String("format", "llm", "Output format: llm, json")
	outPath := fs.String("out", "", "Write primary report to file instead of stdout")
	jsonOut := fs.String("json-out", "", "Also write machine-readable profile JSON to this path")
	freq := fs.Int("freq", 99, "Flamegraph sampling frequency in Hz (0 = every call)")
	noAutoResample := fs.Bool("no-auto-resample", false, "Disable exact resampling fallback for sub-350ms evals with <10 samples")
	traceCalls := fs.Bool("trace-calls", false, "Enable --trace-function-calls for exact nanosecond call timing")
	noTraceIFD := fs.Bool("no-trace-ifd", false, "Disable trace-import-from-derivation")
	useCache := fs.Bool("use-eval-cache", false, "Allow Nix eval cache (disabled by default for honest measurement)")
	impure := fs.Bool("impure", false, "Pass --impure to nix eval")
	instantiate := fs.Bool("instantiate", false, "Use nix-instantiate --eval instead of nix eval")
	runs := fs.Int("runs", 1, "Number of measured evaluation runs (reports median)")
	warmup := fs.Int("warmup", 0, "Number of unmeasured warmup runs")
	topN := fs.Int("top", 15, "Number of hotspots to include")
	saveRaw := fs.String("save-raw", "", "Directory to save raw stats.json, profile.folded, stdout, stderr")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf profile [flags] [installable] [-- extra nix args...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	pos := fs.Args()
	installable := ""
	if len(pos) > 0 {
		installable = pos[0]
		if len(pos) > 1 {
			extraNix = append(pos[1:], extraNix...)
		}
	}
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf profile: provide -expr, -file, or an installable (e.g. .#attr)\n")
		return 2
	}

	opts := profile.Options{
		Expr:         *expr,
		File:         *file,
		Installable:  installable,
		ExtraNixArgs: extraNix,
		Evaluator:    *evaluator,
		ProfileMode:  *profileMode,
		Instantiate:  *instantiate,
		UseEvalCache: *useCache,
		Impure:       *impure,
		Freq:         *freq,
		AutoResample: !*noAutoResample,
		TraceCalls:   *traceCalls,
		TraceIFD:     !*noTraceIFD,
		Runs:         *runs,
		Warmup:       *warmup,
		TopN:         *topN,
		SaveRawDir:   *saveRaw,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	}

	res, err := profile.Run(context.Background(), opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
		return 2
	}

	if *jsonOut != "" {
		raw, err := profile.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: marshal json: %v\n", err)
			return 2
		}
		if err := os.WriteFile(*jsonOut, []byte(raw), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: write %s: %v\n", *jsonOut, err)
			return 2
		}
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = profile.FormatLLM(res)
	case "json":
		var err error
		output, err = profile.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf profile: unknown format %q\n", *format)
		return 2
	}

	if *outPath != "" {
		if err := os.WriteFile(*outPath, []byte(output), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: write %s: %v\n", *outPath, err)
			return 2
		}
	} else {
		fmt.Print(output)
	}

	if res.ExitCode != 0 {
		return res.ExitCode
	}
	return 0
}

func cmdCompare(args []string) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	format := fs.String("format", "llm", "Output format: llm, json")
	maxTimeReg := fs.Float64("max-time-regression", 0, "Fail (exit 1) if wall time regresses more than this % (e.g. 10)")
	maxRSSReg := fs.Float64("max-rss-regression", 0, "Fail (exit 1) if peak RSS regresses more than this %")
	maxAllocReg := fs.Float64("max-alloc-regression", 0, "Fail (exit 1) if GC allocated bytes regress more than this %")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf compare [flags] <baseline.json> <candidate.json>\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 2 {
		fmt.Fprintf(os.Stderr, "nixperf compare: requires exactly 2 JSON profile paths (baseline and candidate)\n")
		return 2
	}

	base, err := profile.LoadProfileJSON(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf compare: load baseline: %v\n", err)
		return 2
	}
	cand, err := profile.LoadProfileJSON(fs.Arg(1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf compare: load candidate: %v\n", err)
		return 2
	}

	res := compare.Compare(base, cand, compare.Thresholds{
		MaxTimeRegressionPct:  *maxTimeReg,
		MaxRSSRegressionPct:   *maxRSSReg,
		MaxAllocRegressionPct: *maxAllocReg,
	})

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(compare.FormatLLM(res))
	case "json":
		out, err := compare.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf compare: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf compare: unknown format %q\n", *format)
		return 2
	}

	if res.GateFailed {
		return 1
	}
	return 0
}

func cmdOptimize(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("optimize", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate and optimize")
	file := fs.String("file", "", "Nix file to evaluate and optimize")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	format := fs.String("format", "llm", "Output format: llm, json")
	saveBaseline := fs.String("save-baseline", "", "Save profile baseline JSON to this path for later `nixperf compare`")
	freq := fs.Int("freq", 99, "Flamegraph sampling frequency in Hz (0 = every call)")
	traceCalls := fs.Bool("trace-calls", false, "Enable --trace-function-calls")
	impure := fs.Bool("impure", false, "Pass --impure to nix eval")
	runs := fs.Int("runs", 1, "Number of measured runs")
	var lintPaths multiFlag
	fs.Var(&lintPaths, "lint-path", "Additional Nix file or directory to statically analyze and correlate (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf optimize [flags] [installable] [-- extra nix args...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	pos := fs.Args()
	installable := ""
	if len(pos) > 0 {
		installable = pos[0]
		if len(pos) > 1 {
			extraNix = append(pos[1:], extraNix...)
		}
	}
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf optimize: provide -expr, -file, or an installable\n")
		return 2
	}

	rep, err := optimize.Run(context.Background(), optimize.Options{
		Profile: profile.Options{
			Expr:         *expr,
			File:         *file,
			Installable:  installable,
			ExtraNixArgs: extraNix,
			Evaluator:    *evaluator,
			Impure:       *impure,
			Freq:         *freq,
			AutoResample: true,
			TraceCalls:   *traceCalls,
			TraceIFD:     true,
			Runs:         *runs,
		},
		LintPaths:    lintPaths,
		SaveBaseline: *saveBaseline,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(optimize.FormatLLM(rep))
	case "json":
		out, err := optimize.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf optimize: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdRules(args []string) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	format := fs.String("format", "text", "Output format: text, llm, json")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf rules [flags] [rule-id-or-name]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	var rules []lint.RuleMeta
	if fs.NArg() > 0 {
		r, ok := lint.LookupRule(fs.Arg(0))
		if !ok {
			fmt.Fprintf(os.Stderr, "nixperf rules: unknown rule %q\n", fs.Arg(0))
			return 2
		}
		rules = []lint.RuleMeta{r}
	} else {
		rules = lint.Catalog()
	}

	switch strings.ToLower(*format) {
	case "json":
		raw, err := json.MarshalIndent(rules, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf rules: %v\n", err)
			return 2
		}
		fmt.Println(string(raw))
	case "llm", "md", "markdown":
		fmt.Print("# nixperf Pathological Nix Pattern Rules\n\n")
		for _, r := range rules {
			fix := "suggestion"
			if r.AutoFixable {
				fix = "deterministic `--fix`"
			}
			fmt.Printf("## [`%s`](%s) (`%s`) — %s | %s | %s\n\n", r.ID, r.DocsURL, r.Name, r.Severity, r.Category, fix)
			fmt.Printf("**%s**\n\n%s\n\n- **Impact**: %s\n- **Fix**: %s\n- **Docs**: %s\n- **Bad**: `%s`\n- **Good**: `%s`\n\n",
				r.Title, r.Summary, r.Impact, r.FixGuide, r.DocsURL, r.BadExample, r.GoodExample)
		}
	case "text":
		if len(rules) == 1 {
			r := rules[0]
			fmt.Printf("%s (%s) [%s/%s] autofix=%v\n", r.ID, r.Name, r.Severity, r.Category, r.AutoFixable)
			fmt.Printf("  Title:   %s\n", r.Title)
			fmt.Printf("  Summary: %s\n", r.Summary)
			fmt.Printf("  Impact:  %s\n", r.Impact)
			fmt.Printf("  Fix:     %s\n", r.FixGuide)
			fmt.Printf("  Docs:    %s\n", r.DocsURL)
			fmt.Printf("  Bad:     %s\n", r.BadExample)
			fmt.Printf("  Good:    %s\n", r.GoodExample)
			return 0
		}
		fmt.Printf("%-8s %-28s %-8s %-11s %-7s %s\n", "ID", "NAME", "SEVERITY", "CATEGORY", "AUTOFIX", "TITLE")
		for _, r := range rules {
			af := "no"
			if r.AutoFixable {
				af = "yes"
			}
			fmt.Printf("%-8s %-28s %-8s %-11s %-7s %s\n", r.ID, r.Name, r.Severity, r.Category, af, r.Title)
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf rules: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdSuperopt(args []string) int {
	fs := flag.NewFlagSet("superopt", flag.ContinueOnError)
	expr := fs.String("expr", "", "Single Nix expression to superoptimize")
	prelude := fs.String("prelude", "", "Optional Nix prelude (e.g. `let xs = ...; in`) used with -verify")
	format := fs.String("format", "llm", "Output format: text, llm, json")
	verify := fs.Bool("verify", false, "Run live nix-instantiate semantic equivalence check & NIX_SHOW_STATS benchmark (with -expr)")
	explain := fs.Bool("explain", true, "Show algebraic E-Graph derivation chain")
	fix := fs.Bool("fix", false, "Apply discovered superoptimizations in place (with round-trip parse verification)")
	fixDryRun := fs.Bool("fix-dry-run", false, "Preview unified diffs without modifying files")
	showDiff := fs.Bool("diff", false, "Print unified diffs for optimizations")
	minDrop := fs.Float64("min-drop", 50.0, "Minimum calibrated evaluator cost drop to report")
	maxIters := fs.Int("max-iters", 12, "Maximum E-Graph saturation iterations")
	maxNodes := fs.Int("max-nodes", 2500, "Maximum E-Graph nodes per site")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf superopt [flags] [paths...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	rep, err := superopt.Run(context.Background(), superopt.Options{
		Expr:          *expr,
		Prelude:       *prelude,
		Paths:         fs.Args(),
		Excludes:      excludes,
		MaxIterations: *maxIters,
		MaxNodes:      *maxNodes,
		MinCostDrop:   *minDrop,
		Verify:        *verify,
		Explain:       *explain,
		Fix:           *fix,
		FixDryRun:     *fixDryRun,
		ShowDiff:      *showDiff,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf superopt: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "text":
		fmt.Print(superopt.FormatText(rep, *explain))
	case "llm", "md", "markdown":
		fmt.Print(superopt.FormatLLM(rep, *explain))
	case "json":
		out, err := superopt.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf superopt: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf superopt: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdComplexity(args []string) int {
	fs := flag.NewFlagSet("complexity", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix function of N to sweep, e.g. `n: ...`")
	file := fs.String("file", "", "Nix file evaluating to a function of N")
	attr := fs.String("attr", "", "Optional attribute inside -file")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	sizesStr := fs.String("sizes", "20,40,80,160", "Comma-separated input sizes N to sweep (at least 3)")
	strict := fs.Bool("strict", true, "Pass --strict to nix-instantiate")
	impure := fs.Bool("impure", false, "Pass --impure to nix eval")
	topN := fs.Int("top", 15, "Maximum number of superlinear functions to display")
	format := fs.String("format", "llm", "Output format: llm, json")
	failSuper := fs.Bool("fail-superlinear", false, "Exit 1 if any superlinear (O(N^2)+ / exponential) scaling is detected")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf complexity [flags] [installable]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	var sizes []int
	for _, tok := range strings.Split(*sizesStr, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		var v int
		if _, err := fmt.Sscanf(tok, "%d", &v); err != nil || v <= 0 {
			fmt.Fprintf(os.Stderr, "nixperf complexity: invalid size %q\n", tok)
			return 2
		}
		sizes = append(sizes, v)
	}

	installable := ""
	if fs.NArg() > 0 {
		installable = fs.Arg(0)
	}
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf complexity: provide -expr, -file, or an installable\n")
		return 2
	}

	rep, err := complexity.Run(context.Background(), complexity.Options{
		Expr:        *expr,
		File:        *file,
		Attr:        *attr,
		Installable: installable,
		Evaluator:   *evaluator,
		Sizes:       sizes,
		Strict:      *strict,
		Impure:      *impure,
		TopN:        *topN,
		Timeout:     time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(complexity.FormatLLM(rep))
	case "json":
		out, err := complexity.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf complexity: unknown format %q\n", *format)
		return 2
	}
	if *failSuper && rep.HasSuperlinear {
		return 1
	}
	return 0
}
