package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/autotune"
	"github.com/ryantm/nixperf/internal/buildprof"
	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/optimize"
	"github.com/ryantm/nixperf/internal/profile"
)

func cmdProfile(args []string) int {
	if isScale, workersVal, rest := extractModeFlag(args, "scale", looksLikeSizeList); isScale {
		if workersVal != "" {
			rest = append([]string{"-workers", workersVal}, rest...)
		}
		return runScale("profile -scale", rest)
	}

	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("profile", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate")
	file := fs.String("file", "", "Nix file to evaluate")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	profileMode := fs.String("profile-mode", "eval", "iets flamegraph mode: eval (time) or alloc (arena bytes)")
	dual := fs.Bool("dual", false, "Run dual iets Time x Alloc correlation matrix (eval + alloc passes)")
	live := fs.Bool("live", false, "Show live ~10 Hz ANSI elapsed/RSS progress on stderr during evaluation")
	_ = fs.Bool("scale", false, "Run multi-worker iets parallel scaling sweep (accepts optional worker list, e.g. -scale 1,2,4)")
	format := fs.String("format", "llm", "Output format: llm, json, html, speedscope, firefox, pprof")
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
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
		return 2
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf profile: provide -expr, -file, or an installable (e.g. .#attr)\n")
		return 2
	}

	profOpts := profile.Options{
		Expr:         *expr,
		File:         *file,
		Installable:  installable,
		ExtraNixArgs: extraNix,
		Evaluator:    evalKind,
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
	if *live {
		profOpts.LiveWriter = os.Stderr
	}

	if *dual {
		if setFlags["evaluator"] && evalKind != "iets" {
			fmt.Fprintf(os.Stderr, "nixperf profile -dual: requires -evaluator iets (got %q)\n", evalKind)
			return 2
		}
		lowerFmt := strings.ToLower(*format)
		if lowerFmt != "llm" && lowerFmt != "md" && lowerFmt != "markdown" && lowerFmt != "json" {
			fmt.Fprintf(os.Stderr, "nixperf profile -dual: unsupported format %q (expected llm or json)\n", *format)
			return 2
		}
		dualRes, err := profile.RunIetsDual(context.Background(), profOpts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile -dual: %v\n", err)
			return 2
		}
		if *jsonOut != "" {
			raw, err := profile.FormatDualJSON(dualRes)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf profile -dual: marshal json: %v\n", err)
				return 2
			}
			if err := writeOutput(*jsonOut, raw); err != nil {
				fmt.Fprintf(os.Stderr, "nixperf profile -dual: %v\n", err)
				return 2
			}
		}
		var output string
		switch lowerFmt {
		case "llm", "md", "markdown":
			output = profile.FormatDualLLM(dualRes)
		case "json":
			output, err = profile.FormatDualJSON(dualRes)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf profile -dual: %v\n", err)
				return 2
			}
		}
		if err := writeOutput(*outPath, output); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile -dual: %v\n", err)
			return 2
		}
		if dualRes.EvalProfile != nil && dualRes.EvalProfile.ExitCode != 0 {
			return dualRes.EvalProfile.ExitCode
		}
		if dualRes.AllocProfile != nil && dualRes.AllocProfile.ExitCode != 0 {
			return dualRes.AllocProfile.ExitCode
		}
		return 0
	}

	res, err := profile.Run(context.Background(), profOpts)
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
		if err := writeOutput(*jsonOut, raw); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	}

	switch strings.ToLower(*format) {
	case "pprof", "pb.gz":
		raw, err := profile.FormatPprof(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
		if err := writeOutputBytes(*outPath, raw); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
		if res.ExitCode != 0 {
			return res.ExitCode
		}
		return 0
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = profile.FormatLLM(res)
	case "json":
		output, err = profile.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	case "html":
		output = profile.FormatHTML(res)
	case "speedscope":
		output, err = profile.FormatSpeedscope(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	case "firefox", "firefox-profiler":
		output, err = profile.FormatFirefoxProfiler(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf profile: unknown format %q\n", *format)
		return 2
	}

	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf profile: %v\n", err)
		return 2
	}

	if res.ExitCode != 0 {
		return res.ExitCode
	}
	return 0
}

func cmdCompare(args []string) int {
	if isDuel, _, rest := extractModeFlag(args, "duel", nil); isDuel {
		return runDuel("compare -duel", rest)
	}

	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	format := fs.String("format", "llm", "Output format: llm, json, html")
	_ = fs.Bool("duel", false, "Run a live head-to-head nix vs iets benchmark instead of diffing two JSON files")
	maxTimeReg := fs.Float64("max-time-regression", 0, "Fail (exit 1) if wall time regresses more than this % (e.g. 10)")
	maxRSSReg := fs.Float64("max-rss-regression", 0, "Fail (exit 1) if peak RSS regresses more than this %")
	maxAllocReg := fs.Float64("max-alloc-regression", 0, "Fail (exit 1) if GC allocated bytes regress more than this %")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf compare [flags] <baseline.json> <candidate.json>\n       nixperf compare -duel [duel flags] [installable] [-- extra nix args...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if fs.NArg() != 2 {
		fmt.Fprintf(os.Stderr, "nixperf compare: requires exactly 2 JSON profile paths (baseline and candidate)\n")
		return 2
	}

	baseBytes, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf compare: load baseline: %v\n", err)
		return 2
	}
	candBytes, err := os.ReadFile(fs.Arg(1))
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf compare: load candidate: %v\n", err)
		return 2
	}

	baseIsBuild := isBuildProfileJSON(baseBytes)
	candIsBuild := isBuildProfileJSON(candBytes)
	if baseIsBuild != candIsBuild {
		fmt.Fprintf(os.Stderr, "nixperf compare: cannot compare a build profile JSON with an eval profile JSON\n")
		return 2
	}
	if baseIsBuild && candIsBuild {
		var baseBuild, candBuild buildprof.BuildProfile
		if err := json.Unmarshal(baseBytes, &baseBuild); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf compare: decode baseline build profile: %v\n", err)
			return 2
		}
		if err := json.Unmarshal(candBytes, &candBuild); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf compare: decode candidate build profile: %v\n", err)
			return 2
		}
		diff := buildprof.CompareBuilds(&baseBuild, &candBuild)
		var output string
		switch strings.ToLower(*format) {
		case "llm", "md", "markdown":
			output = buildprof.FormatDiffLLM(diff)
		case "json":
			output, err = buildprof.FormatDiffJSON(diff)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf compare: %v\n", err)
				return 2
			}
		default:
			fmt.Fprintf(os.Stderr, "nixperf compare: build profile comparison supports -format llm or json (got %q)\n", *format)
			return 2
		}
		if err := writeOutput("", output); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf compare: %v\n", err)
			return 2
		}
		if *maxTimeReg > 0 && diff.WallTimeDeltaPct > *maxTimeReg {
			return 1
		}
		return 0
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

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = compare.FormatLLM(res)
	case "json":
		output, err = compare.FormatJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf compare: %v\n", err)
			return 2
		}
	case "html":
		output = compare.FormatDiffHTML(base, cand, res)
	default:
		fmt.Fprintf(os.Stderr, "nixperf compare: unknown format %q\n", *format)
		return 2
	}
	if err := writeOutput("", output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf compare: %v\n", err)
		return 2
	}

	if res.GateFailed {
		return 1
	}
	return 0
}

