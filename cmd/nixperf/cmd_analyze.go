package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/absint"
	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/complexity"
	"github.com/ryantm/nixperf/internal/graph"
)

func cmdComplexity(args []string) int {
	if isBisect, _, rest := extractModeFlag(args, "bisect", nil); isBisect {
		return runBisect("complexity -bisect", rest)
	}
	return runComplexity("complexity", false, args)
}

func cmdCost(args []string) int {
	return runComplexity("cost", true, args)
}

func runComplexity(cmdName string, defaultStatic bool, args []string) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix function of N to sweep (or expression to analyze with -static)")
	file := fs.String("file", "", "Nix file evaluating to a function of N (or library file with -hunt / -static)")
	attr := fs.String("attr", "", "Optional attribute inside -file")
	staticMode := fs.Bool("static", defaultStatic, "Run fast static symbolic cost & strictness abstract interpretation (no evaluator required)")
	hunt := fs.Bool("hunt", false, "Autonomous library complexity hunt over exported functions in -file")
	_ = fs.Bool("bisect", false, "Run deterministic O(log C) git performance bisect (alias for 'nixperf bisect')")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	sizesStr := fs.String("sizes", "20,40,80,160", "Comma-separated input sizes N to sweep (at least 3)")
	strict := fs.Bool("strict", true, "Pass --strict to nix-instantiate")
	impure := fs.Bool("impure", false, "Pass --impure to nix eval")
	topN := fs.Int("top", 15, "Maximum number of superlinear functions to display")
	format := fs.String("format", "llm", "Output format: llm, json")
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	failSuper := fs.Bool("fail-superlinear", false, "Exit 1 if any superlinear (O(N^2)+ / exponential) scaling is detected")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude when using -static (repeatable)")

	fs.Usage = func() {
		if cmdName == "cost" {
			fmt.Fprintf(os.Stderr, "Usage: nixperf cost [flags] [paths...]\n\nStatic symbolic cost & strictness abstract interpreter (alias for 'nixperf complexity -static').\n\nFlags:\n")
		} else {
			fmt.Fprintf(os.Stderr, "Usage: nixperf complexity [flags] [installable]\n       nixperf complexity -static [flags] [paths...]\n       nixperf complexity -bisect [bisect flags] [installable]\n\nFlags:\n")
		}
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}

	if *staticMode {
		var rep *absint.Report
		if *expr != "" {
			start := time.Now()
			fr, err := absint.AnalyzeExpr(*expr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
				return 2
			}
			rep = &absint.Report{
				FilesScanned: 1,
				BytesScanned: int64(len(*expr)),
				ParseErrors:  fr.ParseErrors,
				Duration:     time.Since(start),
				Files:        []absint.FileCostReport{*fr},
				Findings:     fr.Findings,
			}
		} else {
			var paths []string
			if *file != "" {
				paths = append(paths, *file)
			}
			paths = append(paths, fs.Args()...)
			if len(paths) == 0 {
				paths = []string{"."}
			}
			var err error
			rep, err = absint.AnalyzePaths(paths, excludes)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
				return 2
			}
		}

		var output string
		var err error
		switch strings.ToLower(*format) {
		case "llm", "md", "markdown":
			output = absint.FormatLLM(rep)
		case "json":
			output, err = absint.FormatJSON(rep)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
				return 2
			}
		default:
			fmt.Fprintf(os.Stderr, "nixperf %s: unknown format %q (expected llm or json)\n", cmdName, *format)
			return 2
		}
		if err := writeOutput(*outPath, output); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
			return 2
		}
		if *failSuper {
			for _, f := range rep.Findings {
				if f.Kind != absint.KindThunkTower {
					return 1
				}
			}
		}
		return 0
	}

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
		return 2
	}

	sizes, err := parseSizeList(*sizesStr, "size")
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
		return 2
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
			Evaluator: evalKind,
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
		var output string
		switch strings.ToLower(*format) {
		case "llm", "md", "markdown":
			output = complexity.FormatHuntLLM(hrep)
		case "json":
			output, err = complexity.FormatHuntJSON(hrep)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf complexity -hunt: %v\n", err)
				return 2
			}
		default:
			fmt.Fprintf(os.Stderr, "nixperf complexity: unknown format %q\n", *format)
			return 2
		}
		if err := writeOutput(*outPath, output); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf complexity -hunt: %v\n", err)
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
		Evaluator:   evalKind,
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

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = complexity.FormatLLM(rep)
	case "json":
		output, err = complexity.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf complexity: unknown format %q\n", *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf complexity: %v\n", err)
		return 2
	}
	if *failSuper && rep.HasSuperlinear {
		return 1
	}
	return 0
}

func cmdBisect(args []string) int {
	return runBisect("bisect", args)
}

func runBisect(cmdName string, args []string) int {
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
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
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf %s [flags] [installable]\n\nFlags:\n", cmdName)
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

	installable := ""
	if fs.NArg() > 0 {
		installable = fs.Arg(0)
	}
	if *goodRef == "" {
		fmt.Fprintf(os.Stderr, "nixperf %s: -good ref is required\n", cmdName)
		return 2
	}
	if *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf %s: provide -expr, -file, or an installable\n", cmdName)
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
		Evaluator:    evalKind,
		Metric:       *metric,
		ThresholdPct: *threshold,
		Strict:       *strict,
		Impure:       *impure,
		FirstParent:  *firstParent,
		Timeout:      time.Duration(*timeoutSec) * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf %s: %v\n", cmdName, err)
		return 2
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = complexity.FormatBisectLLM(rep)
	case "json":
		output, err = complexity.FormatBisectJSON(rep)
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

func cmdGraph(args []string) int {
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	format := fs.String("format", "llm", "Output format: llm, json, mermaid")
	maxNodes := fs.Int("max-nodes", 60, "Maximum nodes to render in mermaid output")
	workers := fs.Int("workers", 0, "Number of parallel worker goroutines (0 = GOMAXPROCS)")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf graph [flags] [path]\n\nWhole-program static Nix dependency graph. For advisory flake.lock .follows impact simulation, see 'nixperf refactor'.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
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

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = graph.FormatLLM(rep)
	case "json":
		output, err = graph.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf graph: %v\n", err)
			return 2
		}
	case "mermaid", "mmd":
		output = graph.FormatMermaid(rep, *maxNodes)
	default:
		fmt.Fprintf(os.Stderr, "nixperf graph: unknown format %q\n", *format)
		return 2
	}
	if err := writeOutput("", output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf graph: %v\n", err)
		return 2
	}
	return 0
}

