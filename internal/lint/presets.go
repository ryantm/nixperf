package lint

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ryantm/nixperf/internal/config"
)

// PresetInfo describes a curated lint rule preset.
type PresetInfo struct {
	Name        string
	Description string
	RuleCount   int
}

// PresetNames returns the supported curated preset names in display order.
func PresetNames() []string {
	return []string{"strict", "recommended", "minimal", "iets", "nixos"}
}

// minimalPresetRules is the ~26-rule near-0% FP set: all 10 SeverityError rules plus
// critical O(n^2)/O(n^3), IFD, unfiltered ./., duplicate nixpkgs flake inputs (PERF078),
// root directory scans, taint, and NixOS eager top-level I/O.
var minimalPresetRules = []string{
	// All SeverityError rules (quadratic/cubic folds, repeated nixpkgs import/extend, cross-file quadratic folds)
	"PERF001", "PERF002", "PERF003", "PERF004",
	"PERF014", "PERF015",
	"PERF053", "PERF055",
	"PERF237", "PERF240",
	// Critical O(n^2) / IFD / unfiltered root / flake duplicate nixpkgs / taint / eager I/O
	"PERF005", // elem-in-loop
	"PERF009", // attr-names-elem-lookup
	"PERF016", // unfiltered-root-path
	"PERF017", // import-from-derivation
	"PERF020", // root-read-dir
	"PERF021", // loop-invariant-io-in-lambda
	"PERF025", // recursive-tail
	"PERF044", // root-list-files-recursive
	"PERF072", // flake-import-nixpkgs-system-only
	"PERF078", // duplicate-nixpkgs-flake-input
	"PERF079", // repeated-cross-file-import-call
	"PERF081", // impure-eval-cache-buster
	"PERF087", // unbounded-recursive-attrset-walk
	"PERF107", // deep-seq-in-fold
	"PERF236", // taint-repo-root-or-ifd
	"PERF242", // nixos-module-eager-top-level-io
}

// recommendedExtraInfoRules are high-ROI SeverityInfo deterministic auto-fixers
// kept enabled in the "recommended" preset while silencing low-signal Info micro-nits.
var recommendedExtraInfoRules = []string{
	"PERF040", // map-of-range
	"PERF043", // filter-of-filter
	"PERF057", // list-to-attrs-name-value-pair
	"PERF064", // lib-remove-over-filter
	"PERF066", // lib-override-existing
	"PERF068", // optional-helper-in-loop
	"PERF098", // lib-foreach-over-map
	"PERF103", // lib-count-over-length-filter
	"PERF116", // nested-mk-if
	"PERF131", // lib-is-derivation-in-loop
	"PERF138", // concat-lines-of-map-string
	"PERF142", // if-has-attr-get-attr-over-or
	"PERF163", // mk-if-const-bool
	"PERF168", // compose-many-extensions-trivial
	"PERF234", // let-deforestation-fusion
}

// nixosExtraRules are attrset/module/lazy-spine/scope rules included in the "nixos" preset
// on top of all SeverityError rules and all nixpkgs/nixos/io category rules.
var nixosExtraRules = []string{
	"PERF005", // elem-in-loop
	"PERF009", // attr-names-elem-lookup
	"PERF010", // map-attrs-via-list-to-attrs
	"PERF011", // empty-attrset-via-attrnames
	"PERF013", // lazy-foldr-accumulator
	"PERF018", // expensive-with-scope
	"PERF025", // recursive-tail
	"PERF026", // lazy-foldl
	"PERF029", // redundant-map-attr-names-get-attr
	"PERF030", // map-attrs-to-list-unused-key
	"PERF031", // filter-attrs-remove-attrs
	"PERF032", // filter-attrs-intersect-attrs
	"PERF033", // attr-values-or-names-of-filter-attrs
	"PERF034", // map-attrs-prime-same-key
	"PERF035", // gen-attrs-of-attr-names
	"PERF036", // any-eq-or-all-neq-over-elem
	"PERF045", // static-attr-path-helper
	"PERF046", // foldl-attrs-unused-key
	"PERF047", // concat-map-attrs-string-sep-unused-key
	"PERF085", // recursive-update-shallow-rhs
	"PERF087", // unbounded-recursive-attrset-walk
	"PERF107", // deep-seq-in-fold
	"PERF118", // lib-fold-attrs-lazy-foldr
	"PERF210", // unpinned-get-flake-and-trace-in-loop
	"PERF233", // foldl-strict-whnf-thunk-leak
	"PERF235", // closure-env-space-leak
	"PERF238", // catamorphism-quantifier-concat-fusion
	"PERF239", // egraph-multi-step-fusion
}

