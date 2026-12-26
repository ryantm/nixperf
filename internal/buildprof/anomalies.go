package buildprof

import (
	"fmt"
	"sort"
	"strings"
)

// DocsBaseURL is the published documentation root for nixperf (generated with mmdoc).
const DocsBaseURL = "https://ryantm.github.io/nixperf"

// AnomalyDocURL returns the documentation webpage URL explaining a build runtime anomaly (e.g. BRT001).
func AnomalyDocURL(code string) string {
	return DocsBaseURL + "/anomalies/" + strings.ToLower(strings.TrimSpace(code)) + "/"
}

// BuildAnomalyMeta describes one cataloged build runtime anomaly (BRT001–BRT008).
type BuildAnomalyMeta struct {
	Code        string `json:"code"`
	Severity    string `json:"severity"` // default severity: "high", "medium", "low"
	Title       string `json:"title"`
	Description string `json:"description"`
	DocsURL     string `json:"docs_url"`
}

// BuildAnomaly represents a detected build execution bottleneck in a BuildProfile.
type BuildAnomaly struct {
	Code       string   `json:"code"`
	Severity   string   `json:"severity"` // "high", "medium", "low"
	Title      string   `json:"title"`
	Evidence   string   `json:"evidence"`
	Suggestion string   `json:"suggestion"`
	DocsURL    string   `json:"docs_url,omitempty"`
	DrvPaths   []string `json:"drv_paths,omitempty"`
}

// CatalogAnomalies returns the complete ordered catalog of build runtime anomalies (BRT001–BRT008).
func CatalogAnomalies() []BuildAnomalyMeta {
	items := []BuildAnomalyMeta{
		{
			Code:        "BRT001",
			Severity:    "high",
			Title:       "Serial Critical-Path Bottleneck",
			Description: "A single derivation on the critical path consumes >40% of total build wall time while >50% of available build slots sit idle.",
		},
		{
			Code:        "BRT002",
			Severity:    "high",
			Title:       "Cache-Miss Storm",
			Description: "A high number of standard store/nixpkgs derivations were rebuilt locally instead of being substituted from binary caches.",
		},
		{
			Code:        "BRT003",
			Severity:    "medium",
			Title:       "Single-Phase Dominance",
			Description: "One stdenv phase dominates a heavy build (configurePhase >40%, checkPhase >50%, or fixupPhase >25%).",
		},
		{
			Code:        "BRT004",
			Severity:    "medium",
			Title:       "Substituter / Network Bottleneck",
			Description: "More than 50% of total wall time was spent substituting paths or transferring files over the network.",
		},
		{
			Code:        "BRT005",
			Severity:    "medium",
			Title:       "Eval-vs-Build Ratio Inversion",
			Description: "Nix evaluation took longer than the actual build execution phase.",
		},
		{
			Code:        "BRT006",
			Severity:    "high",
			Title:       "IFD Eval-Build Serialization Stall",
			Description: "Build or substitution work occurred before or interleaved with evaluation waves, serializing evaluation behind builds (Import From Derivation).",
		},
		{
			Code:        "BRT007",
			Severity:    "low",
			Title:       "Uncached Trivial Glue Derivations",
			Description: "Multiple sub-50ms trivial glue derivations (writeText, symlinkJoin, wrappers, scripts) incurred per-derivation build or substituter overhead.",
		},
		{
			Code:        "BRT008",
			Severity:    "medium",
			Title:       "Low Parallelism Utilization",
			Description: "Average build parallelism stayed below 1.5 despite >=4 configured build jobs or multi-core capacity.",
		},
	}
	for i := range items {
		items[i].DocsURL = AnomalyDocURL(items[i].Code)
	}
	return items
}

var commonUpstreamPrefixes = []string{
	"glibc", "gcc", "clang", "llvm", "rustc", "cargo", "go-", "python3", "nodejs",
	"perl", "openssl", "cmake", "meson", "ninja", "coreutils", "binutils", "bash",
	"stdenv", "pkg-config", "gettext", "autoconf", "automake", "bison", "flex",
	"ncurses", "readline", "sqlite", "curl", "git-", "zlib", "zstd", "xz-", "bzip2",
	"icu4c", "boost", "libxml2", "libffi", "gmp-", "mpfr-", "libmpc", "linux-",
	"qtbase", "gtk", "mesa", "ffmpeg", "webkit", "systemd", "util-linux", "gnutar",
	"gnumake", "gnused", "gnugrep", "gawk", "diffutils", "findutils", "patch-",
}

var trivialGluePatterns = []string{
	"writetext", "writeshell", "writescript", "symlinkjoin", "linkfarm",
	"runcommand", "buildenv", "wrapper", "wrap-", "-hook", "-env",
	".json", ".toml", ".yaml", ".yml", ".conf", ".cfg", ".ini", ".txt", ".sh",
	"etc-", "unit-", "service-", "source-", "manifest", "script", "glue",
}

