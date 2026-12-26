package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/buildfix"
	"github.com/ryantm/nixperf/internal/buildprof"
	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/report"
)

type buildPlanOutput struct {
	Audit         *closure.PlanAuditReport `json:"audit"`
	Trace         *buildfix.TraceReport    `json:"trace,omitempty"`
	FixPlan       *buildfix.FixPlan        `json:"fix_plan,omitempty"`
	FixResult     *buildfix.FixResult      `json:"fix_result,omitempty"`
	VerifyResults []*buildfix.VerifyResult `json:"verify_results,omitempty"`
}

type buildProfileWithPlanOutput struct {
	*buildprof.BuildProfile
	PlanAudit     *closure.PlanAuditReport `json:"plan_audit,omitempty"`
	Trace         *buildfix.TraceReport    `json:"trace,omitempty"`
	FixPlan       *buildfix.FixPlan        `json:"fix_plan,omitempty"`
	FixResult     *buildfix.FixResult      `json:"fix_result,omitempty"`
	VerifyResults []*buildfix.VerifyResult `json:"verify_results,omitempty"`
}

func cmdBuild(args []string) int {
	flagArgs, extraNix := splitPassthroughArgs(args)
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	file := fs.String("file", "", "Nix file evaluating to a derivation")
	attr := fs.String("attr", "", "Optional attribute path inside -file")
	expr := fs.String("expr", "", "Nix expression evaluating to a derivation")
	fromLog := fs.String("from-log", "", "Analyze a previously captured nix build --log-format internal-json log file offline")
	planOnly := fs.Bool("plan-only", false, "Zero-build .drv build-plan audit (BLD001-BLD014) + source trace-back without building")
	evaluator := fs.String("evaluator", "nix", "Nix evaluator backend for -plan-only: nix or iets")
	live := fs.Bool("live", false, "Show live non-blocking ANSI build progress on stderr during live nix build")
	workspace := fs.String("workspace", ".", "Local workspace root for 3-channel source trace-back and safe auto-fixing")
	probe := fs.Bool("probe", true, "Run Channel 1 Nix eval position probe (meta.position / unsafeGetAttrPos) during source trace-back")
	fix := fs.Bool("fix", false, "Apply capture-safe source-traced build-plan auto-fixes to local user/overlay .nix files")
	fixDryRun := fs.Bool("fix-dry-run", false, "Preview source-traced build-plan auto-fix unified diffs without modifying files")
	verify := fs.Bool("verify", false, "Verify rewritten files with nixparse and nix-instantiate --parse")
	maxJobs := fs.Int("max-jobs", 0, "Pass --max-jobs to nix build (0 = Nix default)")
	cores := fs.Int("cores", 0, "Pass --cores to nix build (0 = Nix default)")
	impure := fs.Bool("impure", false, "Pass --impure to Nix")
	timeoutSec := fs.Int("timeout", 0, "Timeout in seconds (0 = none)")
	topN := fs.Int("top", 30, "Maximum number of findings to include in build-plan audit")
	format := fs.String("format", "llm", "Output format: llm, json, html, trace")
	outPath := fs.String("out", "", "Write report to file instead of stdout")

	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, `Usage: nixperf build [flags] [installable] [-- extra nix args...]
       nixperf build -plan-only [-fix-dry-run|-fix] [flags] [installable]
       nixperf build -from-log <build.log> [-format llm|json|html|trace]

Profile Nix build execution (weighted critical path, stdenv phases, parallelism, BRT001-BRT008)
or run zero-build .drv build-plan audits (BLD001-BLD014) with 3-channel source-traced auto-fixing.

Flags:
`)
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, flagArgs); !ok {
		return code
	}

	evalKind, err := validateEvaluator(*evaluator)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf build: %v\n", err)
		return 2
	}
	if *topN <= 0 {
		fmt.Fprintf(os.Stderr, "nixperf build: -top must be positive (got %d)\n", *topN)
		return 2
	}
	if *maxJobs < 0 {
		fmt.Fprintf(os.Stderr, "nixperf build: -max-jobs must be non-negative (got %d)\n", *maxJobs)
		return 2
	}
	if *cores < 0 {
		fmt.Fprintf(os.Stderr, "nixperf build: -cores must be non-negative (got %d)\n", *cores)
		return 2
	}
	if *timeoutSec < 0 {
		fmt.Fprintf(os.Stderr, "nixperf build: -timeout must be non-negative (got %d)\n", *timeoutSec)
		return 2
	}

	installable, extraNix := extractInstallable(fs.Args(), extraNix)
	timeout := time.Duration(*timeoutSec) * time.Second
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	workDir := ""
	if strings.TrimSpace(*workspace) != "" && *workspace != "." {
		workDir = *workspace
	}

	lowerFmt := strings.ToLower(strings.TrimSpace(*format))

	if *planOnly {
		if *expr == "" && *file == "" && installable == "" {
			fmt.Fprintf(os.Stderr, "nixperf build -plan-only: provide -expr, -file, or an installable (e.g. .#default)\n")
			return 2
		}
		if lowerFmt != "llm" && lowerFmt != "md" && lowerFmt != "markdown" && lowerFmt != "json" {
			fmt.Fprintf(os.Stderr, "nixperf build -plan-only: unsupported format %q (expected llm or json)\n", *format)
			return 2
		}

		closureRep, err := closure.Inspect(ctx, closure.Options{
			Evaluator:    evalKind,
			Expr:         *expr,
			File:         *file,
			Attr:         *attr,
			Installable:  installable,
			ExtraNixArgs: extraNix,
			WorkDir:      workDir,
			Impure:       *impure,
			TopN:         *topN,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf build -plan-only: %v\n", err)
			return 2
		}

		var probeOpts *buildfix.ProbeOptions
		if *probe {
			probeOpts = &buildfix.ProbeOptions{
				Installable:  installable,
				File:         *file,
				Attr:         *attr,
				Expr:         *expr,
				WorkDir:      workDir,
				ExtraNixArgs: extraNix,
				Impure:       *impure,
				Timeout:      timeout,
			}
		}

		planOut, verifyOK, err := runBuildPlanPipeline(ctx, closureRep.Graph, *workspace, probeOpts, *topN, *fix, *fixDryRun, *verify)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf build -plan-only: %v\n", err)
			return 2
		}

		var output string
		switch lowerFmt {
		case "llm", "md", "markdown":
			output = formatBuildPlanLLM(planOut)
		case "json":
			output, err = report.MarshalJSON(planOut)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf build -plan-only: %v\n", err)
				return 2
			}
		}
		if err := writeOutput(*outPath, output); err != nil {
			fmt.Fprintf(os.Stderr, "nixperf build -plan-only: %v\n", err)
			return 2
		}
		if !verifyOK {
			return 1
		}
		return 0
	}

	if *fromLog == "" && *expr == "" && *file == "" && installable == "" {
		fmt.Fprintf(os.Stderr, "nixperf build: provide -from-log, -expr, -file, or an installable (e.g. .#default)\n")
		return 2
	}

	switch lowerFmt {
	case "llm", "md", "markdown", "json", "html", "trace", "chrome-trace":
	default:
		fmt.Fprintf(os.Stderr, "nixperf build: unknown format %q (expected llm, json, html, or trace)\n", *format)
		return 2
	}

	profOpts := buildprof.Options{
		Installable: installable,
		File:        *file,
		Attr:        *attr,
		Expr:        *expr,
		ExtraArgs:   extraNix,
		FromLog:     *fromLog,
		WorkDir:     workDir,
		MaxJobs:     *maxJobs,
		Cores:       *cores,
		Impure:      *impure,
		Timeout:     timeout,
	}
	if *live && *fromLog == "" {
		profOpts.LiveWriter = os.Stderr
	}

	prof, err := buildprof.Run(ctx, profOpts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixperf build: %v\n", err)
		return 2
	}

	var planOut *buildPlanOutput
	verifyOK := true
	if *fix || *fixDryRun {
		if drvGraph := loadDrvGraphFromBuildProfile(prof); drvGraph != nil && len(drvGraph.Nodes) > 0 {
			var probeOpts *buildfix.ProbeOptions
			if *probe && *fromLog == "" && (*expr != "" || *file != "" || installable != "") {
				probeOpts = &buildfix.ProbeOptions{
					Installable:  installable,
					File:         *file,
					Attr:         *attr,
					Expr:         *expr,
					WorkDir:      workDir,
					ExtraNixArgs: extraNix,
					Impure:       *impure,
					Timeout:      timeout,
				}
			}
			planOut, verifyOK, err = runBuildPlanPipeline(ctx, drvGraph, *workspace, probeOpts, *topN, *fix, *fixDryRun, *verify)
			if err != nil {
				fmt.Fprintf(os.Stderr, "nixperf build: plan/fix pipeline: %v\n", err)
				return 2
			}
		}
	}

	var output string
	switch lowerFmt {
	case "llm", "md", "markdown":
		output = buildprof.FormatLLM(prof)
		if planOut != nil {
			output += "\n" + formatBuildPlanLLM(planOut)
		}
	case "json":
		if planOut != nil {
			output, err = report.MarshalJSON(buildProfileWithPlanOutput{
				BuildProfile:  prof,
				PlanAudit:     planOut.Audit,
				Trace:         planOut.Trace,
				FixPlan:       planOut.FixPlan,
				FixResult:     planOut.FixResult,
				VerifyResults: planOut.VerifyResults,
			})
		} else {
			output, err = buildprof.FormatJSON(prof)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf build: %v\n", err)
			return 2
		}
	case "html":
		output = buildprof.FormatHTML(prof)
	case "trace", "chrome-trace":
		output, err = buildprof.FormatChromeTrace(prof)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nixperf build: %v\n", err)
			return 2
		}
	}

	if err := writeOutput(*outPath, output); err != nil {
		fmt.Fprintf(os.Stderr, "nixperf build: %v\n", err)
		return 2
	}
	if !verifyOK {
		return 1
	}
	if prof.ExitCode != 0 {
		return prof.ExitCode
	}
	return 0
}