// ApplyPreset configures opts according to a named rule preset:
//   - "strict" (or ""): all 242 rules enabled (preserves existing default)
//   - "minimal": ~26 high-signal rules (all SeverityError + O(n^2)/IFD/unfiltered-././PERF078)
//   - "recommended": all SeverityError + SeverityWarning + key high-ROI Info auto-fixers
//   - "iets": all rules except nix-boehm-gc (PERF235) and legacy-nix-only (PERF111); prioritizes iets-amplified rules
//   - "nixos": NixOS module system, flake/import/data graphs, store I/O, and lazy-spine leaks
func ApplyPreset(preset string, opts *Options) error {
	if opts == nil {
		return fmt.Errorf("lint.ApplyPreset: nil Options")
	}
	name := strings.ToLower(strings.TrimSpace(preset))
	switch name {
	case "", "strict":
		// All 242 rules enabled (default behavior). Do not clear caller's explicit overrides.
		return nil

	case "minimal":
		enabled := make(map[string]bool, len(minimalPresetRules))
		for _, id := range minimalPresetRules {
			if _, ok := LookupRule(id); ok {
				enabled[id] = true
			}
		}
		opts.EnabledRules = enabled
		return nil

	case "recommended":
		enabled := make(map[string]bool, 176)
		for _, r := range Catalog() {
			if r.Severity == SeverityError || r.Severity == SeverityWarning {
				enabled[r.ID] = true
			}
		}
		for _, id := range recommendedExtraInfoRules {
			if _, ok := LookupRule(id); ok {
				enabled[id] = true
			}
		}
		opts.EnabledRules = enabled
		return nil

	case "iets":
		if opts.DisabledRules == nil {
			opts.DisabledRules = make(map[string]bool)
		}
		for _, r := range Catalog() {
			if r.EvaluatorImpact == EvaluatorImpactNixBoehmGC || r.EvaluatorImpact == EvaluatorImpactLegacyNixOnly {
				opts.DisabledRules[r.ID] = true
			}
		}
		return nil

	case "nixos":
		enabled := make(map[string]bool, 80)
		for _, r := range Catalog() {
			if r.Severity == SeverityError ||
				r.Category == "nixpkgs" ||
				r.Category == "nixos" ||
				r.Category == "io" {
				enabled[r.ID] = true
			}
		}
		for _, id := range nixosExtraRules {
			if _, ok := LookupRule(id); ok {
				enabled[id] = true
			}
		}
		opts.EnabledRules = enabled
		return nil

	default:
		return fmt.Errorf("unknown lint preset %q (valid presets: %s)", preset, strings.Join(PresetNames(), ", "))
	}
}

// DescribePreset returns metadata and effective rule count for a preset name.
func DescribePreset(preset string) (PresetInfo, bool) {
	name := strings.ToLower(strings.TrimSpace(preset))
	if name == "" {
		name = "strict"
	}
	var opts Options
	if err := ApplyPreset(name, &opts); err != nil {
		return PresetInfo{}, false
	}
	count := 0
	for _, r := range Catalog() {
		if opts.ruleEnabled(r.ID, r.Severity) {
			count++
		}
	}
	descriptions := map[string]string{
		"strict":      "All lint rules enabled (full 242-rule audit).",
		"recommended": "All error and warning rules plus high-ROI deterministic auto-fixers; silences low-signal info micro-nits.",
		"minimal":     "Near-0% false-positive core: all errors plus critical O(n^2), IFD, unfiltered ./., and duplicate flake nixpkgs rules.",
		"iets":        "Tuned for the iets bump-arena evaluator: disables nix-boehm-gc (PERF235) and legacy-nix-only (PERF111) rules while prioritizing iets-amplified deforestation/allocation rules.",
		"nixos":       "Focused on NixOS module system, flake/import/data graphs, store I/O, and lazy-spine leaks.",
	}
	return PresetInfo{
		Name:        name,
		Description: descriptions[name],
		RuleCount:   count,
	}, true
}

// IsIetsAmplified reports whether ruleID is tagged as having amplified RSS/CPU savings
// on bump-arena evaluators like iets.
func IsIetsAmplified(ruleID string) bool {
	r, ok := LookupRule(ruleID)
	return ok && r.EvaluatorImpact == EvaluatorImpactIetsAmplified
}

// AnnotateIetsPriority returns a copy of diags with "[iets-amplified] " noted on
// findings whose rule has EvaluatorImpactIetsAmplified.
func AnnotateIetsPriority(diags []Diagnostic) []Diagnostic {
	if len(diags) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(diags))
	for i, d := range diags {
		if IsIetsAmplified(d.RuleID) && !strings.HasPrefix(d.Message, "[iets-amplified]") {
			d.Message = "[iets-amplified] " + d.Message
		}
		out[i] = d
	}
	return out
}

// PathOverride configures per-path rule filtering for diagnostics matching glob Patterns.
type PathOverride struct {
	Paths       []string
	Enable      []string
	Disable     []string
	MinSeverity Severity
}