// DetectAnomalies analyzes a BuildProfile and returns all triggered BRT001–BRT008 anomalies.
func DetectAnomalies(p *BuildProfile) []BuildAnomaly {
	if p == nil {
		return nil
	}
	var out []BuildAnomaly

	// BRT001: Serial critical-path bottleneck (>40% wall time while >50% build slots idle).
	// A build with a known count of <= 1 derivation cannot exceed parallelism 1.0, so
	// idle build slots are not actionable there (split/parallelize is BLD005's job).
	if p.WallTimeMs > 0 && len(p.CriticalPath) > 0 && p.IdleSlotFraction > 0.50 && !isSingleDrvBuild(p) {
		var worst CriticalNode
		for _, cn := range p.CriticalPath {
			if cn.DurationMs > worst.DurationMs {
				worst = cn
			}
		}
		shareWall := worst.ShareOfWallPct
		if shareWall == 0 && p.WallTimeMs > 0 {
			shareWall = 100.0 * worst.DurationMs / p.WallTimeMs
		}
		if shareWall > 40.0 && worst.DurationMs > 0 {
			sev := "medium"
			if shareWall >= 60.0 || p.IdleSlotFraction >= 0.70 {
				sev = "high"
			}
			var paths []string
			if worst.DrvPath != "" {
				paths = []string{worst.DrvPath}
			}
			out = append(out, BuildAnomaly{
				Code:     "BRT001",
				Severity: sev,
				Title:    "Serial Critical-Path Bottleneck",
				Evidence: fmt.Sprintf("`%s` consumed %.1f%% of wall time (%.1f ms / %.1f ms) while %.0f%% of build slots sat idle (avg parallelism %.2f)",
					worst.Name, shareWall, worst.DurationMs, p.WallTimeMs, p.IdleSlotFraction*100, p.AvgParallelism),
				Suggestion: fmt.Sprintf("Split `%s` into smaller parallelizable derivations, enable parallel compilation (`enableParallelBuilding = true`), or warm binary cache for it (caching saves %.1f ms on the critical path).",
					worst.Name, worst.WhatIfCachedSavedMs),
				DrvPaths: paths,
			})
		}
	}

	// BRT002: Cache-miss storm (high local rebuild count for standard store/nixpkgs drvs).
	if p.LocalBuildCount > 0 {
		var upstreamRebuilds []string
		for _, d := range p.Derivations {
			if d.Kind == "build" && isLikelyUpstreamPkg(d.Name) {
				upstreamRebuilds = append(upstreamRebuilds, drvIdentifier(d))
			}
		}
		isStorm := (len(upstreamRebuilds) >= 5) ||
			(p.LocalBuildCount >= 10 && p.CacheHitRatePct < 50.0) ||
			(p.LocalBuildCount >= 15 && p.CacheHitRatePct < 70.0)
		if isStorm {
			sev := "medium"
			if len(upstreamRebuilds) >= 10 || p.LocalBuildCount >= 20 {
				sev = "high"
			}
			evidence := fmt.Sprintf("%d derivations built locally vs %d cache hits (cache hit rate %.1f%%)",
				p.LocalBuildCount, p.CacheHitCount, p.CacheHitRatePct)
			if len(upstreamRebuilds) > 0 {
				evidence += fmt.Sprintf("; %d match standard nixpkgs/toolchain packages", len(upstreamRebuilds))
			}
			out = append(out, BuildAnomaly{
				Code:       "BRT002",
				Severity:   sev,
				Title:      "Cache-Miss Storm",
				Evidence:   evidence,
				Suggestion: "Check for global nixpkgs overlays, impure inputs, unfiltered source roots, or unconfigured substituters (`substituters` / `trusted-public-keys`) invalidating upstream caches.",
				DrvPaths:   limitSlice(upstreamRebuilds, 10),
			})
		}
	}

	// BRT003: Single-phase dominance (configurePhase >40%, checkPhase >50%, or fixupPhase >25% of a heavy build).
	{
		type phaseHit struct {
			drv      DrvExecution
			phase    string
			sharePct float64
			durMs    float64
		}
		var hits []phaseHit
		for _, d := range p.Derivations {
			if d.Kind != "build" || d.DurationMs < 200 || len(d.Phases) == 0 {
				continue
			}
			phaseTotals := make(map[string]float64)
			for _, ph := range d.Phases {
				phaseTotals[ph.Name] += ph.DurationMs
			}
			checks := []struct {
				name   string
				thresh float64
			}{
				{"configurePhase", 40.0},
				{"checkPhase", 50.0},
				{"fixupPhase", 25.0},
			}
			for _, chk := range checks {
				if dur := phaseTotals[chk.name]; dur > 0 {
					pct := 100.0 * dur / d.DurationMs
					if pct > chk.thresh {
						hits = append(hits, phaseHit{drv: d, phase: chk.name, sharePct: pct, durMs: dur})
					}
				}
			}
		}
		if len(hits) > 0 {
			sort.Slice(hits, func(i, j int) bool {
				return hits[i].durMs > hits[j].durMs
			})
			top := hits[0]
			sev := "medium"
			if top.sharePct >= 65.0 || top.durMs >= 10000 {
				sev = "high"
			}
			var paths []string
			for _, h := range hits {
				paths = append(paths, drvIdentifier(h.drv))
			}
			suggestion := "Inspect phase work for unnecessary serial steps."
			switch top.phase {
			case "configurePhase":
				suggestion = "Switch CMake projects to `ninja`, disable unneeded configure checks/features, or split configure-heavy monolithic builds."
			case "checkPhase":
				suggestion = "Enable parallel test execution (`enableParallelChecking = true`), split slow integration tests into `passthru.tests`, or disable redundant checks on fast iteration builds."
			case "fixupPhase":
				suggestion = "Disable unneeded fixup hooks (`dontStrip`, `dontPatchELF`, `dontPatchShebangs` where safe) or avoid copying huge unstripped asset trees into `$out`."
			}
			out = append(out, BuildAnomaly{
				Code:     "BRT003",
				Severity: sev,
				Title:    "Single-Phase Dominance",
				Evidence: fmt.Sprintf("`%s` spent %.1f%% (%.1f ms / %.1f ms) in `%s` (%d heavy build(s) flagged)",
					top.drv.Name, top.sharePct, top.durMs, top.drv.DurationMs, top.phase, len(hits)),
				Suggestion: suggestion,
				DrvPaths:   limitSlice(uniqueStrings(paths), 10),
			})
		}
	}

	// BRT004: Substituter / download bottleneck (>50% of wall time in actSubstitute/actFileTransfer).
	if p.WallTimeMs > 0 {
		netWallMs := p.SubstituteWallMs
		if netWallMs <= 0 {
			netWallMs = min(p.TotalSubstituteMs+p.TotalTransferMs, p.WallTimeMs)
		}
		netShare := 100.0 * netWallMs / p.WallTimeMs
		if netShare > 50.0 && netWallMs > 0 {
			sev := "medium"
			if netShare >= 75.0 {
				sev = "high"
			}
			out = append(out, BuildAnomaly{
				Code:     "BRT004",
				Severity: sev,
				Title:    "Substituter / Network Bottleneck",
				Evidence: fmt.Sprintf("Substitutions and file transfers accounted for %.1f%% of wall time (%.1f ms / %.1f ms; %s downloaded across %d cache hits)",
					netShare, netWallMs, p.WallTimeMs, formatBytes(p.DownloadBytes), p.CacheHitCount),
				Suggestion: "Reduce closure download size (split outputs like `dev`/`doc`), verify fast regional mirrors or local cache proxy, and increase `max-substitution-jobs` / `http-connections`.",
			})
		}
	}

	// BRT005: Eval-vs-build ratio inversion (evaluation phase took longer than total build time).
	if p.EvalTimeMs > 0 && p.BuildPhaseWallMs > 0 && p.EvalTimeMs > p.BuildPhaseWallMs {
		ratio := p.EvalTimeMs / p.BuildPhaseWallMs
		sev := "medium"
		if ratio >= 3.0 || p.EvalTimeMs >= 5000 {
			sev = "high"
		}
		out = append(out, BuildAnomaly{
			Code:     "BRT005",
			Severity: sev,
			Title:    "Eval-vs-Build Ratio Inversion",
			Evidence: fmt.Sprintf("Evaluation took %.1f ms vs %.1f ms build phase wall time (%.2fx eval-to-build ratio)",
				p.EvalTimeMs, p.BuildPhaseWallMs, ratio),
			Suggestion: "Profile evaluation with `nixperf profile` to eliminate hot Nix evaluator bottlenecks, repeated `import nixpkgs`, or uncached flake evaluation overhead.",
		})
	}

	// BRT006: IFD eval-build serialization stall (build occurred before/interleaved with eval phases).
	if p.IFDDetected || p.RealiseWaves >= 2 {
		detail := fmt.Sprintf("%d disjoint realise wave(s) detected", p.RealiseWaves)
		if len(p.IFDWaveDetails) > 0 {
			detail = p.IFDWaveDetails[0]
		}
		out = append(out, BuildAnomaly{
			Code:       "BRT006",
			Severity:   "high",
			Title:      "IFD Eval-Build Serialization Stall",
			Evidence:   fmt.Sprintf("Evaluation and build phases interleaved (%s), forcing Nix to block evaluation until intermediate derivations finished building.", detail),
			Suggestion: "Eliminate Import From Derivation (IFD) by committing generated lockfiles/manifests, using pure-Nix parsers (`builtins.fromTOML`/`fromJSON`), or moving codegen to build time.",
		})
	}

	// BRT007: Uncached trivial glue derivations (<50ms writeText/symlinkJoin/script drvs hitting overhead).
	{
		var glueDrvs []string
		var fastLocal []string
		for _, d := range p.Derivations {
			if d.DurationMs > 0 && d.DurationMs < 50.0 {
				if isTrivialGlueName(d.Name) {
					glueDrvs = append(glueDrvs, drvIdentifier(d))
				}
				if d.Kind == "build" {
					fastLocal = append(fastLocal, drvIdentifier(d))
				}
			}
		}
		if len(glueDrvs) >= 3 || len(fastLocal) >= 5 {
			flagged := glueDrvs
			if len(flagged) < 3 {
				flagged = fastLocal
			}
			sev := "low"
			if len(flagged) >= 10 {
				sev = "medium"
			}
			out = append(out, BuildAnomaly{
				Code:     "BRT007",
				Severity: sev,
				Title:    "Uncached Trivial Glue Derivations",
				Evidence: fmt.Sprintf("%d sub-50ms trivial/glue derivations (%d matching writeText/symlinkJoin/wrapper patterns) incurred per-derivation sandbox or substituter round-trip overhead",
					len(flagged), len(glueDrvs)),
				Suggestion: "Consolidate tiny `writeText`/`symlinkJoin`/`runCommand` derivations into fewer composite derivations and set `preferLocalBuild = true; allowSubstitutes = false;` on trivial local glue.",
				DrvPaths:   limitSlice(uniqueStrings(flagged), 10),
			})
		}
	}

	// BRT008: Low parallelism utilization (AvgParallelism < 1.5 on multi-drv build with MaxJobs >= 4 or long single-threaded build).
	{
		slots := p.MaxJobs
		if slots <= 0 {
			slots = p.Cores
		}
		multiDrvLowPar := p.TotalDrvs >= 2 && slots >= 4 && p.AvgParallelism < 1.5 && p.BuildPhaseWallMs > 0
		longSerialBuild := p.LocalBuildCount >= 1 && slots >= 4 && p.AvgParallelism < 1.5 && p.BuildPhaseWallMs >= 1000
		if multiDrvLowPar || longSerialBuild {
			sev := "medium"
			if slots >= 8 && p.AvgParallelism < 1.2 {
				sev = "high"
			}
			out = append(out, BuildAnomaly{
				Code:     "BRT008",
				Severity: sev,
				Title:    "Low Parallelism Utilization",
				Evidence: fmt.Sprintf("Average parallelism was %.2f (peak %d) across %d derivation(s) with %d configured build slots (core efficiency %.1f%%)",
					p.AvgParallelism, p.MaxParallelism, p.TotalDrvs, slots, p.CoreEfficiencyPct),
				Suggestion: "Check for unnecessary serial dependencies in the `.drv` DAG, verify `enableParallelBuilding = true` on heavy builds, and tune `--max-jobs` / `--cores` to match workload concurrency.",
			})
		}
	}

	for i := range out {
		if out[i].DocsURL == "" && out[i].Code != "" {
			out[i].DocsURL = AnomalyDocURL(out[i].Code)
		}
	}
	return out
}

func isLikelyUpstreamPkg(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, pref := range commonUpstreamPrefixes {
		if strings.HasPrefix(lower, pref) || strings.Contains(lower, "-"+pref) {
			return true
		}
	}
	return false
}

func isTrivialGlueName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, pat := range trivialGluePatterns {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

func drvIdentifier(d DrvExecution) string {
	if d.DrvPath != "" {
		return d.DrvPath
	}
	if d.StorePath != "" {
		return d.StorePath
	}
	return d.Name
}

func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func limitSlice(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

func formatBytes(b int64) string {
	switch {
	case b >= 1024*1024*1024:
		return fmt.Sprintf("%.2f GiB", float64(b)/(1024*1024*1024))
	case b >= 1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1024*1024))
	case b >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(b)/1024)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// isSingleDrvBuild reports whether the profile is known to contain at most one
// derivation (TotalDrvs, falling back to len(Derivations) when TotalDrvs is unset).
// Profiles with no derivation information at all are NOT treated as single-drv.
func isSingleDrvBuild(p *BuildProfile) bool {
	n := p.TotalDrvs
	if n == 0 {
		n = len(p.Derivations)
	}
	if n == 0 {
		return false
	}
	return n <= 1
}
