package profile

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// NormalizeEvaluator canonicalizes an evaluator name to "iets" or "nix" (default).
func NormalizeEvaluator(eval string) string {
	switch strings.ToLower(strings.TrimSpace(eval)) {
	case "iets":
		return "iets"
	default:
		return "nix"
	}
}

// ResolveCostTarget chooses the canonical E-Graph cost model target ("nix", "iets", or "both")
// from an optional explicit target and the active evaluator name.
func ResolveCostTarget(target, evaluator string) string {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "iets":
		return "iets"
	case "both":
		return "both"
	case "":
		return NormalizeEvaluator(evaluator)
	default:
		return "nix"
	}
}

// EvalStatsOptions configures a single-shot evaluator run for deterministic counter
// measurement (`NIX_SHOW_STATS=1` / `IETS_STATS=1`) and/or stdout/stderr capture.
type EvalStatsOptions struct {
	Evaluator    string   // "nix" (default) or "iets"
	Expr         string   // Nix expression evaluated with `-E`
	Installable  string   // Flake installable evaluated with `nix eval` / `iets eval`
	Apply        string   // Optional `--apply <expr>` for `nix eval` installables
	Strict       bool     // Pass `--strict` to `nix-instantiate` / `iets eval`
	JSON         bool     // Pass `--json`
	Impure       bool     // Pass `--impure` where supported
	UseEvalCache bool     // Default false (passes `--option eval-cache false` / `--no-eval-cache` / `--no-cache`)
	CountCalls   bool     // Pass `NIX_COUNT_CALLS=1` for C++ Nix per-function call stats
	NoStats      bool     // Skip stats collection (stdout/stderr evaluation only)
	Workers      int      // For iets: worker count (default 1 when <= 0)
	ExtraArgs    []string // Optional extra flags appended before target
	ExtraEnv     []string // Optional extra KEY=VAL environment variables
	WorkDir      string   // Working directory for subprocess
}

// EvalStatsResult captures parsed evaluator stats, wall-clock timing, and captured output.
type EvalStatsResult struct {
	Evaluator string     `json:"evaluator"`
	Command   []string   `json:"command"`
	ExitCode  int        `json:"exit_code"`
	WallMs    float64    `json:"wall_ms"`
	NixStats  *NixStats  `json:"nix_stats,omitempty"`
	IetsStats *IetsStats `json:"iets_stats,omitempty"`
	Stdout    []byte     `json:"-"`
	Stderr    []byte     `json:"-"`
}

func buildEvalStatsCommand(opts EvalStatsOptions, evalKind string) (string, []string, error) {
	if opts.Expr == "" && opts.Installable == "" {
		return "", nil, fmt.Errorf("EvalStats requires Expr or Installable")
	}

	if evalKind == "iets" {
		if opts.Installable != "" && opts.Apply != "" {
			return "", nil, fmt.Errorf("iets does not support --apply on installables")
		}
		workers := opts.Workers
		if workers <= 0 {
			workers = 1
		}
		args := []string{"eval"}
		if !opts.UseEvalCache {
			args = append(args, "--no-cache")
		}
		args = append(args, "--workers", strconv.Itoa(workers))
		if opts.Strict {
			args = append(args, "--strict")
		}
		if opts.JSON {
			args = append(args, "--json")
		}
		if opts.Impure {
			args = append(args, "--impure")
		}
		args = append(args, opts.ExtraArgs...)
		if opts.Installable != "" {
			args = append(args, opts.Installable)
		} else {
			args = append(args, "-E", opts.Expr)
		}
		return "iets", args, nil
	}

	if opts.Installable != "" {
		args := []string{"eval"}
		if !opts.UseEvalCache {
			args = append(args, "--no-eval-cache")
		}
		if opts.Apply != "" {
			args = append(args, "--apply", opts.Apply)
		}
		if opts.JSON {
			args = append(args, "--json")
		}
		if opts.Impure {
			args = append(args, "--impure")
		}
		args = append(args, opts.ExtraArgs...)
		args = append(args, opts.Installable)
		return "nix", args, nil
	}

	args := []string{"--eval"}
	if !opts.UseEvalCache {
		args = append(args, "--option", "eval-cache", "false")
	}
	if opts.Strict {
		args = append(args, "--strict")
	}
	if opts.JSON {
		args = append(args, "--json")
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, "-E", opts.Expr)
	return "nix-instantiate", args, nil
}

// EvalStats runs a single-shot `nix` (`nix-instantiate` / `nix eval`) or `iets`
// evaluation, capturing wall timing, stdout/stderr, and parsed evaluator stats.
func EvalStats(ctx context.Context, opts EvalStatsOptions) (*EvalStatsResult, error) {
	evalKind := NormalizeEvaluator(opts.Evaluator)
	bin, args, err := buildEvalStatsCommand(opts, evalKind)
	if err != nil {
		return nil, err
	}

	var statsPath string
	if evalKind == "nix" && !opts.NoStats {
		tmpDir, err := os.MkdirTemp("", "nixperf-evalstats-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmpDir)
		statsPath = filepath.Join(tmpDir, "stats.json")
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = opts.WorkDir
	env := os.Environ()
	if evalKind == "iets" {
		env = append(env, "IETS_PROGRESS=0")
		if !opts.NoStats {
			env = append(env, "IETS_STATS=1")
		}
	} else if !opts.NoStats {
		env = append(env, "NIX_SHOW_STATS=1", "NIX_SHOW_STATS_PATH="+statsPath)
		if opts.CountCalls {
			env = append(env, "NIX_COUNT_CALLS=1")
		}
	}
	if len(opts.ExtraEnv) > 0 {
		env = append(env, opts.ExtraEnv...)
	}
	cmd.Env = env

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	t0 := time.Now()
	runErr := cmd.Run()
	wallMs := float64(time.Since(t0).Microseconds()) / 1000.0

	exitCode := 0
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	res := &EvalStatsResult{
		Evaluator: evalKind,
		Command:   append([]string{bin}, args...),
		ExitCode:  exitCode,
		WallMs:    wallMs,
		Stdout:    stdoutBuf.Bytes(),
		Stderr:    stderrBuf.Bytes(),
	}

	if runErr != nil {
		stderrMsg := strings.TrimSpace(stderrBuf.String())
		if stderrMsg != "" {
			return res, fmt.Errorf("%v: %s", runErr, stderrMsg)
		}
		return res, runErr
	}

	if opts.NoStats {
		return res, nil
	}

	if evalKind == "iets" {
		ist, synth := ParseIetsStats(stderrBuf.Bytes())
		if ist == nil {
			return res, fmt.Errorf("failed to parse IETS_STATS output")
		}
		res.IetsStats = ist
		res.NixStats = synth
		return res, nil
	}

	raw, err := os.ReadFile(statsPath)
	if err != nil {
		return res, err
	}
	st, err := ParseNixStats(raw)
	if err != nil {
		return res, err
	}
	res.NixStats = st
	return res, nil
}