func runBuildPlanPipeline(
	ctx context.Context,
	g *closure.DrvGraph,
	workspace string,
	probeOpts *buildfix.ProbeOptions,
	topN int,
	fix bool,
	fixDryRun bool,
	verify bool,
) (*buildPlanOutput, bool, error) {
	// Audit ALL findings first (NoTruncate) and only apply topN after 3-channel trace-back,
	// so the user's own root/overlay derivations are never crowded out by high-fan-in
	// upstream nixpkgs bootstrap drvs (e.g. gnu-config) sorted ahead of them by impact.
	auditRep := closure.AuditPlan(g, closure.PlanAuditOptions{
		TopN:         topN,
		InspectStore: true,
		IncludeInfo:  true,
		NoTruncate:   true,
	})

	traceRep, err := buildfix.TraceFindings(ctx, buildfix.TraceOptions{
		WorkspaceRoot: workspace,
		Probe:         probeOpts,
	}, g, auditRep.Findings)
	if err != nil {
		return nil, true, err
	}
	auditRep.Findings = buildfix.PrioritizeTraced(traceRep, topN)

	out := &buildPlanOutput{
		Audit: auditRep,
		Trace: traceRep,
	}

	verifyOK := true
	if fix || fixDryRun {
		plan, err := buildfix.PlanFixes(traceRep.Traced)
		if err != nil {
			return nil, true, err
		}
		out.FixPlan = plan

		if verify && plan != nil && len(plan.Patches) > 0 {
			for _, p := range plan.Patches {
				vr, err := buildfix.VerifyFileRewrite(ctx, p.File, p.BeforeBytes, p.AfterBytes)
				if err != nil {
					return nil, false, err
				}
				out.VerifyResults = append(out.VerifyResults, vr)
				if !vr.Passed {
					verifyOK = false
				}
			}
		}

		apply := fix && !fixDryRun && verifyOK
		fixRes, err := buildfix.ApplyFixes(plan, apply)
		if err != nil {
			return nil, verifyOK, err
		}
		out.FixResult = fixRes
	}

	return out, verifyOK, nil
}

