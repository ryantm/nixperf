package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ryantm/nixperf/internal/config"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/refactor"
	"github.com/ryantm/nixperf/internal/superopt"
)

func cmdLint(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cmdLintWithContext(ctx, args)
}

func cmdLintWithContext(ctx context.Context, args []string) int {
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
	useCache := fs.Bool("cache", false, "Enable incremental content-addressed .gob lint cache")
	cacheDir := fs.String("cache-dir", "", "Directory for incremental lint cache (default: $XDG_CACHE_HOME/nixperf/lint-v1)")
	watch := fs.Bool("watch", false, "Continuously watch paths for .nix changes and re-lint incrementally")
	watchInterval := fs.Duration("watch-interval", 500*time.Millisecond, "Polling interval for -watch mode")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf lint [flags] [paths...]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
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

	if *watch && *useStdin {
		fmt.Fprintf(os.Stderr, "nixperf lint: -watch cannot be combined with -stdin\n")
		return 2
	}
	if *watch && *watchInterval <= 0 {
		fmt.Fprintf(os.Stderr, "nixperf lint: -watch-interval must be positive (got %v)\n", *watchInterval)
		return 2
	}
	effectiveCache := *useCache || (!setFlags["cache"] && *cacheDir != "")

	postProcess := func(res *lint.RunResult) error {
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
				return err
			}
			res.Diagnostics = filtered
		}
		if prof != nil {
			res.Diagnostics = lint.ApplyProfileHeat(res.Diagnostics, prof, *suppressColdInfo)
		}
		return nil
	}

	if *watch {
		watchRunOpts := lint.RunOptions{
			Lint:      lintOpts,
			Excludes:  effectiveExcludes,
			Workers:   *workers,
			Fix:       *fix,
			FixUnsafe: *fixUnsafe,
			FixDryRun: *fixDryRun,
			ShowDiff:  *showDiff,
			UseCache:  true,
			CacheDir:  *cacheDir,
		}
		var cbErr error
		err := lint.WatchPaths(ctx, paths, watchRunOpts, *watchInterval, func(changed []string, res *lint.RunResult) {
			if err := postProcess(res); err != nil {
				fmt.Fprintf(os.Stderr, "nixperf lint -watch: %v\n", err)
				cbErr = err
				return
			}
			fmt.Fprintf(os.Stderr, "[nixperf watch] %s — %d changed file(s), %d/%d cache hit(s)\n",
				time.Now().Format("15:04:05"), len(changed), res.CacheHits, res.FilesScanned)
			out, err := formatLintOutput(res, *format, effectiveColor, true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf lint -watch: %v\n", err)
				cbErr = err
				return
			}
			if err := writeOutput("", out); err != nil {
				fmt.Fprintf(os.Stderr, "nixperf lint -watch: %v\n", err)
				cbErr = err
			}
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint -watch: %v\n", err)
			return 2
		}
		if cbErr != nil {
			return 2
		}
		return 0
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
			UseCache:  effectiveCache,
			CacheDir:  *cacheDir,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
			return 2
		}
	}

	if err := postProcess(res); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
		return 2
	}

	output, err := formatLintOutput(res, *format, effectiveColor, effectiveCache && !*useStdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
		return 2
	}
	if err := writeOutput("", output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf lint: %v\n", err)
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

func formatLintOutput(res *lint.RunResult, format, effectiveColor string, showCache bool) (string, error) {
	var output string
	var err error
	lowerFmt := strings.ToLower(format)
	switch lowerFmt {
	case "text":
		output = lint.FormatText(res)
	case "rich":
		isTTY := false
		if fi, statErr := os.Stdout.Stat(); statErr == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			isTTY = true
		}
		output = lint.FormatRich(res, lint.ShouldUseColor(effectiveColor, isTTY))
	case "llm", "md", "markdown":
		output = lint.FormatLLM(res)
	case "json":
		output, err = lint.FormatJSON(res)
		if err != nil {
			return "", err
		}
	case "sarif":
		output, err = lint.FormatSARIF(res)
		if err != nil {
			return "", err
		}
	case "github", "gha":
		output = lint.FormatGitHub(res)
	default:
		return "", fmt.Errorf("unknown format %q", format)
	}

	if showCache {
		pct := 0.0
		if res.FilesScanned > 0 {
			pct = float64(res.CacheHits) * 100.0 / float64(res.FilesScanned)
		}
		switch lowerFmt {
		case "text", "rich":
			output += fmt.Sprintf("Cache: %d/%d file(s) hit (%.0f%%)\n", res.CacheHits, res.FilesScanned, pct)
		case "llm", "md", "markdown":
			cacheLine := fmt.Sprintf("- **Cache**: %d/%d file(s) hit (%.0f%%)\n", res.CacheHits, res.FilesScanned, pct)
			if idx := strings.Index(output, "\n- **Findings**:"); idx >= 0 {
				output = output[:idx+1] + cacheLine + output[idx+1:]
			} else {
				output += "\n" + cacheLine
			}
		default:
			// Keep JSON / SARIF / GitHub stdout strictly machine-readable.
			fmt.Fprintf(os.Stderr, "[nixperf lint] cache: %d/%d file(s) hit (%.0f%%)\n", res.CacheHits, res.FilesScanned, pct)
		}
	}
	return output, nil
}

