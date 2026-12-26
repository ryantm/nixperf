package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/absint"
	"github.com/ryantm/nixperf/internal/buildfix"
	"github.com/ryantm/nixperf/internal/buildprof"
	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/compare"
	"github.com/ryantm/nixperf/internal/complexity"
	"github.com/ryantm/nixperf/internal/graph"
	"github.com/ryantm/nixperf/internal/lint"
	"github.com/ryantm/nixperf/internal/nixparse"
	"github.com/ryantm/nixperf/internal/profile"
	"github.com/ryantm/nixperf/internal/refactor"
	"github.com/ryantm/nixperf/internal/report"
	"github.com/ryantm/nixperf/internal/superopt"
)

func (s *Server) registerDefaultTools() {
	s.registerTool(ToolDefinition{
		Name:        "lint_code",
		Description: "Run nixperf's static pathological-pattern linter on an inline Nix expression or filesystem paths, with optional deterministic auto-fix diff preview and rule filtering.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Inline Nix expression to lint.",
				},
				"paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Nix file or directory paths to scan.",
				},
				"fix_dry_run": map[string]any{
					"type":        "boolean",
					"description": "Preview deterministic safe fixes as unified diffs without modifying files.",
				},
				"enable": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Rule IDs or slugs to enable exclusively (e.g. [\"PERF001\"]).",
				},
				"disable": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Rule IDs or slugs to disable.",
				},
				"min_severity": map[string]any{
					"type":        "string",
					"enum":        []string{"info", "warning", "error"},
					"description": "Minimum severity to report (default: info).",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm (Markdown) or json (default: llm).",
				},
			},
		},
	}, handleLintCode)

	s.registerTool(ToolDefinition{
		Name:        "superopt_expr",
		Description: "Run nixperf's E-Graph equality-saturation superoptimizer on an inline Nix expression or file paths using calibrated nix/iets cost models, with optional live verification and algebraic derivation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Single Nix expression to superoptimize.",
				},
				"paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "File or directory paths to scan for superoptimizations.",
				},
				"target": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets", "both"},
					"description": "Evaluator cost model target: nix, iets, or both (default: nix).",
				},
				"verify": map[string]any{
					"type":        "boolean",
					"description": "Run live evaluator semantic equivalence check and allocation benchmark (with expr).",
				},
				"prelude": map[string]any{
					"type":        "string",
					"description": "Optional Nix prelude (e.g. `let xs = [1 2 3]; in`) used with verify.",
				},
				"explain": map[string]any{
					"type":        "boolean",
					"description": "Include algebraic E-Graph derivation chain (default: true).",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleSuperoptExpr)

	s.registerTool(ToolDefinition{
		Name:        "profile_eval",
		Description: "Profile a Nix evaluation (expr, file, or flake installable) on nix or iets, measuring wall/CPU time, peak RSS, GC/bump-arena allocations, flamegraph hotspots, dominators, and anomalies.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix expression to evaluate.",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file path to evaluate.",
				},
				"installable": map[string]any{
					"type":        "string",
					"description": "Flake installable to evaluate (e.g. .#attr).",
				},
				"evaluator": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets"},
					"description": "Nix evaluator backend: nix or iets (default: nix).",
				},
				"profile_mode": map[string]any{
					"type":        "string",
					"enum":        []string{"eval", "alloc"},
					"description": "iets flamegraph mode: eval (time) or alloc (arena bytes) (default: eval).",
				},
				"runs": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Number of measured evaluation runs (reports median; default: 1).",
				},
				"impure": map[string]any{
					"type":        "boolean",
					"description": "Pass --impure to the evaluator.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleProfileEval)

	s.registerTool(ToolDefinition{
		Name:        "complexity_sweep",
		Description: "Empirically sweep a size-parameterized Nix function (`n: ...`) across input sizes to detect O(N^2)/O(b^N) superlinear scaling in functions, primops, and allocator counters.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix function of N to sweep, e.g. `n: ...`.",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file evaluating to a function of N.",
				},
				"attr": map[string]any{
					"type":        "string",
					"description": "Optional attribute inside file.",
				},
				"evaluator": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets"},
					"description": "Nix evaluator backend: nix or iets (default: nix).",
				},
				"sizes": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "integer", "minimum": 1},
					"minItems":    3,
					"description": "At least 3 input sizes N to sweep (default: [20, 40, 80, 160]).",
				},
				"strict": map[string]any{
					"type":        "boolean",
					"description": "Force deep evaluation with --strict (default: true).",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleComplexitySweep)

	s.registerTool(ToolDefinition{
		Name:        "complexity_hunt",
		Description: "Autonomously discover exported functions in a Nix library file, synthesize safe size-parameterized harnesses, sweep deterministic complexity counters, and rank superlinear bottlenecks.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"file": map[string]any{
					"type":        "string",
					"description": "Path to a Nix library file exporting an attrset of functions.",
				},
				"evaluator": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets"},
					"description": "Nix evaluator backend: nix or iets (default: nix).",
				},
				"sizes": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "integer", "minimum": 1},
					"minItems":    3,
					"description": "At least 3 input sizes to sweep per function (default: [20, 40, 80, 160]).",
				},
				"include": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional allowlist of exported function names.",
				},
				"exclude": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional denylist of exported function names.",
				},
				"max_funcs": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Optional cap on number of functions to benchmark.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
			"required": []string{"file"},
		},
	}, handleComplexityHunt)

	s.registerTool(ToolDefinition{
		Name:        "duel_evaluators",
		Description: "Run a head-to-head differential benchmark of the exact same Nix expression or file on both `nix` and `iets`, verifying output equivalence and comparing speed, RSS, Boehm GC vs bump arena, and hotspot shifts.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix expression to benchmark on both evaluators.",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file path to benchmark on both evaluators.",
				},
				"runs": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Measured runs per evaluator (default: 3).",
				},
				"strict": map[string]any{
					"type":        "boolean",
					"description": "Force strict evaluation (default: true).",
				},
				"impure": map[string]any{
					"type":        "boolean",
					"description": "Pass --impure to both evaluators.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleDuelEvaluators)

	s.registerTool(ToolDefinition{
		Name:        "repo_graph",
		Description: "Build and analyze the whole-program static dependency graph of a Nix repository, surfacing evaluation-cost blame chains, import diamonds, duplicate Nixpkgs fixpoints, cycles, overlay depth, and orphan files.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Root directory (or file inside a directory) of the Nix repository.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json", "mermaid"},
					"description": "Output format: llm, json, or mermaid (default: llm).",
				},
				"max_nodes": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Maximum number of nodes when format is mermaid (default: 40).",
				},
			},
			"required": []string{"path"},
		},
	}, handleRepoGraph)

	s.registerTool(ToolDefinition{
		Name:        "lookup_rule",
		Description: "Look up documentation, severity, performance impact, fix guide, and bad/good examples for a nixperf lint rule by ID (e.g. PERF001), slug (e.g. quadratic-list-concat), search query, or \"all\".",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "Rule ID (e.g. PERF001), rule slug, search keyword, or \"all\" to list all rules.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
			"required": []string{"query"},
		},
	}, handleLookupRule)

	s.registerTool(ToolDefinition{
		Name:        "static_cost",
		Description: "Run nixperf's fast static symbolic cost and strictness abstract interpreter on an inline Nix expression or filesystem paths (zero evaluator required), detecting O(N^2)/O(N^3)/O(2^N) complexity and WHNF thunk towers.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Inline Nix expression to analyze statically.",
				},
				"paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Nix file or directory paths to scan statically.",
				},
				"exclude": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional directory or glob patterns to exclude.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleStaticCost)

	s.registerTool(ToolDefinition{
		Name:        "drv_closure",
		Description: "Inspect Nix derivation (.drv) closures via nix, iets (--dump-drvs), or pre-existing .drv files/dump directories to surface oversized drv.env bloat, duplicate content, critical-path depth, high fan-in choke points, and rebuild blast-radius simulations.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix expression evaluating to a derivation.",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file path evaluating to a derivation.",
				},
				"attr": map[string]any{
					"type":        "string",
					"description": "Optional attribute path inside file.",
				},
				"installable": map[string]any{
					"type":        "string",
					"description": "Flake installable (e.g. .#default).",
				},
				"evaluator": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets"},
					"description": "Nix evaluator backend: nix or iets (default: nix).",
				},
				"drv_paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Pre-existing .drv paths to inspect directly (skips evaluation).",
				},
				"dump_dir": map[string]any{
					"type":        "string",
					"description": "Pre-existing directory of dumped .drv files (skips evaluation).",
				},
				"blast_radius": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional inputSrc patterns to simulate rebuild blast radius.",
				},
				"bloat_kb": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Threshold in KiB for flagging oversized drv.env values (default: 32).",
				},
				"top": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Maximum ranked items per summary table (default: 15).",
				},
				"max_nodes": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Maximum derivation nodes to render in mermaid format (default: 40).",
				},
				"impure": map[string]any{
					"type":        "boolean",
					"description": "Pass --impure to the evaluator.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json", "mermaid", "html"},
					"description": "Output format: llm, json, mermaid, or html (default: llm).",
				},
			},
		},
	}, handleDrvClosure)

	s.registerTool(ToolDefinition{
		Name:        "structural_refactor",
		Description: "Preview whole-file structural Nix refactors (capture-avoiding loop-invariant hoisting PERF112/PERF228 and parse consolidation PERF229) plus strictly advisory flake.lock .follows impact simulation (PERF078). Strictly dry-run and read-only — never writes files or modifies flake.nix.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Inline Nix expression to preview structural refactors on.",
				},
				"paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Nix file, directory, or flake.lock paths to analyze (strictly dry-run).",
				},
				"exclude": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional directory or glob patterns to exclude.",
				},
				"flake_audit": map[string]any{
					"type":        "boolean",
					"description": "Include strictly advisory flake.lock .follows impact simulation (default: true).",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json", "text"},
					"description": "Output format: llm, json, or text (default: llm).",
				},
			},
		},
	}, handleStructuralRefactor)

	s.registerTool(ToolDefinition{
		Name:        "build_plan_audit",
		Description: "Audit a Nix derivation (.drv) build plan for BLD001–BLD014 inefficiencies without building, run 3-channel .drv-to-Nix source trace-back, and preview strictly dry-run capture-safe auto-fix diffs (NEVER writes files).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix expression evaluating to a derivation.",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file evaluating to a derivation.",
				},
				"attr": map[string]any{
					"type":        "string",
					"description": "Optional attribute path inside `file`.",
				},
				"installable": map[string]any{
					"type":        "string",
					"description": "Flake installable evaluating to a derivation (e.g. .#default).",
				},
				"drv_paths": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Pre-existing .drv paths to audit directly (skips eval).",
				},
				"dump_dir": map[string]any{
					"type":        "string",
					"description": "Pre-existing directory of dumped .drv files (skips eval).",
				},
				"evaluator": map[string]any{
					"type":        "string",
					"enum":        []string{"nix", "iets"},
					"description": "Nix evaluator backend: nix or iets (default: nix).",
				},
				"workspace": map[string]any{
					"type":        "string",
					"description": "Local workspace root for 3-channel source trace-back (default: .).",
				},
				"probe": map[string]any{
					"type":        "boolean",
					"description": "Run Channel 1 eval position probe when evaluating live targets (default: true).",
				},
				"fix_dry_run": map[string]any{
					"type":        "boolean",
					"description": "Preview strictly dry-run capture-safe auto-fix unified diffs (default: true; NEVER writes files).",
				},
				"top": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "Maximum number of findings to include (default: 30).",
				},
				"impure": map[string]any{
					"type":        "boolean",
					"description": "Pass --impure to evaluator.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json"},
					"description": "Output format: llm or json (default: llm).",
				},
			},
		},
	}, handleBuildPlanAudit)

	s.registerTool(ToolDefinition{
		Name:        "build_profile",
		Description: "Profile a live Nix build (`nix build --log-format internal-json --no-link`) or analyze a captured build log offline (`from_log`), returning weighted critical path, stdenv phase breakdown, parallelism KPIs, and BRT001–BRT008 runtime anomalies.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"installable": map[string]any{
					"type":        "string",
					"description": "Flake installable to build (e.g. .#default).",
				},
				"file": map[string]any{
					"type":        "string",
					"description": "Nix file evaluating to a derivation.",
				},
				"attr": map[string]any{
					"type":        "string",
					"description": "Optional attribute path inside `file`.",
				},
				"expr": map[string]any{
					"type":        "string",
					"description": "Nix expression evaluating to a derivation.",
				},
				"from_log": map[string]any{
					"type":        "string",
					"description": "Path to a previously captured `nix build --log-format internal-json` log file for offline analysis.",
				},
				"work_dir": map[string]any{
					"type":        "string",
					"description": "Optional working directory for live `nix build`.",
				},
				"max_jobs": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "Pass --max-jobs to live `nix build` (0 = Nix default).",
				},
				"cores": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "Pass --cores to live `nix build` (0 = Nix default).",
				},
				"impure": map[string]any{
					"type":        "boolean",
					"description": "Pass --impure to `nix build`.",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"llm", "json", "trace"},
					"description": "Output format: llm, json, or trace (default: llm).",
				},
			},
		},
	}, handleBuildProfile)
}