// PathOverridesFromConfig converts [[overrides]] entries from a loaded nixperf.toml
// into lint PathOverride entries, validating rule IDs/slugs and severity strings.
func PathOverridesFromConfig(cfg *config.Config) ([]PathOverride, error) {
	if cfg == nil || len(cfg.Overrides) == 0 {
		return nil, nil
	}
	out := make([]PathOverride, 0, len(cfg.Overrides))
	for i, ov := range cfg.Overrides {
		po := PathOverride{
			Paths: append([]string(nil), ov.Paths...),
		}
		if ov.MinSeverity != "" {
			sev, ok := ParseSeverity(ov.MinSeverity)
			if !ok {
				return nil, fmt.Errorf("overrides[%d]: invalid min_severity %q", i, ov.MinSeverity)
			}
			po.MinSeverity = sev
		}
		for _, tok := range ov.Disable {
			id, err := resolveOverrideRuleToken(tok)
			if err != nil {
				return nil, fmt.Errorf("overrides[%d].disable: %w", i, err)
			}
			po.Disable = append(po.Disable, id)
		}
		for _, tok := range ov.Enable {
			id, err := resolveOverrideRuleToken(tok)
			if err != nil {
				return nil, fmt.Errorf("overrides[%d].enable: %w", i, err)
			}
			po.Enable = append(po.Enable, id)
		}
		out = append(out, po)
	}
	return out, nil
}

func resolveOverrideRuleToken(tok string) (string, error) {
	t := strings.TrimSpace(tok)
	if t == "*" {
		return "*", nil
	}
	if r, ok := LookupRule(t); ok {
		return r.ID, nil
	}
	return "", fmt.Errorf("unknown rule %q", tok)
}

// ApplyPathOverrides filters diagnostics according to ordered PathOverride rules.
// For each diagnostic, all overrides whose Paths globs match d.File are evaluated in order:
//   - Disable suppresses matching rule IDs (or "*" for all rules);
//   - Enable re-enables a rule suppressed by an earlier disable (or same-override disable = ["*"]);
//   - MinSeverity suppresses diagnostics below that severity.
func ApplyPathOverrides(diags []Diagnostic, overrides []PathOverride) []Diagnostic {
	if len(diags) == 0 || len(overrides) == 0 {
		out := make([]Diagnostic, len(diags))
		copy(out, diags)
		return out
	}

	cwd, _ := os.Getwd()

	// Pre-normalize rule tokens in overrides once.
	type normOverride struct {
		paths       []string
		disableAll  bool
		disableSet  map[string]bool
		enableAll   bool
		enableSet   map[string]bool
		minSeverity Severity
	}
	normOvs := make([]normOverride, len(overrides))
	for i, ov := range overrides {
		no := normOverride{
			paths:       ov.Paths,
			disableSet:  make(map[string]bool, len(ov.Disable)),
			enableSet:   make(map[string]bool, len(ov.Enable)),
			minSeverity: ov.MinSeverity,
		}
		for _, tok := range ov.Disable {
			t := strings.TrimSpace(tok)
			if t == "*" {
				no.disableAll = true
			} else if r, ok := LookupRule(t); ok {
				no.disableSet[r.ID] = true
			} else {
				no.disableSet[strings.ToUpper(t)] = true
			}
		}
		for _, tok := range ov.Enable {
			t := strings.TrimSpace(tok)
			if t == "*" {
				no.enableAll = true
			} else if r, ok := LookupRule(t); ok {
				no.enableSet[r.ID] = true
			} else {
				no.enableSet[strings.ToUpper(t)] = true
			}
		}
		normOvs[i] = no
	}

	out := make([]Diagnostic, 0, len(diags))
	for _, d := range diags {
		candidates := pathMatchCandidates(d.File, cwd)
		disabled := false
		var minSev Severity

		for _, ov := range normOvs {
			if !matchesAnyPathPattern(ov.paths, candidates) {
				continue
			}
			if ov.minSeverity > 0 {
				minSev = ov.minSeverity
			}
			if ov.disableAll || ov.disableSet[d.RuleID] {
				disabled = true
			}
			if ov.enableAll || ov.enableSet[d.RuleID] {
				disabled = false
			}
		}

		if disabled {
			continue
		}
		if minSev > 0 && d.Severity < minSev {
			continue
		}
		out = append(out, d)
	}
	return out
}

func pathMatchCandidates(filePath, cwd string) []string {
	cands := []string{filepath.ToSlash(filePath)}
	if cwd != "" && filepath.IsAbs(filePath) {
		if rel, err := filepath.Rel(cwd, filePath); err == nil && !strings.HasPrefix(rel, "..") {
			cands = append(cands, filepath.ToSlash(rel))
		}
	}
	return cands
}

func matchesAnyPathPattern(patterns, candidates []string) bool {
	for _, pat := range patterns {
		for _, cand := range candidates {
			if config.MatchGlob(pat, cand) {
				return true
			}
		}
	}
	return false
}