func cmdClosure(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("closure", flag.ContinueOnError)
	expr := fs.String("expr", "", "Nix expression evaluating to a derivation")
	file := fs.String("file", "", "Nix file evaluating to a derivation")
	attr := fs.String("attr", "", "Optional attribute path inside -file")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend: nix or iets")
	var drvs multiFlag
	fs.Var(&drvs, "drv", "Pre-existing .drv path to inspect directly (repeatable, skips eval)")
	dumpDir := fs.String("dump-dir", "", "Pre-existing directory of dumped .drv files (skips eval)")
	blastRadius := fs.String("blast-radius", "", "Comma-separated inputSrc patterns to simulate rebuild blast radius")
	bloatKB := fs.Int("bloat-kb", 32, "Oversized drv.env threshold in KiB")
	audit := fs.Bool("audit", false, "Run static .drv build-plan audit (BLD001-BLD014) alongside closure analysis")
	topN := fs.Int("top", 15, "Maximum number of top items per ranked table")
	maxNodes := fs.Int("max-nodes", 40, "Maximum derivation nodes to render in mermaid output")
	impure := fs.Bool("impure", false, "Pass --impure to evaluator")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")
	format := fs.String("format", "llm", "Output format: llm, json, mermaid, html")
	outPath := fs.String("out", "", "Write report to file instead of stdout")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf closure [flags] [installable] [-- extra nix args...]\n\nInspect derivation (.drv) closures for env bloat, duplicate content, critical-path depth, and rebuild blast radius.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf closure: %v\n", err)
		return 2
	}
	if *bloatKB < 0 {
		fmt.Fprintf(os.Stderr, "nixperf closure: -bloat-kb must be non-negative (got %d)\n", *bloatKB)
		return 2
	}
	if *topN <= 0 {
		fmt.Fprintf(os.Stderr, "nixperf closure: -top must be positive (got %d)\n", *topN)
		return 2
	}
	if *maxNodes <= 0 {
		fmt.Fprintf(os.Stderr, "nixperf closure: -max-nodes must be positive (got %d)\n", *maxNodes)
		return 2
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	if *expr == "" && *file == "" && installable == "" && len(drvs) == 0 && *dumpDir == "" {
		fmt.Fprintf(os.Stderr, "nixperf closure: provide -expr, -file, -drv, -dump-dir, or an installable (e.g. .#default)\n")
		return 2
	}

	var changedSources []string
	if strings.TrimSpace(*blastRadius) != "" {
		for _, tok := range strings.Split(*blastRadius, ",") {
			tok = strings.TrimSpace(tok)
			if tok != "" {
				changedSources = append(changedSources, tok)
			}
		}
	}

	ctx := context.Background()
	var cancel context.CancelFunc
	if *timeoutSec > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*timeoutSec)*time.Second)
		defer cancel()
	}

	rep, err := closure.Inspect(ctx, closure.Options{
		Evaluator:         evalKind,
		Expr:              *expr,
		File:              *file,
		Attr:              *attr,
		Installable:       installable,
		DrvPaths:          drvs,
		DumpDir:           *dumpDir,
		ExtraNixArgs:      extraNix,
		Impure:            *impure,
		OversizedEnvBytes: *bloatKB * 1024,
		TopN:              *topN,
		ChangedSources:    changedSources,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf closure: %v\n", err)
		return 2
	}
	if len(changedSources) > 0 && rep.Simulation == nil && rep.Graph != nil {
		rep.Simulation = closure.SimulateBlastRadius(rep.Graph, changedSources)
	}

	var auditRep *closure.PlanAuditReport
	if *audit && rep.Graph != nil {
		auditRep = closure.AuditPlan(rep.Graph, closure.PlanAuditOptions{
			TopN:         *topN,
			InspectStore: true,
			IncludeInfo:  true,
		})
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = closure.FormatLLM(rep)
		if auditRep != nil {
			output += "\n" + closure.FormatPlanAuditLLM(auditRep)
		}
	case "json":
		if auditRep != nil {
			combined := struct {
				*closure.Report
				PlanAudit *closure.PlanAuditReport `json:"plan_audit,omitempty"`
			}{
				Report:    rep,
				PlanAudit: auditRep,
			}
			raw, mErr := json.MarshalIndent(combined, "", "  ")
			if mErr != nil {
				fmt.Fprintf(os.Stderr, "nixperf closure: %v\n", mErr)
				return 2
			}
			output = string(raw) + "\n"
		} else {
			output, err = closure.FormatJSON(rep)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf closure: %v\n", err)
				return 2
			}
		}
	case "mermaid", "mmd":
		output = closure.FormatMermaid(rep, *maxNodes)
	case "html":
		output = closure.FormatHTML(rep)
	default:
		fmt.Fprintf(os.Stderr, "nixperf closure: unknown format %q (expected llm, json, mermaid, or html)\n", *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf closure: %v\n", err)
		return 2
	}
	return 0
}
