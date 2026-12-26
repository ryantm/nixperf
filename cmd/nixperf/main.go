package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/autotune"
	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/complexity"
	"github.com/ryantm/nixperf/internal/config"
	"github.com/ryantm/nixperf/internal/graph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/lsp"
	"github.com/ryantm/nixperf/internal/mcp"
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
	case "autotune":
		return cmdAutotune(args[1:])
	case "superopt":
		return cmdSuperopt(args[1:])
	case "complexity":
		return cmdComplexity(args[1:])
	case "scale":
		return cmdScale(args[1:])
	case "duel":
		return cmdDuel(args[1:])
	case "graph":
		return cmdGraph(args[1:])
	case "bisect":
		return cmdBisect(args[1:])
	case "mcp":
		return cmdMCP(args[1:])
	case "lsp":
		return cmdLSP(args[1:])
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
  lint       Ultra-fast static linter & auto-fixer (nixperf.toml, presets, -diff-only, -profile PGO, rich/SARIF/GitHub output)
  profile    Profile Nix/iets eval (time, CPU, RSS timeline, GC/arena, NixOS modules, flamegraph: LLM/JSON/HTML/Speedscope/Firefox)
  optimize   Combined profile + static lint + profile-guided E-Graph superopt (-superopt) for LLMs
  autotune   Closed-loop autonomous speculative optimizer with differential parity verification & tournament benchmarking
  superopt   E-Graph equality-saturation superoptimizer with calibrated Nix/iets cost models & live verification
  complexity Deterministic empirical Big-O scaling profiler & autonomous library hunter (-hunt)
  bisect     Deterministic O(log C) git performance bisect over Nix/iets evaluator counters
  scale      Multi-worker iets parallel scaling & scheduler contention sweep
  duel       Head-to-head differential benchmark comparing nix vs iets on the same evaluation
  graph      Whole-program static Nix dependency graph, blame chains, diamonds & Mermaid export
  compare    Diff two profile JSON snapshots (benchstat-grade stats, deltas, red/blue diff HTML) with CI regression gates
  mcp        Start Model Context Protocol (MCP) JSON-RPC 2.0 stdio server for AI coding agents
  lsp        Start Nix Performance Language Server (LSP 3.17) over stdio with diagnostics, hover & quickfix/E-Graph actions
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
	format := fs.String("format", "text", "Output format: text, rich, llm, json, sarif, github")
	colorMode := fs.String("color", "auto", "ANSI color mode for -format rich: auto, always, never")
	configPath := fs.String("config", "", "Path to nixperf.toml configuration file")
	noConfig := fs.Bool("no-config", false, "Disable automatic nixperf.toml discovery")
	preset := fs.String("preset", "", "Rule preset: strict, recommended, minimal, iets, nixos")
	diffOnly := fs.Bool("diff-only", false, "Filter diagnostics to lines changed in git working tree (or since -new-from-rev)")
	newFromRev := fs.String("new-from-rev", "", "Filter diagnostics to lines changed since git revision (e.g. main, HEAD~1)")
	profilePath := fs.String("profile", "", "Path to profile JSON for profile-guided lint heat prioritization")
	suppressColdInfo := fs.Bool("suppress-cold-info", true, "Suppress info diagnostics in 0%-heat files when -profile is used")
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

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	paths := fs.Args()
	if !*useStdin && len(paths) == 0 {
		paths = []string{"."}
	}

	// Load nixperf.toml configuration (explicit -config or auto-discovered unless -no-config / -stdin).
	var cfg *config.Config
	resolvedConfigPath := *configPath
	if resolvedConfigPath == "" && !*noConfig && !*useStdin {
		startDir := "."
		if len(paths) > 0 {
			startDir = paths[0]
		}
		resolvedConfigPath = config.Discover(startDir)
	}
	if resolvedConfigPath != "" {
		loaded, err := config.Load(resolvedConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
		cfg = loaded
	}

	// Precedence: built-in defaults < nixperf.toml < explicit CLI flags.
	effectivePreset := *preset
	effectiveMinSev := *minSev
	effectiveFailOn := *failOn
	effectiveColor := *colorMode
	var effectiveExcludes []string
	if cfg != nil {
		if !setFlags["preset"] && cfg.Preset != "" {
			effectivePreset = cfg.Preset
		}
		if !setFlags["min-severity"] && cfg.MinSeverity != "" {
			effectiveMinSev = cfg.MinSeverity
		}
		if !setFlags["fail-on"] && cfg.FailOn != "" {
			effectiveFailOn = cfg.FailOn
		}
		if !setFlags["color"] && cfg.Color != "" {
			effectiveColor = cfg.Color
		}
		effectiveExcludes = append(effectiveExcludes, cfg.Exclude...)
	}
	effectiveExcludes = append(effectiveExcludes, excludes...)

	lintOpts := lint.Options{}
	if sev, ok := lint.ParseSeverity(effectiveMinSev); ok {
		lintOpts.MinSeverity = sev
	} else {
		fmt.Fprintf(os.Stderr, "nixperf lint: invalid -min-severity %q\n", effectiveMinSev)
		return 2
	}

	// Apply preset before explicit -enable/-disable overrides.
	if effectivePreset != "" {
		if err := lint.ApplyPreset(effectivePreset, &lintOpts); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
	}

	if setFlags["enable"] {
		lintOpts.EnabledRules = make(map[string]bool)
		for _, tok := range strings.Split(*enable, ",") {
			if r, ok := lint.LookupRule(tok); ok {
				lintOpts.EnabledRules[r.ID] = true
			} else {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q\n", tok)
				return 2
			}
		}
	} else if cfg != nil && len(cfg.Enable) > 0 {
		if lintOpts.EnabledRules == nil && strings.TrimSpace(effectivePreset) == "" {
			lintOpts.EnabledRules = make(map[string]bool, len(cfg.Enable))
		}
		for _, tok := range cfg.Enable {
			r, ok := lint.LookupRule(tok)
			if !ok {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q in config enable\n", tok)
				return 2
			}
			if lintOpts.EnabledRules != nil {
				lintOpts.EnabledRules[r.ID] = true
			}
			if lintOpts.DisabledRules != nil {
				delete(lintOpts.DisabledRules, r.ID)
			}
		}
	}

	if cfg != nil && len(cfg.Disable) > 0 {
		if lintOpts.DisabledRules == nil {
			lintOpts.DisabledRules = make(map[string]bool)
		}
		for _, tok := range cfg.Disable {
			r, ok := lint.LookupRule(tok)
			if !ok {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q in config disable\n", tok)
				return 2
			}
			lintOpts.DisabledRules[r.ID] = true
		}
	}
	if *disable != "" {
		if lintOpts.DisabledRules == nil {
			lintOpts.DisabledRules = make(map[string]bool)
		}
		for _, tok := range strings.Split(*disable, ",") {
			if r, ok := lint.LookupRule(tok); ok {
				lintOpts.DisabledRules[r.ID] = true
			} else {
				fmt.Fprintf(os.Stderr, "nixperf lint: unknown rule %q\n", tok)
				return 2
			}
		}
	}

	var pathOverrides []lint.PathOverride
	if cfg != nil && len(cfg.Overrides) > 0 {
		var err error
		pathOverrides, err = lint.PathOverridesFromConfig(cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
	}

	var prof *profile.ProfileResult
	if *profilePath != "" {
		var err error
		prof, err = profile.LoadProfileJSON(*profilePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: load -profile: %v\n", err)
			return 2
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
		var err error
		res, err = lint.RunPaths(paths, lint.RunOptions{
			Lint:      lintOpts,
			Excludes:  effectiveExcludes,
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

	if len(pathOverrides) > 0 {
		res.Diagnostics = lint.ApplyPathOverrides(res.Diagnostics, pathOverrides)
	}
	if strings.EqualFold(strings.TrimSpace(effectivePreset), "iets") {
		res.Diagnostics = lint.AnnotateIetsPriority(res.Diagnostics)
	}
	if *diffOnly || *newFromRev != "" {
		repoDir := "."
		if !*useStdin && len(paths) > 0 {
			if fi, err := os.Stat(paths[0]); err == nil && !fi.IsDir() {
				repoDir = filepath.Dir(paths[0])
			} else {
				repoDir = paths[0]
			}
		}
		filtered, err := lint.FilterByGitDiff(repoDir, *newFromRev, res.Diagnostics)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
		res.Diagnostics = filtered
	}
	if prof != nil {
		res.Diagnostics = lint.ApplyProfileHeat(res.Diagnostics, prof, *suppressColdInfo)
	}

	switch strings.ToLower(*format) {
	case "text":
		fmt.Print(lint.FormatText(res))
	case "rich":
		isTTY := false
		if fi, err := os.Stdout.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			isTTY = true
		}
		fmt.Print(lint.FormatRich(res, lint.ShouldUseColor(effectiveColor, isTTY)))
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

	if strings.ToLower(effectiveFailOn) == "none" {
		return 0
	}
	failSev, ok := lint.ParseSeverity(effectiveFailOn)
	if !ok {
		fmt.Fprintf(os.Stderr, "nixperf lint: invalid -fail-on %q\n", effectiveFailOn)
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
	format := fs.String("format", "llm", "Output format: llm, json, html, speedscope, firefox")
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
	case "html":
		output = profile.FormatHTML(res)
	case "speedscope":
		var err error
		output, err = profile.FormatSpeedscope(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	case "firefox", "firefox-profiler":
		var err error
		output, err = profile.FormatFirefoxProfiler(res)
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
	format := fs.String("format", "llm", "Output format: llm, json, html")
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
	case "html":
		fmt.Print(compare.FormatDiffHTML(base, cand, res))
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
	useSuperopt := fs.Bool("superopt", false, "Run profile-guided E-Graph superoptimization on hot files/lines")
	superoptTarget := fs.String("superopt-target", "", "E-Graph cost model target for -superopt: nix, iets, or both (defaults to evaluator)")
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

	normSuperoptTarget := strings.ToLower(strings.TrimSpace(*superoptTarget))
	switch normSuperoptTarget {
	case "", "nix", "iets", "both":
	default:
		fmt.Fprintf(os.Stderr, "nixperf optimize: invalid -superopt-target %q (expected nix, iets, or both)\n", *superoptTarget)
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
		LintPaths:      lintPaths,
		SaveBaseline:   *saveBaseline,
		Superopt:       *useSuperopt,
		SuperoptTarget: normSuperoptTarget,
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
	target := fs.String("target", "nix", "Evaluator cost model target: nix, iets, or both")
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

	normTarget := strings.ToLower(strings.TrimSpace(*target))
	switch normTarget {
	case "", "nix", "iets", "both":
	default:
		fmt.Fprintf(os.Stderr, "nixperf superopt: invalid -target %q (expected nix, iets, or both)\n", *target)
		return 2
	}

	rep, err := superopt.Run(context.Background(), superopt.Options{
		Expr:          *expr,
		Prelude:       *prelude,
		Target:        normTarget,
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
	file := fs.String("file", "", "Nix file evaluating to a function of N (or library file with -hunt)")
	attr := fs.String("attr", "", "Optional attribute inside -file")
	hunt := fs.Bool("hunt", false, "Autonomous library complexity hunt over exported functions in -file")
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

	if *hunt {
		huntFile := *file
		if huntFile == "" && fs.NArg() > 0 {
			huntFile = fs.Arg(0)
		}
		if huntFile == "" {
			fmt.Fprintf(os.Stderr, "nixperf complexity -hunt: provide -file <path.nix>\n")
			return 2
		}
		hrep, err := complexity.RunHunt(context.Background(), complexity.HuntOptions{
			File:      huntFile,
			Evaluator: *evaluator,
			Sizes:     sizes,
			Strict:    *strict,
			Impure:    *impure,
			TopN:      *topN,
			Timeout:   time.Duration(*timeoutSec) * time.Second,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf complexity -hunt: %v\n", err)
			return 2
		}
		switch strings.ToLower(*format) {
		case "llm", "md", "markdown":
			fmt.Print(complexity.FormatHuntLLM(hrep))
		case "json":
			out, err := complexity.FormatHuntJSON(hrep)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf complexity -hunt: %v\n", err)
				return 2
			}
			fmt.Print(out)
		default:
			fmt.Fprintf(os.Stderr, "nixperf complexity: unknown format %q\n", *format)
			return 2
		}
		if *failSuper && hrep.SuperlinearCount > 0 {
			return 1
		}
		return 0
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

func cmdScale(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("scale", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate")
	file := fs.String("file", "", "Nix file to evaluate")
	workersStr := fs.String("workers", "1,2,4", "Comma-separated iets worker counts to sweep (e.g. 1,2,4)")
	runs := fs.Int("runs", 3, "Number of measured runs per worker count")
	warmup := fs.Int("warmup", 0, "Number of unmeasured warmup runs per worker count")
	format := fs.String("format", "llm", "Output format: llm, json")
	strict := fs.Bool("strict", true, "Pass --strict to iets eval")
	impure := fs.Bool("impure", false, "Pass --impure to iets eval")
	useCache := fs.Bool("use-eval-cache", false, "Allow iets eval cache (disabled by default)")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf scale [flags] [installable] [-- extra nix args...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	var workers []int
	for _, tok := range strings.Split(*workersStr, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		var v int
		if _, err := fmt.Sscanf(tok, "%d", &v); err != nil || v <= 0 {
			fmt.Fprintf(os.Stderr, "nixperf scale: invalid worker count %q\n", tok)
			return 2
		}
		workers = append(workers, v)
	}
	if len(workers) == 0 {
		fmt.Fprintf(os.Stderr, "nixperf scale: -workers must specify at least one positive integer\n")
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
		fmt.Fprintf(os.Stderr, "nixperf scale: provide -expr, -file, or an installable (e.g. .#attr)\n")
		return 2
	}

	res, err := profile.RunIetsScaling(context.Background(), profile.ScalingOptions{
		Expr:         *expr,
		File:         *file,
		Installable:  installable,
		ExtraNixArgs: extraNix,
		Impure:       *impure,
		UseEvalCache: *useCache,
		NoStrict:     !*strict,
		Workers:      workers,
		Runs:         *runs,
		Warmup:       *warmup,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf scale: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(profile.FormatScalingLLM(res))
	case "json":
		out, err := profile.FormatScalingJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf scale: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf scale: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdDuel(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("duel", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to benchmark on both nix and iets")
	file := fs.String("file", "", "Nix file to benchmark on both nix and iets")
	runs := fs.Int("runs", 3, "Number of measured runs per evaluator")
	warmup := fs.Int("warmup", 0, "Number of unmeasured warmup runs per evaluator")
	format := fs.String("format", "llm", "Output format: llm, json")
	strict := fs.Bool("strict", true, "Pass --strict to iets eval (nix eval is strict by default)")
	impure := fs.Bool("impure", false, "Pass --impure to both evaluators")
	useCache := fs.Bool("use-eval-cache", false, "Allow eval cache on both evaluators")
	freq := fs.Int("freq", 99, "Flamegraph sampling frequency in Hz for nix")
	topN := fs.Int("top", 15, "Number of hotspots to include")
	profileMode := fs.String("profile-mode", "eval", "iets flamegraph mode: eval or alloc")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf duel [flags] [installable] [-- extra nix args...]\n\nFlags:\n")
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
		fmt.Fprintf(os.Stderr, "nixperf duel: provide -expr, -file, or an installable (e.g. .#attr)\n")
		return 2
	}
	if *strict {
		extraNix = append([]string{"--strict"}, extraNix...)
	}

	res, err := compare.RunDuel(context.Background(), compare.DuelOptions{
		Expr:         *expr,
		File:         *file,
		Installable:  installable,
		ExtraNixArgs: extraNix,
		UseEvalCache: *useCache,
		Impure:       *impure,
		Runs:         *runs,
		Warmup:       *warmup,
		Freq:         *freq,
		TopN:         *topN,
		ProfileMode:  *profileMode,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf duel: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(compare.FormatDuelLLM(res))
	case "json":
		out, err := compare.FormatDuelJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf duel: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf duel: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdGraph(args []string) int {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	format := fs.String("format", "llm", "Output format: llm, json, mermaid")
	maxNodes := fs.Int("max-nodes", 60, "Maximum nodes to render in mermaid output")
	workers := fs.Int("workers", 0, "Number of parallel worker goroutines (0 = GOMAXPROCS)")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf graph [flags] [path]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	rootDir := "."
	if fs.NArg() > 0 {
		rootDir = fs.Arg(0)
	}

	rep, err := graph.AnalyzeDir(rootDir, graph.BuildOptions{
		Excludes: excludes,
		Workers:  *workers,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf graph: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(graph.FormatLLM(rep))
	case "json":
		out, err := graph.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf graph: %v\n", err)
			return 2
		}
		fmt.Print(out)
	case "mermaid", "mmd":
		fmt.Print(graph.FormatMermaid(rep, *maxNodes))
	default:
		fmt.Fprintf(os.Stderr, "nixperf graph: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdBisect(args []string) int {
	fs := flag.NewFlagSet("bisect", flag.ContinueOnError)
	goodRef := fs.String("good", "", "Known-good baseline git ref (commit, tag, or branch; required)")
	badRef := fs.String("bad", "HEAD", "Regressed git ref")
	expr := fs.String("expr", "", "Nix expression to evaluate inside each commit's worktree")
	file := fs.String("file", "", "Nix file (relative to repo) to evaluate at each commit")
	attr := fs.String("attr", "", "Optional attribute inside -file")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	metric := fs.String("metric", "calls", "Deterministic counter metric: "+strings.Join(complexity.SupportedBisectMetrics(), ", "))
	threshold := fs.Float64("threshold", 10.0, "Regression threshold in % above good baseline")
	strict := fs.Bool("strict", true, "Pass --strict to evaluator")
	impure := fs.Bool("impure", false, "Pass --impure to evaluator")
	firstParent := fs.Bool("first-parent", true, "Prefer --first-parent ancestry path")
	repoDir := fs.String("repo", ".", "Path to git repository")
	format := fs.String("format", "llm", "Output format: llm, json")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf bisect [flags] [installable]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	installable := ""
	if fs.NArg() > 0 {
		installable = fs.Arg(0)
	}
	if *goodRef == "" {
		fmt.Fprintf(os.Stderr, "nixperf bisect: -good ref is required\n")
		return 2
	}
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf bisect: provide -expr, -file, or an installable\n")
		return 2
	}

	rep, err := complexity.RunBisect(context.Background(), complexity.BisectOptions{
		RepoDir:      *repoDir,
		GoodRef:      *goodRef,
		BadRef:       *badRef,
		Expr:         *expr,
		File:         *file,
		Attr:         *attr,
		Installable:  installable,
		Evaluator:    *evaluator,
		Metric:       *metric,
		ThresholdPct: *threshold,
		Strict:       *strict,
		Impure:       *impure,
		FirstParent:  *firstParent,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf bisect: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(complexity.FormatBisectLLM(rep))
	case "json":
		out, err := complexity.FormatBisectJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf bisect: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf bisect: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdAutotune(args []string) int {
	fs := flag.NewFlagSet("autotune", flag.ContinueOnError)
	file := fs.String("file", "", "Path to the .nix file to optimize (required)")
	evalExpr := fs.String("eval-expr", "", "Optional Nix expression to evaluate (e.g. importing -file)")
	evalFile := fs.String("eval-file", "", "Optional separate Nix file to evaluate")
	evalAttr := fs.String("eval-attr", "", "Optional attribute inside -eval-file or -file to evaluate")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	target := fs.String("target", "", "E-Graph cost model target: nix, iets, or both (defaults to evaluator)")
	includeUnsafe := fs.Bool("include-unsafe", false, "Also evaluate opt-in advisory lint fixes (e.g. PERF233)")
	strict := fs.Bool("strict", true, "Pass --strict to iets eval for deep value parity checking")
	apply := fs.Bool("apply", false, "Write the winning parity-verified patch to -file (unless -dry-run is set)")
	dryRun := fs.Bool("dry-run", false, "Never modify -file permanently; preview unified diff only")
	maxCandidates := fs.Int("max-candidates", 0, "Maximum candidate patch sets to evaluate (0 = default 8)")
	runs := fs.Int("runs", 1, "Measured evaluation runs per baseline/candidate")
	impure := fs.Bool("impure", false, "Pass --impure to evaluator")
	format := fs.String("format", "llm", "Output format: llm, json")
	timeoutSec := fs.Int("timeout", 0, "Per-evaluation timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf autotune [flags] [-file <path.nix>]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	targetFile := *file
	if targetFile == "" && fs.NArg() > 0 {
		targetFile = fs.Arg(0)
	}
	if targetFile == "" {
		fmt.Fprintf(os.Stderr, "nixperf autotune: -file <path.nix> is required\n")
		return 2
	}

	normTarget := strings.ToLower(strings.TrimSpace(*target))
	switch normTarget {
	case "", "nix", "iets", "both":
	default:
		fmt.Fprintf(os.Stderr, "nixperf autotune: invalid -target %q (expected nix, iets, or both)\n", *target)
		return 2
	}

	rep, err := autotune.Run(context.Background(), autotune.Options{
		TargetFile:    targetFile,
		EvalExpr:      *evalExpr,
		EvalFile:      *evalFile,
		EvalAttr:      *evalAttr,
		Evaluator:     *evaluator,
		Target:        normTarget,
		IncludeUnsafe: *includeUnsafe,
		Strict:        *strict,
		Apply:         *apply,
		DryRun:        *dryRun,
		MaxCandidates: *maxCandidates,
		Runs:          *runs,
		Impure:        *impure,
		Timeout:       time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf autotune: %v\n", err)
		return 2
	}

	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		fmt.Print(autotune.FormatLLM(rep))
	case "json":
		out, err := autotune.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf autotune: %v\n", err)
			return 2
		}
		fmt.Print(out)
	default:
		fmt.Fprintf(os.Stderr, "nixperf autotune: unknown format %q\n", *format)
		return 2
	}
	return 0
}

func cmdMCP(args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "Print MCP server version and protocol version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf mcp [flags]\n\nStarts the nixperf Model Context Protocol (MCP) JSON-RPC 2.0 server on stdin/stdout.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Printf("nixperf mcp %s (protocol %s)\n", version, mcp.ProtocolVersion)
		return 0
	}
	if err := mcp.RunStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf mcp: %v\n", err)
		return 2
	}
	return 0
}

func cmdLSP(args []string) int {
	fs := flag.NewFlagSet("lsp", flag.ContinueOnError)
	target := fs.String("target", "nix", "E-Graph cost model target for hover & code actions: nix, iets, or both")
	showVersion := fs.Bool("version", false, "Print LSP server version")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf lsp [flags]\n\nStarts the nixperf Language Server Protocol (LSP 3.17) server on stdin/stdout.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Printf("nixperf lsp %s\n", version)
		return 0
	}
	normTarget := strings.ToLower(strings.TrimSpace(*target))
	switch normTarget {
	case "", "nix", "iets", "both":
	default:
		fmt.Fprintf(os.Stderr, "nixperf lsp: invalid -target %q (expected nix, iets, or both)\n", *target)
		return 2
	}
	if err := lsp.RunStdioWithOptions(context.Background(), os.Stdin, os.Stdout, lsp.Options{
		Target:  normTarget,
		Version: version,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lsp: %v\n", err)
		return 2
	}
	return 0
}