// --- Tool 1: lint_code ---

type lintCodeArgs struct {
	Expr        string   `json:"expr"`
	Paths       []string `json:"paths"`
	FixDryRun   bool     `json:"fix_dry_run"`
	Enable      []string `json:"enable"`
	Disable     []string `json:"disable"`
	MinSeverity string   `json:"min_severity"`
	Format      string   `json:"format"`
}

func handleLintCode(_ context.Context, raw json.RawMessage) (string, error) {
	var args lintCodeArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid lint_code arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && len(args.Paths) == 0 {
		return "", fmt.Errorf("lint_code requires either `expr` or `paths`")
	}

	lintOpts := lint.Options{}
	if args.MinSeverity != "" {
		sev, ok := lint.ParseSeverity(args.MinSeverity)
		if !ok {
			return "", fmt.Errorf("invalid min_severity %q (expected info, warning, or error)", args.MinSeverity)
		}
		lintOpts.MinSeverity = sev
	}
	if len(args.Enable) > 0 {
		lintOpts.EnabledRules = make(map[string]bool, len(args.Enable))
		for _, tok := range args.Enable {
			r, ok := lint.LookupRule(tok)
			if !ok {
				return "", fmt.Errorf("unknown rule in enable: %q", tok)
			}
			lintOpts.EnabledRules[r.ID] = true
		}
	}
	if len(args.Disable) > 0 {
		lintOpts.DisabledRules = make(map[string]bool, len(args.Disable))
		for _, tok := range args.Disable {
			r, ok := lint.LookupRule(tok)
			if !ok {
				return "", fmt.Errorf("unknown rule in disable: %q", tok)
			}
			lintOpts.DisabledRules[r.ID] = true
		}
	}

	var res *lint.RunResult
	if strings.TrimSpace(args.Expr) != "" {
		start := time.Now()
		src := []byte(args.Expr)
		parsed := nixparse.ParseBytes("<expr>", src)
		diags := lint.AnalyzeFile(parsed, lintOpts)
		res = &lint.RunResult{
			FilesScanned: 1,
			BytesScanned: int64(len(src)),
			ParseErrors:  len(parsed.Errors),
			Diagnostics:  diags,
			Duration:     time.Since(start),
		}
		if args.FixDryRun && len(diags) > 0 {
			newSrc, finalDiags, applied, _ := lint.ApplyFixesConverge("<expr>", src, diags, lintOpts, false, 5)
			res.AppliedFixes = applied
			res.Diagnostics = finalDiags
			if applied > 0 {
				res.Diffs = []string{lint.UnifiedDiff("<expr>", src, newSrc)}
			}
		}
	} else {
		var err error
		res, err = lint.RunPaths(args.Paths, lint.RunOptions{
			Lint:      lintOpts,
			FixDryRun: args.FixDryRun,
			ShowDiff:  args.FixDryRun,
		})
		if err != nil {
			return "", err
		}
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		out := lint.FormatLLM(res)
		if len(res.Diffs) > 0 {
			var b strings.Builder
			b.WriteString(out)
			fmt.Fprintf(&b, "\n## Suggested Auto-Fix Diffs (%d fix(es))\n\n", res.AppliedFixes)
			for _, diff := range res.Diffs {
				b.WriteString("```diff\n")
				b.WriteString(diff)
				if !strings.HasSuffix(diff, "\n") {
					b.WriteString("\n")
				}
				b.WriteString("```\n\n")
			}
			return b.String(), nil
		}
		return out, nil
	case "json":
		if len(res.Diffs) == 0 {
			return lint.FormatJSON(res)
		}
		rawJSON, err := lint.FormatJSON(res)
		if err != nil {
			return "", err
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil {
			return rawJSON, nil
		}
		obj["diffs"] = res.Diffs
		merged, err := json.MarshalIndent(obj, "", "  ")
		if err != nil {
			return "", err
		}
		return string(merged) + "\n", nil
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 2: superopt_expr ---

type superoptExprArgs struct {
	Expr    string   `json:"expr"`
	Paths   []string `json:"paths"`
	Target  string   `json:"target"`
	Verify  bool     `json:"verify"`
	Prelude string   `json:"prelude"`
	Explain *bool    `json:"explain"`
	Format  string   `json:"format"`
}

func handleSuperoptExpr(ctx context.Context, raw json.RawMessage) (string, error) {
	var args superoptExprArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid superopt_expr arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && len(args.Paths) == 0 {
		return "", fmt.Errorf("superopt_expr requires either `expr` or `paths`")
	}
	target := strings.ToLower(strings.TrimSpace(args.Target))
	if target == "" {
		target = "nix"
	}
	if target != "nix" && target != "iets" && target != "both" {
		return "", fmt.Errorf("invalid target %q (expected nix, iets, or both)", args.Target)
	}
	explain := true
	if args.Explain != nil {
		explain = *args.Explain
	}

	rep, err := superopt.Run(ctx, superopt.Options{
		Expr:    args.Expr,
		Prelude: args.Prelude,
		Target:  target,
		Paths:   args.Paths,
		Verify:  args.Verify,
		Explain: explain,
	})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return superopt.FormatLLM(rep, explain), nil
	case "json":
		return superopt.FormatJSON(rep)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 3: profile_eval ---

type profileEvalArgs struct {
	Expr        string `json:"expr"`
	File        string `json:"file"`
	Installable string `json:"installable"`
	Evaluator   string `json:"evaluator"`
	ProfileMode string `json:"profile_mode"`
	Runs        int    `json:"runs"`
	Impure      bool   `json:"impure"`
	Format      string `json:"format"`
}

func handleProfileEval(ctx context.Context, raw json.RawMessage) (string, error) {
	var args profileEvalArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid profile_eval arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && strings.TrimSpace(args.File) == "" && strings.TrimSpace(args.Installable) == "" {
		return "", fmt.Errorf("profile_eval requires one of `expr`, `file`, or `installable`")
	}

	evalKind := strings.ToLower(strings.TrimSpace(args.Evaluator))
	if evalKind == "" {
		evalKind = "nix"
	}
	if evalKind != "nix" && evalKind != "iets" {
		return "", fmt.Errorf("invalid evaluator %q (expected nix or iets)", args.Evaluator)
	}

	profMode := strings.ToLower(strings.TrimSpace(args.ProfileMode))
	if profMode == "" {
		profMode = "eval"
	}
	if profMode != "eval" && profMode != "alloc" {
		return "", fmt.Errorf("invalid profile_mode %q (expected eval or alloc)", args.ProfileMode)
	}

	runs := args.Runs
	if runs <= 0 {
		runs = 1
	}

	res, err := profile.Run(ctx, profile.Options{
		Expr:         args.Expr,
		File:         args.File,
		Installable:  args.Installable,
		Evaluator:    evalKind,
		ProfileMode:  profMode,
		Impure:       args.Impure,
		Freq:         99,
		AutoResample: true,
		TraceIFD:     true,
		Runs:         runs,
		TopN:         15,
	})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return profile.FormatLLM(res), nil
	case "json":
		return profile.FormatJSON(res)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 4: complexity_sweep ---

type complexitySweepArgs struct {
	Expr      string `json:"expr"`
	File      string `json:"file"`
	Attr      string `json:"attr"`
	Evaluator string `json:"evaluator"`
	Sizes     []int  `json:"sizes"`
	Strict    *bool  `json:"strict"`
	Format    string `json:"format"`
}

func handleComplexitySweep(ctx context.Context, raw json.RawMessage) (string, error) {
	var args complexitySweepArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid complexity_sweep arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && strings.TrimSpace(args.File) == "" {
		return "", fmt.Errorf("complexity_sweep requires either `expr` or `file`")
	}

	evalKind := strings.ToLower(strings.TrimSpace(args.Evaluator))
	if evalKind == "" {
		evalKind = "nix"
	}
	if evalKind != "nix" && evalKind != "iets" {
		return "", fmt.Errorf("invalid evaluator %q (expected nix or iets)", args.Evaluator)
	}
	for _, n := range args.Sizes {
		if n <= 0 {
			return "", fmt.Errorf("complexity_sweep sizes must be positive integers (got %d)", n)
		}
	}

	strict := true
	if args.Strict != nil {
		strict = *args.Strict
	}

	rep, err := complexity.Run(ctx, complexity.Options{
		Expr:      args.Expr,
		File:      args.File,
		Attr:      args.Attr,
		Evaluator: evalKind,
		Sizes:     args.Sizes,
		Strict:    strict,
	})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return complexity.FormatLLM(rep), nil
	case "json":
		return complexity.FormatJSON(rep)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 5: complexity_hunt ---

type complexityHuntArgs struct {
	File      string   `json:"file"`
	Evaluator string   `json:"evaluator"`
	Sizes     []int    `json:"sizes"`
	Include   []string `json:"include"`
	Exclude   []string `json:"exclude"`
	MaxFuncs  int      `json:"max_funcs"`
	Format    string   `json:"format"`
}

func handleComplexityHunt(ctx context.Context, raw json.RawMessage) (string, error) {
	var args complexityHuntArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid complexity_hunt arguments: %w", err)
	}
	if strings.TrimSpace(args.File) == "" {
		return "", fmt.Errorf("complexity_hunt requires `file`")
	}

	evalKind := strings.ToLower(strings.TrimSpace(args.Evaluator))
	if evalKind == "" {
		evalKind = "nix"
	}
	if evalKind != "nix" && evalKind != "iets" {
		return "", fmt.Errorf("invalid evaluator %q (expected nix or iets)", args.Evaluator)
	}
	for _, n := range args.Sizes {
		if n <= 0 {
			return "", fmt.Errorf("complexity_hunt sizes must be positive integers (got %d)", n)
		}
	}

	rep, err := complexity.RunHunt(ctx, complexity.HuntOptions{
		File:      args.File,
		Evaluator: evalKind,
		Sizes:     args.Sizes,
		Include:   args.Include,
		Exclude:   args.Exclude,
		MaxFuncs:  args.MaxFuncs,
		Strict:    true,
	})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return complexity.FormatHuntLLM(rep), nil
	case "json":
		return complexity.FormatHuntJSON(rep)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 6: duel_evaluators ---

type duelEvaluatorsArgs struct {
	Expr   string `json:"expr"`
	File   string `json:"file"`
	Runs   int    `json:"runs"`
	Strict *bool  `json:"strict"`
	Impure bool   `json:"impure"`
	Format string `json:"format"`
}

func handleDuelEvaluators(ctx context.Context, raw json.RawMessage) (string, error) {
	var args duelEvaluatorsArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid duel_evaluators arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && strings.TrimSpace(args.File) == "" {
		return "", fmt.Errorf("duel_evaluators requires either `expr` or `file`")
	}

	strict := true
	if args.Strict != nil {
		strict = *args.Strict
	}
	var extraArgs []string
	if strict {
		extraArgs = []string{"--strict"}
	}

	res, err := compare.RunDuel(ctx, compare.DuelOptions{
		Expr:         args.Expr,
		File:         args.File,
		ExtraNixArgs: extraArgs,
		Impure:       args.Impure,
		Runs:         args.Runs,
	})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return compare.FormatDuelLLM(res), nil
	case "json":
		return compare.FormatDuelJSON(res)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 7: repo_graph ---

type repoGraphArgs struct {
	Path     string `json:"path"`
	Format   string `json:"format"`
	MaxNodes int    `json:"max_nodes"`
}

func handleRepoGraph(_ context.Context, raw json.RawMessage) (string, error) {
	var args repoGraphArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid repo_graph arguments: %w", err)
	}
	if strings.TrimSpace(args.Path) == "" {
		return "", fmt.Errorf("repo_graph requires `path`")
	}

	rep, err := graph.AnalyzeDir(args.Path, graph.BuildOptions{})
	if err != nil {
		return "", err
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return graph.FormatLLM(rep), nil
	case "json":
		return graph.FormatJSON(rep)
	case "mermaid":
		return graph.FormatMermaid(rep, args.MaxNodes), nil
	default:
		return "", fmt.Errorf("invalid format %q (expected llm, json, or mermaid)", args.Format)
	}
}

// --- Tool 8: lookup_rule ---

type lookupRuleArgs struct {
	Query  string `json:"query"`
	Format string `json:"format"`
}

func handleLookupRule(_ context.Context, raw json.RawMessage) (string, error) {
	var args lookupRuleArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid lookup_rule arguments: %w", err)
	}
	q := strings.TrimSpace(args.Query)
	if q == "" {
		return "", fmt.Errorf("lookup_rule requires `query` (rule ID, slug, keyword, or \"all\")")
	}

	var rules []lint.RuleMeta
	if strings.EqualFold(q, "all") || q == "*" {
		rules = lint.Catalog()
	} else if r, ok := lint.LookupRule(q); ok {
		rules = []lint.RuleMeta{r}
	} else {
		lq := strings.ToLower(q)
		for _, r := range lint.Catalog() {
			if strings.Contains(strings.ToLower(r.ID), lq) ||
				strings.Contains(strings.ToLower(r.Name), lq) ||
				strings.Contains(strings.ToLower(r.Title), lq) ||
				strings.Contains(strings.ToLower(r.Category), lq) ||
				strings.Contains(strings.ToLower(r.Summary), lq) {
				rules = append(rules, r)
			}
		}
		if len(rules) == 0 {
			return "", fmt.Errorf("unknown rule %q (pass \"all\" to list all %d rules)", q, len(lint.Catalog()))
		}
	}

	switch normalizeFormat(args.Format, "llm") {
	case "json":
		out, err := json.MarshalIndent(rules, "", "  ")
		if err != nil {
			return "", err
		}
		return string(out) + "\n", nil
	case "llm":
		var b strings.Builder
		if len(rules) > 1 {
			fmt.Fprintf(&b, "# nixperf Pathological Nix Pattern Rules (%d matching)\n\n", len(rules))
		}
		for _, r := range rules {
			fix := "suggestion"
			if r.AutoFixable {
				fix = "deterministic `--fix`"
			}
			fmt.Fprintf(&b, "## `%s` (`%s`) — %s | %s | %s\n\n", r.ID, r.Name, r.Severity, r.Category, fix)
			fmt.Fprintf(&b, "**%s**\n\n%s\n\n- **Impact**: %s\n- **Fix**: %s\n- **Docs**: %s\n- **Bad**: `%s`\n- **Good**: `%s`\n\n",
				r.Title, r.Summary, r.Impact, r.FixGuide, r.DocsURL, r.BadExample, r.GoodExample)
		}
		return b.String(), nil
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 9: static_cost ---

type staticCostArgs struct {
	Expr    string   `json:"expr"`
	Paths   []string `json:"paths"`
	Exclude []string `json:"exclude"`
	Format  string   `json:"format"`
}

func handleStaticCost(_ context.Context, raw json.RawMessage) (string, error) {
	var args staticCostArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid static_cost arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && len(args.Paths) == 0 {
		return "", fmt.Errorf("static_cost requires either `expr` or `paths`")
	}

	var rep *absint.Report
	if strings.TrimSpace(args.Expr) != "" {
		start := time.Now()
		fr, err := absint.AnalyzeExpr(args.Expr)
		if err != nil {
			return "", err
		}
		rep = &absint.Report{
			FilesScanned: 1,
			BytesScanned: int64(len(args.Expr)),
			ParseErrors:  fr.ParseErrors,
			Duration:     time.Since(start),
			Files:        []absint.FileCostReport{*fr},
			Findings:     fr.Findings,
		}
	} else {
		var err error
		rep, err = absint.AnalyzePaths(args.Paths, args.Exclude)
		if err != nil {
			return "", err
		}
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return absint.FormatLLM(rep), nil
	case "json":
		return absint.FormatJSON(rep)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}
}

// --- Tool 10: drv_closure ---

type drvClosureArgs struct {
	Expr        string   `json:"expr"`
	File        string   `json:"file"`
	Attr        string   `json:"attr"`
	Installable string   `json:"installable"`
	Evaluator   string   `json:"evaluator"`
	DrvPaths    []string `json:"drv_paths"`
	DumpDir     string   `json:"dump_dir"`
	BlastRadius []string `json:"blast_radius"`
	BloatKB     int      `json:"bloat_kb"`
	Top         int      `json:"top"`
	MaxNodes    int      `json:"max_nodes"`
	Impure      bool     `json:"impure"`
	Format      string   `json:"format"`
}

func handleDrvClosure(ctx context.Context, raw json.RawMessage) (string, error) {
	var args drvClosureArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid drv_closure arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" &&
		strings.TrimSpace(args.File) == "" &&
		strings.TrimSpace(args.Installable) == "" &&
		len(args.DrvPaths) == 0 &&
		strings.TrimSpace(args.DumpDir) == "" {
		return "", fmt.Errorf("drv_closure requires one of `expr`, `file`, `installable`, `drv_paths`, or `dump_dir`")
	}

	evalKind := strings.ToLower(strings.TrimSpace(args.Evaluator))
	if evalKind == "" {
		evalKind = "nix"
	}
	if evalKind != "nix" && evalKind != "iets" {
		return "", fmt.Errorf("invalid evaluator %q (expected nix or iets)", args.Evaluator)
	}
	if args.BloatKB < 0 {
		return "", fmt.Errorf("bloat_kb must be non-negative (got %d)", args.BloatKB)
	}
	if args.Top < 0 {
		return "", fmt.Errorf("top must be non-negative (got %d)", args.Top)
	}
	if args.MaxNodes < 0 {
		return "", fmt.Errorf("max_nodes must be non-negative (got %d)", args.MaxNodes)
	}

	var changedSources []string
	for _, pat := range args.BlastRadius {
		pat = strings.TrimSpace(pat)
		if pat != "" {
			changedSources = append(changedSources, pat)
		}
	}

	rep, err := closure.Inspect(ctx, closure.Options{
		Evaluator:         evalKind,
		Expr:              args.Expr,
		File:              args.File,
		Attr:              args.Attr,
		Installable:       args.Installable,
		DrvPaths:          args.DrvPaths,
		DumpDir:           args.DumpDir,
		Impure:            args.Impure,
		OversizedEnvBytes: args.BloatKB * 1024,
		TopN:              args.Top,
		ChangedSources:    changedSources,
	})
	if err != nil {
		return "", err
	}
	if len(changedSources) > 0 && rep.Simulation == nil && rep.Graph != nil {
		rep.Simulation = closure.SimulateBlastRadius(rep.Graph, changedSources)
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return closure.FormatLLM(rep), nil
	case "json":
		return closure.FormatJSON(rep)
	case "mermaid", "mmd":
		return closure.FormatMermaid(rep, args.MaxNodes), nil
	case "html":
		return closure.FormatHTML(rep), nil
	default:
		return "", fmt.Errorf("invalid format %q (expected llm, json, mermaid, or html)", args.Format)
	}
}

// --- Tool 11: structural_refactor ---

type structuralRefactorArgs struct {
	Expr       string   `json:"expr"`
	Paths      []string `json:"paths"`
	Exclude    []string `json:"exclude"`
	FlakeAudit *bool    `json:"flake_audit"`
	Format     string   `json:"format"`
}

func handleStructuralRefactor(_ context.Context, raw json.RawMessage) (string, error) {
	var args structuralRefactorArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid structural_refactor arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" && len(args.Paths) == 0 {
		return "", fmt.Errorf("structural_refactor requires either `expr` or `paths`")
	}

	var rep *refactor.Report
	if strings.TrimSpace(args.Expr) != "" {
		start := time.Now()
		src := []byte(args.Expr)
		newSrc, changes, err := refactor.RefactorSource("<expr>", src)
		if err != nil {
			return "", err
		}
		rep = &refactor.Report{
			FilesScanned: 1,
			Applied:      false,
			DryRun:       true,
			DurationMs:   float64(time.Since(start).Microseconds()) / 1000.0,
			Files:        []refactor.FileRefactor{},
		}
		if len(changes) > 0 && string(newSrc) != string(src) {
			rep.FilesChanged = 1
			rep.TotalChanges = len(changes)
			rep.Files = append(rep.Files, refactor.FileRefactor{
				Path:       "<expr>",
				Changes:    changes,
				Diff:       lint.UnifiedDiff("<expr>", src, newSrc),
				Applied:    false,
				Original:   string(src),
				Refactored: string(newSrc),
			})
		}
	} else {
		flakeAudit := true
		if args.FlakeAudit != nil {
			flakeAudit = *args.FlakeAudit
		}
		var err error
		// Strictly dry-run and advisory-only: NEVER writes files or mutates flake.nix.
		rep, err = refactor.Run(refactor.Options{
			Paths:             args.Paths,
			Excludes:          args.Exclude,
			Apply:             false,
			DryRun:            true,
			IncludeFlakeAudit: flakeAudit,
		})
		if err != nil {
			return "", err
		}
	}

	switch normalizeFormat(args.Format, "llm") {
	case "llm":
		return refactor.FormatLLM(rep), nil
	case "json":
		return refactor.FormatJSON(rep)
	case "text":
		return refactor.FormatText(rep), nil
	default:
		return "", fmt.Errorf("invalid format %q (expected llm, json, or text)", args.Format)
	}
}

// --- Tool 12: build_plan_audit ---

type buildPlanAuditArgs struct {
	Expr        string   `json:"expr"`
	File        string   `json:"file"`
	Attr        string   `json:"attr"`
	Installable string   `json:"installable"`
	DrvPaths    []string `json:"drv_paths"`
	DumpDir     string   `json:"dump_dir"`
	Evaluator   string   `json:"evaluator"`
	Workspace   string   `json:"workspace"`
	Probe       *bool    `json:"probe"`
	FixDryRun   *bool    `json:"fix_dry_run"`
	Top         int      `json:"top"`
	Impure      bool     `json:"impure"`
	Format      string   `json:"format"`
}

func handleBuildPlanAudit(ctx context.Context, raw json.RawMessage) (string, error) {
	var args buildPlanAuditArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid build_plan_audit arguments: %w", err)
	}
	if strings.TrimSpace(args.Expr) == "" &&
		strings.TrimSpace(args.File) == "" &&
		strings.TrimSpace(args.Installable) == "" &&
		len(args.DrvPaths) == 0 &&
		strings.TrimSpace(args.DumpDir) == "" {
		return "", fmt.Errorf("build_plan_audit requires one of `expr`, `file`, `installable`, `drv_paths`, or `dump_dir`")
	}

	evalKind := strings.ToLower(strings.TrimSpace(args.Evaluator))
	if evalKind == "" {
		evalKind = "nix"
	}
	if evalKind != "nix" && evalKind != "iets" {
		return "", fmt.Errorf("invalid evaluator %q (expected nix or iets)", args.Evaluator)
	}
	if args.Top < 0 {
		return "", fmt.Errorf("top must be non-negative (got %d)", args.Top)
	}
	topN := args.Top
	if topN == 0 {
		topN = 30
	}

	fmtMode := normalizeFormat(args.Format, "llm")
	if fmtMode != "llm" && fmtMode != "json" {
		return "", fmt.Errorf("invalid format %q (expected llm or json)", args.Format)
	}

	workspace := strings.TrimSpace(args.Workspace)
	if workspace == "" {
		workspace = "."
	}
	workDir := ""
	if workspace != "." {
		workDir = workspace
	}

	closureRep, err := closure.Inspect(ctx, closure.Options{
		Evaluator:   evalKind,
		Expr:        args.Expr,
		File:        args.File,
		Attr:        args.Attr,
		Installable: args.Installable,
		DrvPaths:    args.DrvPaths,
		DumpDir:     args.DumpDir,
		WorkDir:     workDir,
		Impure:      args.Impure,
		TopN:        topN,
	})
	if err != nil {
		return "", err
	}

	// Audit ALL findings and apply topN only after trace-back so local user/overlay
	// findings are prioritized ahead of high-impact upstream nixpkgs drvs.
	auditRep := closure.AuditPlan(closureRep.Graph, closure.PlanAuditOptions{
		TopN:         topN,
		InspectStore: true,
		IncludeInfo:  true,
		NoTruncate:   true,
	})

	probe := true
	if args.Probe != nil {
		probe = *args.Probe
	}
	var probeOpts *buildfix.ProbeOptions
	hasLiveTarget := strings.TrimSpace(args.Expr) != "" ||
		strings.TrimSpace(args.File) != "" ||
		strings.TrimSpace(args.Installable) != ""
	if probe && hasLiveTarget {
		probeOpts = &buildfix.ProbeOptions{
			Installable: args.Installable,
			File:        args.File,
			Attr:        args.Attr,
			Expr:        args.Expr,
			WorkDir:     workDir,
			Impure:      args.Impure,
		}
	}

	traceRep, err := buildfix.TraceFindings(ctx, buildfix.TraceOptions{
		WorkspaceRoot: workspace,
		Probe:         probeOpts,
	}, closureRep.Graph, auditRep.Findings)
	if err != nil {
		return "", err
	}
	auditRep.Findings = buildfix.PrioritizeTraced(traceRep, topN)

	fixDryRun := true
	if args.FixDryRun != nil {
		fixDryRun = *args.FixDryRun
	}
	var fixPlan *buildfix.FixPlan
	if fixDryRun {
		// Strictly dry-run: NEVER write files on disk from MCP!
		fixPlan, err = buildfix.PlanFixes(traceRep.Traced)
		if err != nil {
			return "", err
		}
	}

	if fmtMode == "json" {
		payload := struct {
			Audit   *closure.PlanAuditReport `json:"audit"`
			Trace   *buildfix.TraceReport    `json:"trace,omitempty"`
			FixPlan *buildfix.FixPlan        `json:"fix_plan,omitempty"`
		}{
			Audit:   auditRep,
			Trace:   traceRep,
			FixPlan: fixPlan,
		}
		return report.MarshalJSON(payload)
	}

	var b strings.Builder
	b.WriteString(closure.FormatPlanAuditLLM(auditRep))
	b.WriteByte('\n')
	b.WriteString(buildfix.FormatTraceLLM(traceRep))
	if fixPlan != nil {
		b.WriteByte('\n')
		b.WriteString(buildfix.FormatLLM(fixPlan))
	}
	return b.String(), nil
}

// --- Tool 13: build_profile ---

type buildProfileArgs struct {
	Installable string `json:"installable"`
	File        string `json:"file"`
	Attr        string `json:"attr"`
	Expr        string `json:"expr"`
	FromLog     string `json:"from_log"`
	WorkDir     string `json:"work_dir"`
	MaxJobs     int    `json:"max_jobs"`
	Cores       int    `json:"cores"`
	Impure      bool   `json:"impure"`
	Format      string `json:"format"`
}

func handleBuildProfile(ctx context.Context, raw json.RawMessage) (string, error) {
	var args buildProfileArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", fmt.Errorf("invalid build_profile arguments: %w", err)
	}
	if strings.TrimSpace(args.Installable) == "" &&
		strings.TrimSpace(args.File) == "" &&
		strings.TrimSpace(args.Expr) == "" &&
		strings.TrimSpace(args.FromLog) == "" {
		return "", fmt.Errorf("build_profile requires one of `installable`, `file`, `expr`, or `from_log`")
	}
	if args.MaxJobs < 0 {
		return "", fmt.Errorf("max_jobs must be non-negative (got %d)", args.MaxJobs)
	}
	if args.Cores < 0 {
		return "", fmt.Errorf("cores must be non-negative (got %d)", args.Cores)
	}

	fmtMode := normalizeFormat(args.Format, "llm")
	if fmtMode != "llm" && fmtMode != "json" && fmtMode != "trace" && fmtMode != "chrome-trace" {
		return "", fmt.Errorf("invalid format %q (expected llm, json, or trace)", args.Format)
	}

	prof, err := buildprof.Run(ctx, buildprof.Options{
		Installable: args.Installable,
		File:        args.File,
		Attr:        args.Attr,
		Expr:        args.Expr,
		FromLog:     args.FromLog,
		WorkDir:     args.WorkDir,
		MaxJobs:     args.MaxJobs,
		Cores:       args.Cores,
		Impure:      args.Impure,
	})
	if err != nil {
		return "", err
	}

	switch fmtMode {
	case "llm":
		return buildprof.FormatLLM(prof), nil
	case "json":
		return buildprof.FormatJSON(prof)
	case "trace", "chrome-trace":
		return buildprof.FormatChromeTrace(prof)
	default:
		return "", fmt.Errorf("invalid format %q (expected llm, json, or trace)", args.Format)
	}
}

func normalizeFormat(f, def string) string {
	s := strings.ToLower(strings.TrimSpace(f))
	if s == "" {
		return def
	}
	if s == "md" || s == "markdown" {
		return "llm"
	}
	return s
}