func loadDrvGraphFromBuildProfile(prof *buildprof.BuildProfile) *closure.DrvGraph {
	if prof == nil || len(prof.Derivations) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(prof.Derivations))
	var existing []string
	for _, d := range prof.Derivations {
		p := closure.StripDrvOutputSuffix(d.DrvPath)
		if p == "" || !strings.HasSuffix(p, ".drv") || seen[p] {
			continue
		}
		seen[p] = true
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			existing = append(existing, p)
		}
	}
	if len(existing) == 0 {
		return nil
	}
	sort.Strings(existing)
	g, err := closure.LoadClosure(existing)
	if err != nil || g == nil || len(g.Nodes) == 0 {
		return nil
	}
	return g
}

func formatBuildPlanLLM(out *buildPlanOutput) string {
	if out == nil {
		return "# Nix Build-Plan Audit Report\n\nNo build-plan data.\n"
	}
	var b strings.Builder
	b.WriteString(closure.FormatPlanAuditLLM(out.Audit))
	if out.Trace != nil {
		b.WriteByte('\n')
		b.WriteString(buildfix.FormatTraceLLM(out.Trace))
	}
	if out.FixPlan != nil {
		b.WriteByte('\n')
		b.WriteString(buildfix.FormatLLM(out.FixPlan))
	}
	if out.FixResult != nil && out.FixResult.Applied {
		b.WriteByte('\n')
		b.WriteString(buildfix.FormatResultLLM(out.FixResult))
	}
	if len(out.VerifyResults) > 0 {
		b.WriteString("\n## Rewrite Verification\n\n")
		for _, vr := range out.VerifyResults {
			status := "PASS"
			if !vr.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(&b, "- `%s`: **%s** (ast_parse=%v", vr.File, status, vr.ASTParseOK)
			if vr.NixParseChecked {
				fmt.Fprintf(&b, ", nix_parse=%v", vr.NixParseOK)
			}
			b.WriteString(")\n")
			for _, e := range vr.Errors {
				fmt.Fprintf(&b, "  - Error: %s\n", e)
			}
		}
	}
	return b.String()
}
