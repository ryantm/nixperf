package buildfix

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/ryantm/nixperf/internal/closure"
	"github.com/ryantm/nixperf/internal/nixparse"
)

const defaultVerifyTimeout = 20 * time.Second

// EnvDelta captures one environment variable difference between two `.drv` plans.
type EnvDelta struct {
	Key    string `json:"key"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// DrvParitySummary reports structural equivalence and input/env deltas between
// a before and after `.drv` produced by `nix-instantiate`.
type DrvParitySummary struct {
	BeforeDrvPath    string     `json:"before_drv_path"`
	AfterDrvPath     string     `json:"after_drv_path"`
	NameMatch        bool       `json:"name_match"`
	BeforeName       string     `json:"before_name"`
	AfterName        string     `json:"after_name"`
	OutputsMatch     bool       `json:"outputs_match"`
	BeforeOutputs    []string   `json:"before_outputs"`
	AfterOutputs     []string   `json:"after_outputs"`
	SystemMatch      bool       `json:"system_match"`
	BeforeSystem     string     `json:"before_system"`
	AfterSystem      string     `json:"after_system"`
	InputDrvsAdded   []string   `json:"input_drvs_added,omitempty"`
	InputDrvsRemoved []string   `json:"input_drvs_removed,omitempty"`
	InputSrcsAdded   []string   `json:"input_srcs_added,omitempty"`
	InputSrcsRemoved []string   `json:"input_srcs_removed,omitempty"`
	EnvAdded         []EnvDelta `json:"env_added,omitempty"`
	EnvRemoved       []EnvDelta `json:"env_removed,omitempty"`
	EnvChanged       []EnvDelta `json:"env_changed,omitempty"`
}

// VerifyResult summarizes Level-1 syntax verification or Level-2 `.drv` parity verification.
type VerifyResult struct {
	Level           string            `json:"level"` // "syntax" or "drv_parity"
	File            string            `json:"file,omitempty"`
	Passed          bool              `json:"passed"`
	Skipped         bool              `json:"skipped,omitempty"`
	SkipReason      string            `json:"skip_reason,omitempty"`
	ASTParseOK      bool              `json:"ast_parse_ok,omitempty"`
	NixParseChecked bool              `json:"nix_parse_checked,omitempty"`
	NixParseOK      bool              `json:"nix_parse_ok,omitempty"`
	Errors          []string          `json:"errors,omitempty"`
	Parity          *DrvParitySummary `json:"parity,omitempty"`
}

// VerifyFileRewrite performs Level-1 verification on a rewritten Nix file:
//  1. Round-trip AST parse check via `nixparse.ParseBytes` (0 syntax errors required).
//  2. Live `nix-instantiate --parse -` check whenever `nix-instantiate` is available in PATH.
func VerifyFileRewrite(ctx context.Context, filePath string, beforeSrc, afterSrc []byte) (*VerifyResult, error) {
	res := &VerifyResult{
		Level:  "syntax",
		File:   filePath,
		Passed: true,
	}

	parsed := nixparse.ParseBytes(filePath, afterSrc)
	if len(parsed.Errors) == 0 {
		res.ASTParseOK = true
	} else {
		res.ASTParseOK = false
		res.Passed = false
		for _, pe := range parsed.Errors {
			res.Errors = append(res.Errors, "nixparse: "+pe.Error())
		}
	}

	// Optional live `nix-instantiate --parse -` check.
	instBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		return res, nil
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultVerifyTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, instBin, "--parse", "-")
	cmd.Stdin = bytes.NewReader(afterSrc)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	res.NixParseChecked = true
	if runErr != nil {
		res.NixParseOK = false
		res.Passed = false
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		res.Errors = append(res.Errors, "nix-instantiate --parse: "+msg)
	} else {
		res.NixParseOK = true
	}
	return res, nil
}

// VerifyDrvParity performs Level-2 verification by instantiating beforeExpr and afterExpr
// with `nix-instantiate` (guarded on binary availability), parsing both `.drv` files with
// `closure.ParseDrvFile`, verifying `name`, `outputs`, and `system` parity, and summarizing
// `inputDrvs`, `inputSrcs`, and `env` deltas.
func VerifyDrvParity(ctx context.Context, beforeExpr, afterExpr string) (*VerifyResult, error) {
	res := &VerifyResult{
		Level: "drv_parity",
	}

	instBin, err := exec.LookPath("nix-instantiate")
	if err != nil {
		res.Skipped = true
		res.SkipReason = "nix-instantiate not found in PATH"
		return res, nil
	}

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultVerifyTimeout)
		defer cancel()
	}

	beforeDrvPath, err := instantiateExpr(ctx, instBin, beforeExpr)
	if err != nil {
		res.Errors = append(res.Errors, "before expression: "+err.Error())
		return res, fmt.Errorf("instantiate beforeExpr: %w", err)
	}
	afterDrvPath, err := instantiateExpr(ctx, instBin, afterExpr)
	if err != nil {
		res.Errors = append(res.Errors, "after expression: "+err.Error())
		return res, fmt.Errorf("instantiate afterExpr: %w", err)
	}

	beforeDrv, err := closure.ParseDrvFile(beforeDrvPath, beforeDrvPath)
	if err != nil {
		res.Errors = append(res.Errors, "parse before drv: "+err.Error())
		return res, fmt.Errorf("parse before drv %s: %w", beforeDrvPath, err)
	}
	afterDrv, err := closure.ParseDrvFile(afterDrvPath, afterDrvPath)
	if err != nil {
		res.Errors = append(res.Errors, "parse after drv: "+err.Error())
		return res, fmt.Errorf("parse after drv %s: %w", afterDrvPath, err)
	}

	parity := CompareDerivations(beforeDrv, afterDrv)
	res.Parity = parity
	res.Passed = parity.NameMatch && parity.OutputsMatch && parity.SystemMatch
	if !parity.NameMatch {
		res.Errors = append(res.Errors, fmt.Sprintf("derivation name mismatch: %q != %q", parity.BeforeName, parity.AfterName))
	}
	if !parity.OutputsMatch {
		res.Errors = append(res.Errors, fmt.Sprintf("derivation outputs mismatch: %v != %v", parity.BeforeOutputs, parity.AfterOutputs))
	}
	if !parity.SystemMatch {
		res.Errors = append(res.Errors, fmt.Sprintf("derivation system mismatch: %q != %q", parity.BeforeSystem, parity.AfterSystem))
	}
	return res, nil
}

// CompareDerivations compares two parsed closure.Derivation values for structural parity
// (`name`, `outputs`, `system`) and computes deterministic `inputDrvs`, `inputSrcs`, and `env` deltas.
func CompareDerivations(before, after *closure.Derivation) *DrvParitySummary {
	beforeOuts := sortedOutputNames(before)
	afterOuts := sortedOutputNames(after)

	summary := &DrvParitySummary{
		BeforeDrvPath: before.Path,
		AfterDrvPath:  after.Path,
		NameMatch:     before.Name == after.Name,
		BeforeName:    before.Name,
		AfterName:     after.Name,
		OutputsMatch:  stringSlicesEqual(beforeOuts, afterOuts),
		BeforeOutputs: beforeOuts,
		AfterOutputs:  afterOuts,
		SystemMatch:   before.Platform == after.Platform,
		BeforeSystem:  before.Platform,
		AfterSystem:   after.Platform,
	}

	// InputDrvs delta.
	for dep := range after.InputDrvs {
		if _, ok := before.InputDrvs[dep]; !ok {
			summary.InputDrvsAdded = append(summary.InputDrvsAdded, dep)
		}
	}
	for dep := range before.InputDrvs {
		if _, ok := after.InputDrvs[dep]; !ok {
			summary.InputDrvsRemoved = append(summary.InputDrvsRemoved, dep)
		}
	}
	sort.Strings(summary.InputDrvsAdded)
	sort.Strings(summary.InputDrvsRemoved)

	// InputSrcs delta.
	beforeSrcs := make(map[string]bool, len(before.InputSrcs))
	for _, s := range before.InputSrcs {
		beforeSrcs[s] = true
	}
	afterSrcs := make(map[string]bool, len(after.InputSrcs))
	for _, s := range after.InputSrcs {
		afterSrcs[s] = true
	}
	for s := range afterSrcs {
		if !beforeSrcs[s] {
			summary.InputSrcsAdded = append(summary.InputSrcsAdded, s)
		}
	}
	for s := range beforeSrcs {
		if !afterSrcs[s] {
			summary.InputSrcsRemoved = append(summary.InputSrcsRemoved, s)
		}
	}
	sort.Strings(summary.InputSrcsAdded)
	sort.Strings(summary.InputSrcsRemoved)

	// Env delta.
	keys := make(map[string]bool, len(before.Env)+len(after.Env))
	for k := range before.Env {
		keys[k] = true
	}
	for k := range after.Env {
		keys[k] = true
	}
	sortedKeys := make([]string, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, k := range sortedKeys {
		bv, inBefore := before.Env[k]
		av, inAfter := after.Env[k]
		switch {
		case !inBefore && inAfter:
			summary.EnvAdded = append(summary.EnvAdded, EnvDelta{Key: k, After: av})
		case inBefore && !inAfter:
			summary.EnvRemoved = append(summary.EnvRemoved, EnvDelta{Key: k, Before: bv})
		case bv != av:
			summary.EnvChanged = append(summary.EnvChanged, EnvDelta{Key: k, Before: bv, After: av})
		}
	}
	return summary
}

func instantiateExpr(ctx context.Context, instBin, expr string) (string, error) {
	cmd := exec.CommandContext(ctx, instBin, "-E", expr)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "/nix/store/") && strings.Contains(line, ".drv") {
			return closure.StripDrvOutputSuffix(line), nil
		}
	}
	return "", fmt.Errorf("nix-instantiate produced no .drv path (stdout=%q)", strings.TrimSpace(stdout.String()))
}

func sortedOutputNames(d *closure.Derivation) []string {
	if d == nil {
		return nil
	}
	out := make([]string, 0, len(d.Outputs))
	for _, o := range d.Outputs {
		out = append(out, o.Name)
	}
	sort.Strings(out)
	return out
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