func isBuildProfileJSON(data []byte) bool {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil || len(top) == 0 {
		return false
	}
	if _, ok := top["critical_path"]; ok {
		return true
	}
	if _, ok := top["critical_path_ms"]; ok {
		return true
	}
	if _, hasTotal := top["total_drvs"]; hasTotal {
		if _, hasDrvs := top["derivations"]; hasDrvs {
			return true
		}
		if _, hasLocal := top["local_build_count"]; hasLocal {
			return true
		}
	}
	return false
}

func cmdOptimize(args []string) int {
	if isAutotune, _, rest := extractModeFlag(args, "autotune", nil); isAutotune {
		return runAutotune("optimize -autotune", rest)
	}

	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("optimize", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate and optimize")
	file := fs.String("file", "", "Nix file to evaluate and optimize")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	format := fs.String("format", "llm", "Output format: llm, json, html")
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	saveBaseline := fs.String("save-baseline", "", "Save profile baseline JSON to this path for later `nixperf compare`")
	useSuperopt := fs.Bool("superopt", false, "Run profile-guided E-Graph superoptimization on hot files/lines")
	superoptTarget := fs.String("superopt-target", "", "E-Graph cost model target for -superopt: nix, iets, or both (defaults to evaluator)")
	_ = fs.Bool("autotune", false, "Run closed-loop parity-verified speculative autotuning (alias for 'nixperf autotune')")
	freq := fs.Int("freq", 99, "Flamegraph sampling frequency in Hz (0 = every call)")
	traceCalls := fs.Bool("trace-calls", false, "Enable --trace-function-calls")
	impure := fs.Bool("impure", false, "Pass --impure to nix eval")
	runs := fs.Int("runs", 1, "Number of measured runs")
	var lintPaths multiFlag
	fs.Var(&lintPaths, "lint-path", "Additional Nix file or directory to statically analyze and correlate (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf optimize [flags] [installable] [-- extra nix args...]\n       nixperf optimize -autotune [autotune flags] [-file <path.nix>]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
		return 2
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf optimize: provide -expr, -file, or an installable\n")
		return 2
	}

	normSuperoptTarget, err := validateTarget("superopt-target", *superoptTarget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
		return 2
	}

	rep, err := optimize.Run(context.Background(), optimize.Options{
		Profile: profile.Options{
			Expr:         *expr,
			File:         *file,
			Installable:  installable,
			ExtraNixArgs: extraNix,
			Evaluator:    evalKind,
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

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = optimize.FormatLLM(rep)
	case "json":
		output, err = optimize.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
			return 2
		}
	case "html":
		output = optimize.FormatHTML(rep)
	default:
		fmt.Fprintf(os.Stderr, "nixperf optimize: unknown format %q\n", *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf optimize: %v\n", err)
		return 2
	}
	return 0
}

func cmdScale(args []string) int {
	return runScale("scale", args)
}

func runScale(cmdName string, args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to evaluate")
	file := fs.String("file", "", "Nix file to evaluate")
	workersStr := fs.String("workers", "1,2,4", "Comma-separated iets worker counts to sweep (e.g. 1,2,4)")
	runs := fs.Int("runs", 3, "Number of measured runs per worker count")
	warmup := fs.Int("warmup", 0, "Number of unmeasured warmup runs per worker count")
	format := fs.String("format", "llm", "Output format: llm, json")
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	strict := fs.Bool("strict", true, "Pass --strict to iets eval")
	impure := fs.Bool("impure", false, "Pass --impure to iets eval")
	useCache := fs.Bool("use-eval-cache", false, "Allow iets eval cache (disabled by default)")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf %s [flags] [installable] [-- extra nix args...]\n\nFlags:\n", cmdName)
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	workers, err := parseSizeList(*workersStr, "worker count")
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf %s: provide -expr, -file, or an installable (e.g. .#attr)\n", cmdName)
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
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = profile.FormatScalingLLM(res)
	case "json":
		output, err = profile.FormatScalingJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf %s: unknown format %q\n", cmdName, *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}
	return 0
}

func cmdDuel(args []string) int {
	return runDuel("duel", args)
}

func runDuel(cmdName string, args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression to benchmark on both nix and iets")
	file := fs.String("file", "", "Nix file to benchmark on both nix and iets")
	runs := fs.Int("runs", 3, "Number of measured runs per evaluator")
	warmup := fs.Int("warmup", 0, "Number of unmeasured warmup runs per evaluator")
	format := fs.String("format", "llm", "Output format: llm, json")
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	strict := fs.Bool("strict", true, "Pass --strict to iets eval (nix eval is strict by default)")
	impure := fs.Bool("impure", false, "Pass --impure to both evaluators")
	useCache := fs.Bool("use-eval-cache", false, "Allow eval cache on both evaluators")
	freq := fs.Int("freq", 99, "Flamegraph sampling frequency in Hz for nix")
	topN := fs.Int("top", 15, "Number of hotspots to include")
	profileMode := fs.String("profile-mode", "eval", "iets flamegraph mode: eval or alloc")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")
	var nixArgsFlag multiFlag
	var ietsArgsFlag multiFlag
	fs.Var(&nixArgsFlag, "nix-args", "Extra flags passed only to nix (repeatable; space-separated tokens allowed)")
	fs.Var(&ietsArgsFlag, "iets-args", "Extra flags passed only to iets (repeatable; space-separated tokens allowed)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf %s [flags] [installable] [-- extra nix args...]\n\nFlags:\n", cmdName)
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf %s: provide -expr, -file, or an installable (e.g. .#attr)\n", cmdName)
		return 2
	}
	if *strict {
		extraNix = append([]string{"--strict"}, extraNix...)
	}

	res, err := compare.RunDuel(context.Background(), compare.DuelOptions{
		Expr:          *expr,
		File:          *file,
		Installable:   installable,
		ExtraNixArgs:  extraNix,
		NixExtraArgs:  expandExtraArgs(nixArgsFlag),
		IetsExtraArgs: expandExtraArgs(ietsArgsFlag),
		UseEvalCache:  *useCache,
		Impure:        *impure,
		Runs:          *runs,
		Warmup:        *warmup,
		Freq:          *freq,
		TopN:          *topN,
		ProfileMode:   *profileMode,
		Timeout:       time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = compare.FormatDuelLLM(res)
	case "json":
		output, err = compare.FormatDuelJSON(res)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf %s: unknown format %q\n", cmdName, *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}
	if res.EvalFailed {
		return 1
	}
	return 0
}

func cmdAutotune(args []string) int {
	return runAutotune("autotune", args)
}

func runAutotune(cmdName string, args []string) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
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
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	timeoutSec := fs.Int("timeout", 0, "Per-evaluation timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf %s [flags] [-file <path.nix>]\n\nFlags:\n", cmdName)
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	targetFile := *file
	if targetFile == "" && fs.NArg() > 0 {
		targetFile = fs.Arg(0)
	}
	if targetFile == "" {
		fmt.Fprintf(os.Stderr, "nixperf %s: -file <path.nix> is required\n", cmdName)
		return 2
	}

	normTarget, err := validateTarget("target", *target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	rep, err := autotune.Run(context.Background(), autotune.Options{
		TargetFile:    targetFile,
		EvalExpr:      *evalExpr,
		EvalFile:      *evalFile,
		EvalAttr:      *evalAttr,
		Evaluator:     evalKind,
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
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = autotune.FormatLLM(rep)
	case "json":
		output, err = autotune.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf %s: unknown format %q\n", cmdName, *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}
	return 0
}