func cmdRules(args []string) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	format := fs.String("format", "text", "Output format: text, llm, json")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf rules [flags] [rule-id-or-name]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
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
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}

	normTarget, err := validateTarget("target", *target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf superopt: %v\n", err)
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

	var output string
	switch strings.ToLower(*format) {
	case "text":
		output = superopt.FormatText(rep, *explain)
	case "llm", "md", "markdown":
		output = superopt.FormatLLM(rep, *explain)
	case "json":
		output, err = superopt.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf superopt: %v\n", err)
			return 2
		}
	default:
		fmt.Fprintf(os.Stderr, "nixperf superopt: unknown format %q\n", *format)
		return 2
	}
	if err := writeOutput("", output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf superopt: %v\n", err)
		return 2
	}
	return 0
}

func cmdRefactor(args []string) int {
	fs := flag.NewFlagSet("refactor", flag.ContinueOnError)
	apply := fs.Bool("apply", false, "Apply structural hoisting/consolidation refactors to .nix files in place (NEVER modifies flake.nix for PERF078)")
	flakeAudit := fs.Bool("flake-audit", true, "Run strictly advisory flake.lock .follows impact simulation when flake.lock is present")
	format := fs.String("format", "llm", "Output format: llm, json, text")
	outPath := fs.String("out", "", "Write report to file instead of stdout")
	var excludes multiFlag
	fs.Var(&excludes, "exclude", "Directory or glob pattern to exclude (repeatable)")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: nixperf refactor [flags] [paths...]\n\nWhole-file structural hoisting (PERF112/PERF228/PERF229) and strictly advisory flake.lock .follows impact simulation (PERF078).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}

	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"."}
	}

	rep, err := refactor.Run(refactor.Options{
		Paths:             paths,
		Excludes:          excludes,
		Apply:             *apply,
		DryRun:            !*apply,
		IncludeFlakeAudit: *flakeAudit,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf refactor: %v\n", err)
		return 2
	}

	var output string
	switch strings.ToLower(*format) {
	case "llm", "md", "markdown":
		output = refactor.FormatLLM(rep)
	case "json":
		output, err = refactor.FormatJSON(rep)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf refactor: %v\n", err)
			return 2
		}
	case "text":
		output = refactor.FormatText(rep)
	default:
		fmt.Fprintf(os.Stderr, "nixperf refactor: unknown format %q (expected llm, json, or text)\n", *format)
		return 2
	}
	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf refactor: %v\n", err)
		return 2
	}
	return 0
}
