package closure

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ryantm/nixperf/internal/report"
)

// BuildRuleMeta describes one static `.drv` build-plan audit rule (`BLD001`–`BLD014`).
type BuildRuleMeta struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Severity    string `json:"severity"` // "error", "warning", "info"
	Category    string `json:"category"` // "caching", "parallelism", "toolchain", "phases", "ecosystem"
	AutoFixable bool   `json:"auto_fixable"`
	Description string `json:"description"`
}

// BuildFinding represents a single build-plan inefficiency detected on a derivation.
type BuildFinding struct {
	RuleID      string   `json:"rule_id"`
	Severity    string   `json:"severity"`
	Category    string   `json:"category"`
	DrvPath     string   `json:"drv_path"`
	DrvName     string   `json:"drv_name"`
	Pname       string   `json:"pname,omitempty"`
	Message     string   `json:"message"`
	Suggestion  string   `json:"suggestion"`
	Evidence    string   `json:"evidence,omitempty"`
	AutoFixable bool     `json:"auto_fixable"`
	FixKind     string   `json:"fix_kind,omitempty"` // e.g. "enable_parallel_building", "enable_parallel_checking", "stdenv_nocc", "clean_source", "prefer_local_build", "allow_substitutes", "dont_configure", "dont_build", "add_ninja"
	ImpactDrvs  int      `json:"impact_drvs"`        // reverse-reachable downstream drvs affected
	SrcPaths    []string `json:"src_paths,omitempty"`
}

// PlanAuditOptions configures static `.drv` build-plan auditing.
// Passing the zero value PlanAuditOptions{} applies DefaultPlanAuditOptions()
// (TopN: 30, InspectStore: true, IncludeInfo: true).
//
// Truncation semantics: TopN == 0 (with other fields set) keeps the historical
// default of 30; TopN < 0 or NoTruncate == true returns ALL findings, which lets
// callers (e.g. source trace-back) prioritize local user/overlay findings before
// applying their own TopN cut.
type PlanAuditOptions struct {
	TopN         int  // default 30; negative = unlimited
	InspectStore bool // default true: inspect readable local inputSrcs dirs for .git/node_modules/target/README bloat
	IncludeInfo  bool // default true
	NoTruncate   bool // return every finding regardless of TopN
}

// DefaultPlanAuditOptions returns the default options for AuditPlan.
func DefaultPlanAuditOptions() PlanAuditOptions {
	return PlanAuditOptions{
		TopN:         30,
		InspectStore: true,
		IncludeInfo:  true,
	}
}

// PlanAuditReport summarizes all static build-plan inefficiencies found across a DrvGraph.
type PlanAuditReport struct {
	TotalDrvs     int            `json:"total_drvs"`
	AuditedDrvs   int            `json:"audited_drvs"`
	TotalFindings int            `json:"total_findings"`
	AutoFixable   int            `json:"auto_fixable"`
	ByRule        map[string]int `json:"by_rule"`
	BySeverity    map[string]int `json:"by_severity"`
	Findings      []BuildFinding `json:"findings"`
}

var buildRuleCatalog = []BuildRuleMeta{
	{
		ID:          "BLD001",
		Slug:        "unfiltered-repo-src",
		Title:       "Unfiltered Repo-Root Source",
		Severity:    "warning",
		Category:    "caching",
		AutoFixable: true,
		Description: "Derivation src or inputSrcs points to a readable directory containing cache-busting artifacts (.git, node_modules, target, result, .github, README.md) or >500 files / >10 MiB alongside build files.",
	},
	{
		ID:          "BLD002",
		Slug:        "high-fanin-single-output",
		Title:       "High-Fan-In Single-Output Derivation",
		Severity:    "info",
		Category:    "caching",
		AutoFixable: false,
		Description: "High-fan-in derivation (ImpactDrvs >= 20, non-trivial, non-FOD) declares only a single [\"out\"] output instead of splitting dev/doc/man/bin outputs.",
	},
	{
		ID:          "BLD003",
		Slug:        "local-build-substitutes-mismatch",
		Title:       "Local Build / Substitutes Mismatch",
		Severity:    "warning",
		Category:    "caching",
		AutoFixable: true,
		Description: "Heavy compilation derivation disables substitutes or forces preferLocalBuild, OR trivial glue derivation lacks preferLocalBuild/allowSubstitutes=false.",
	},
	{
		ID:          "BLD004",
		Slug:        "runtime-closure-env-bloat",
		Title:       "Runtime Closure & Environment Bloat",
		Severity:    "warning",
		Category:    "caching",
		AutoFixable: false,
		Description: "Derivation env exceeds 64 KiB or propagates heavy compiler/dev toolchains in propagatedBuildInputs without disallowedReferences.",
	},
	{
		ID:          "BLD005",
		Slug:        "missing-parallel-building",
		Title:       "Missing enableParallelBuilding",
		Severity:    "warning",
		Category:    "parallelism",
		AutoFixable: true,
		Description: "Derivation uses make/cmake/autoconf/meson with enableParallelBuilding unset (not explicitly disabled) and dontBuild unset.",
	},
	{
		ID:          "BLD006",
		Slug:        "unnecessary-cc-stdenv",
		Title:       "Unnecessary Full stdenv Instead of stdenvNoCC",
		Severity:    "warning",
		Category:    "toolchain",
		AutoFixable: true,
		Description: "Derivation pulls full C/C++ stdenv despite dontBuild=1 and no compiler usage in phases or inputs.",
	},
	{
		ID:          "BLD007",
		Slug:        "unnecessary-stdenv-phases",
		Title:       "Unnecessary stdenv Phases",
		Severity:    "info",
		Category:    "phases",
		AutoFixable: true,
		Description: "Prebuilt/script/asset derivation with installPhase only and no build tools is missing dontConfigure or dontBuild.",
	},
	{
		ID:          "BLD008",
		Slug:        "serial-check-phase",
		Title:       "Serial checkPhase on Critical Path",
		Severity:    "info",
		Category:    "parallelism",
		AutoFixable: true,
		Description: "Derivation sets doCheck=1 on a make/cmake/meson/pytest/cargo build without setting enableParallelChecking.",
	},
	{
		ID:          "BLD009",
		Slug:        "heavy-native-build-inputs",
		Title:       "Heavyweight nativeBuildInputs Bloat",
		Severity:    "warning",
		Category:    "toolchain",
		AutoFixable: false,
		Description: "nativeBuildInputs pulls bloated metapackages (python3Full, gitFull, texlive-combined-full, pandoc) or build-only tools (cmake, pkg-config, meson, ninja, autoconf, automake) are placed in buildInputs.",
	},
	{
		ID:          "BLD010",
		Slug:        "slow-single-threaded-compression",
		Title:       "Slow Single-Threaded Compression",
		Severity:    "info",
		Category:    "phases",
		AutoFixable: false,
		Description: "Build/install/unpack phase invokes single-threaded gzip/xz/bzip2 compression without pigz, zstd, pxz, or multi-threading flags (-T0).",
	},
	{
		ID:          "BLD011",
		Slug:        "cmake-without-ninja",
		Title:       "cmake Without ninja",
		Severity:    "warning",
		Category:    "ecosystem",
		AutoFixable: true,
		Description: "cmake is present in nativeBuildInputs without ninja, falling back to slower recursive GNU Make generation.",
	},
	{
		ID:          "BLD012",
		Slug:        "go-build-plan-inefficiency",
		Title:       "Go Build Plan Inefficiency",
		Severity:    "info",
		Category:    "ecosystem",
		AutoFixable: false,
		Description: "buildGoModule derivation omits subPackages (building ./...) or leaves CGO enabled without C dependencies in buildInputs.",
	},
	{
		ID:          "BLD013",
		Slug:        "rust-build-plan-inefficiency",
		Title:       "Rust Build Plan Inefficiency",
		Severity:    "info",
		Category:    "ecosystem",
		AutoFixable: false,
		Description: "buildRustPackage derivation enables expensive full LTO/debug-info in release profile or lacks cargoDeps vendor separation.",
	},
	{
		ID:          "BLD014",
		Slug:        "monolithic-multi-toolchain-drv",
		Title:       "Monolithic Multi-Toolchain Derivation",
		Severity:    "info",
		Category:    "ecosystem",
		AutoFixable: false,
		Description: "Single derivation pulls 3 or more heavy unrelated language toolchains (e.g. nodejs, rustc, go, python, jdk, ghc) instead of splitting cached sub-derivations.",
	},
}

var buildRuleByID = func() map[string]BuildRuleMeta {
	m := make(map[string]BuildRuleMeta, len(buildRuleCatalog))
	for _, r := range buildRuleCatalog {
		m[r.ID] = r
	}
	return m
}()

// CatalogBuildRules returns metadata for all 14 static build-plan audit rules (`BLD001`–`BLD014`).
func CatalogBuildRules() []BuildRuleMeta {
	out := make([]BuildRuleMeta, len(buildRuleCatalog))
	copy(out, buildRuleCatalog)
	return out
}

// AuditPlan analyzes a parsed DrvGraph statically (without running any builds) and reports
// build-time, parallelism, toolchain, and cache-busting pathologies (`BLD001`–`BLD014`).
func AuditPlan(g *DrvGraph, opts PlanAuditOptions) *PlanAuditReport {
	if opts == (PlanAuditOptions{}) {
		opts = DefaultPlanAuditOptions()
	}
	unlimited := opts.NoTruncate || opts.TopN < 0
	if opts.TopN == 0 {
		opts.TopN = 30
	}

	rep := &PlanAuditReport{
		ByRule:     make(map[string]int),
		BySeverity: make(map[string]int),
		Findings:   []BuildFinding{},
	}
	if g == nil || len(g.Nodes) == 0 {
		return rep
	}

	nodePaths := sortedNodePaths(g)
	rep.TotalDrvs = len(nodePaths)

	impact := computeImpactCounts(g, nodePaths)
	srcCache := make(map[string]srcDirAudit)

	var allFindings []BuildFinding

	for _, drvPath := range nodePaths {
		drv := g.Nodes[drvPath]
		if drv == nil {
			continue
		}
		rep.AuditedDrvs++
		attrs := parseDrvAttrs(drv)
		imp := impact[drvPath]

		if opts.InspectStore {
			attrs.srcMakefile = srcRootMakefile(attrs, srcCache)
			if f, ok := checkBLD001(drv, attrs, imp, srcCache); ok {
				allFindings = append(allFindings, f)
			}
		}
		if f, ok := checkBLD002(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD003(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD004(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD005(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD006(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD007(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD008(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD009(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD010(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD011(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD012(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD013(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
		if f, ok := checkBLD014(drv, attrs, imp); ok {
			allFindings = append(allFindings, f)
		}
	}

	filtered := make([]BuildFinding, 0, len(allFindings))
	for _, f := range allFindings {
		if !opts.IncludeInfo && f.Severity == "info" {
			continue
		}
		filtered = append(filtered, f)
	}

	sort.Slice(filtered, func(i, j int) bool {
		si, sj := severityRank(filtered[i].Severity), severityRank(filtered[j].Severity)
		if si != sj {
			return si > sj
		}
		if filtered[i].ImpactDrvs != filtered[j].ImpactDrvs {
			return filtered[i].ImpactDrvs > filtered[j].ImpactDrvs
		}
		if filtered[i].AutoFixable != filtered[j].AutoFixable {
			return filtered[i].AutoFixable
		}
		if filtered[i].RuleID != filtered[j].RuleID {
			return filtered[i].RuleID < filtered[j].RuleID
		}
		return filtered[i].DrvPath < filtered[j].DrvPath
	})

	rep.TotalFindings = len(filtered)
	for _, f := range filtered {
		rep.ByRule[f.RuleID]++
		rep.BySeverity[f.Severity]++
		if f.AutoFixable {
			rep.AutoFixable++
		}
	}

	if !unlimited && opts.TopN > 0 && len(filtered) > opts.TopN {
		filtered = filtered[:opts.TopN]
	}
	rep.Findings = filtered
	return rep
}

func severityRank(sev string) int {
	switch sev {
	case "error":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	default:
		return 0
	}
}

// computeImpactCounts computes exact reverse-reachable downstream derivation counts
// (excluding self) using integer-indexed stamp BFS for millisecond performance on large DAGs.
func computeImpactCounts(g *DrvGraph, nodePaths []string) map[string]int {
	n := len(nodePaths)
	idx := make(map[string]int, n)
	for i, p := range nodePaths {
		idx[p] = i
	}
	rev := make([][]int, n)
	for i, p := range nodePaths {
		drv := g.Nodes[p]
		if drv == nil {
			continue
		}
		for dep := range drv.InputDrvs {
			if j, ok := idx[dep]; ok {
				rev[j] = append(rev[j], i)
			}
		}
	}

	impact := make(map[string]int, n)
	visited := make([]int, n)
	queue := make([]int, 0, 64)
	stamp := 0

	for i, p := range nodePaths {
		if len(rev[i]) == 0 {
			impact[p] = 0
			continue
		}
		stamp++
		visited[i] = stamp
		queue = queue[:0]
		queue = append(queue, i)
		count := 0
		for head := 0; head < len(queue); head++ {
			cur := queue[head]
			for _, parent := range rev[cur] {
				if visited[parent] != stamp {
					visited[parent] = stamp
					queue = append(queue, parent)
					count++
				}
			}
		}
		impact[p] = count
	}
	return impact
}

// drvAttrs provides unified access to both classic ATerm env vars and `__structuredAttrs` (`__json`).
type drvAttrs struct {
	env        map[string]string
	structured map[string]any
	nestedEnv  map[string]any
	envBytes   int
	pname      string
	// srcMakefile is the root Makefile/GNUmakefile/makefile name found in a readable
	// local `src` directory (only populated when PlanAuditOptions.InspectStore is enabled).
	srcMakefile string
}

func parseDrvAttrs(d *Derivation) *drvAttrs {
	a := &drvAttrs{
		env: d.Env,
	}
	for k, v := range d.Env {
		a.envBytes += len(k) + len(v)
	}
	if rawJSON, ok := d.Env["__json"]; ok && len(rawJSON) > 1 && rawJSON[0] == '{' {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(rawJSON), &parsed); err == nil {
			a.structured = parsed
			if sub, ok := parsed["env"].(map[string]any); ok {
				a.nestedEnv = sub
			}
		}
	}
	a.pname, _ = a.str("pname")
	return a
}

func (a *drvAttrs) has(key string) bool {
	if _, ok := a.env[key]; ok {
		return true
	}
	if a.structured != nil {
		if _, ok := a.structured[key]; ok {
			return true
		}
	}
	if a.nestedEnv != nil {
		if _, ok := a.nestedEnv[key]; ok {
			return true
		}
	}
	return false
}

func (a *drvAttrs) str(key string) (string, bool) {
	if v, ok := a.env[key]; ok {
		return v, true
	}
	if a.structured != nil {
		if raw, ok := a.structured[key]; ok {
			return anyToString(raw), true
		}
	}
	if a.nestedEnv != nil {
		if raw, ok := a.nestedEnv[key]; ok {
			return anyToString(raw), true
		}
	}
	return "", false
}

func anyToString(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case bool:
		if v {
			return "1"
		}
		return ""
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			s := anyToString(item)
			if s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func (a *drvAttrs) boolVal(key string) (val bool, present bool) {
	if v, ok := a.env[key]; ok {
		return parseNixBool(v), true
	}
	if a.structured != nil {
		if raw, ok := a.structured[key]; ok {
			switch t := raw.(type) {
			case bool:
				return t, true
			case string:
				return parseNixBool(t), true
			case float64:
				return t != 0, true
			default:
				return false, true
			}
		}
	}
	if a.nestedEnv != nil {
		if raw, ok := a.nestedEnv[key]; ok {
			switch t := raw.(type) {
			case bool:
				return t, true
			case string:
				return parseNixBool(t), true
			}
		}
	}
	return false, false
}

func parseNixBool(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	return s == "1" || s == "true" || s == "yes"
}

func (a *drvAttrs) listVal(key string) []string {
	if v, ok := a.env[key]; ok {
		return strings.Fields(v)
	}
	if a.structured != nil {
		if raw, ok := a.structured[key]; ok {
			switch t := raw.(type) {
			case []any:
				out := make([]string, 0, len(t))
				for _, item := range t {
					s := anyToString(item)
					if s != "" {
						out = append(out, s)
					}
				}
				return out
			case string:
				return strings.Fields(t)
			}
		}
	}
	return nil
}

func newFinding(ruleID string, drv *Derivation, attrs *drvAttrs, impact int, msg, suggestion, evidence, fixKind string, srcPaths []string) BuildFinding {
	meta := buildRuleByID[ruleID]
	return BuildFinding{
		RuleID:      meta.ID,
		Severity:    meta.Severity,
		Category:    meta.Category,
		DrvPath:     drv.Path,
		DrvName:     drv.ShortName(),
		Pname:       attrs.pname,
		Message:     msg,
		Suggestion:  suggestion,
		Evidence:    evidence,
		AutoFixable: meta.AutoFixable,
		FixKind:     fixKind,
		ImpactDrvs:  impact,
		SrcPaths:    srcPaths,
	}
}

// --- Rule BLD001: Unfiltered Repo-Root Source ---

const (
	bld001MaxWalkEntries = 1500
	bld001FileCountLimit = 500
	bld001ByteSizeLimit  = 10 * 1024 * 1024 // 10 MiB
)

type srcDirAudit struct {
	checked         bool
	isDir           bool
	artifacts       []string
	hasBuildFiles   bool
	fileCount       int
	totalBytes      int64
	truncatedWalk   bool
	triggersBloat   bool
	triggersArtList bool
	rootMakefile    string   // "Makefile" / "GNUmakefile" / "makefile" present at src root
	docFiles        []string // documentation entries (README*, *.md, docs/, doc/) at src root
}

// rootMakefileNames lists GNU make's default makefile lookup order.
var rootMakefileNames = []string{"GNUmakefile", "makefile", "Makefile"}

// srcRootMakefile returns the default GNU make makefile name present at the root of a
// readable local `src` directory ("" when src is absent, unreadable, or not a directory).
func srcRootMakefile(attrs *drvAttrs, cache map[string]srcDirAudit) string {
	src, ok := attrs.str("src")
	if !ok || src == "" || strings.ContainsAny(src, " \t\n") {
		return ""
	}
	st := auditSrcDir(src, cache)
	if !st.isDir {
		return ""
	}
	return st.rootMakefile
}

func isDocEntry(name string, isDir bool) bool {
	lower := strings.ToLower(name)
	if isDir {
		return lower == "docs" || lower == "doc"
	}
	return strings.HasPrefix(lower, "readme") || strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".rst")
}

var cacheBustingDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"target":       true,
	".github":      true,
	".direnv":      true,
}

var cacheBustingFiles = map[string]bool{
	"README.md":  true,
	"readme.md":  true,
	"README.rst": true,
	"README.txt": true,
	"result":     true,
}

var buildMarkerFiles = map[string]bool{
	"Makefile":       true,
	"GNUmakefile":    true,
	"CMakeLists.txt": true,
	"meson.build":    true,
	"configure.ac":   true,
	"configure":      true,
	"Cargo.toml":     true,
	"go.mod":         true,
	"package.json":   true,
	"pyproject.toml": true,
	"setup.py":       true,
	"flake.nix":      true,
	"default.nix":    true,
	"build.zig":      true,
	"BUILD":          true,
	"BUILD.bazel":    true,
	"pom.xml":        true,
	"build.gradle":   true,
}

func auditSrcDir(dir string, cache map[string]srcDirAudit) srcDirAudit {
	if cached, ok := cache[dir]; ok {
		return cached
	}
	res := srcDirAudit{checked: true}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		cache[dir] = res
		return res
	}
	res.isDir = true

	artifactSet := make(map[string]bool)

	// Fast top-level inspection catches repo-root artifacts even before walking subtrees.
	entries, err := os.ReadDir(dir)
	if err == nil {
		present := make(map[string]bool, len(entries))
		for _, ent := range entries {
			name := ent.Name()
			if !ent.IsDir() {
				present[name] = true
			}
			if isDocEntry(name, ent.IsDir()) {
				docName := name
				if ent.IsDir() {
					docName += "/"
				}
				res.docFiles = append(res.docFiles, docName)
			}
			if cacheBustingDirs[name] && ent.IsDir() {
				artifactSet[name] = true
			}
			if cacheBustingFiles[name] || strings.HasPrefix(name, "result-") {
				artifactSet[name] = true
			}
			if buildMarkerFiles[name] || strings.HasSuffix(name, ".cabal") || strings.HasSuffix(name, ".csproj") {
				res.hasBuildFiles = true
			}
		}
		for _, mk := range rootMakefileNames {
			if present[mk] {
				res.rootMakefile = mk
				break
			}
		}
		sort.Strings(res.docFiles)
	}

	// Bounded walk to measure file count/size and catch nested cache-busting artifacts (skipping inside .git/node_modules/target).
	visited := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == dir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if cacheBustingDirs[name] {
				artifactSet[name] = true
				return filepath.SkipDir
			}
			visited++
			if visited > bld001MaxWalkEntries {
				res.truncatedWalk = true
				return fs.SkipAll
			}
			return nil
		}
		if name == "result" || strings.HasPrefix(name, "result-") {
			artifactSet[name] = true
		}
		if buildMarkerFiles[name] || strings.HasSuffix(name, ".cabal") {
			res.hasBuildFiles = true
		}
		visited++
		res.fileCount++
		if fi, err := d.Info(); err == nil {
			res.totalBytes += fi.Size()
		}
		if visited > bld001MaxWalkEntries {
			res.truncatedWalk = true
			return fs.SkipAll
		}
		return nil
	})

	if len(artifactSet) > 0 {
		res.artifacts = make([]string, 0, len(artifactSet))
		for a := range artifactSet {
			res.artifacts = append(res.artifacts, a)
		}
		sort.Strings(res.artifacts)
		res.triggersArtList = true
	}
	if res.hasBuildFiles && (res.fileCount > bld001FileCountLimit || res.totalBytes > bld001ByteSizeLimit || res.truncatedWalk) {
		res.triggersBloat = true
	}

	cache[dir] = res
	return res
}

func checkBLD001(drv *Derivation, attrs *drvAttrs, impact int, cache map[string]srcDirAudit) (BuildFinding, bool) {
	if drv.IsFixedOutput() {
		return BuildFinding{}, false
	}

	candSet := make(map[string]bool)
	if src, ok := attrs.str("src"); ok && src != "" && !strings.ContainsAny(src, " \t\n") {
		candSet[src] = true
	}
	for _, s := range drv.InputSrcs {
		if s != "" {
			candSet[s] = true
		}
	}
	if len(candSet) == 0 {
		return BuildFinding{}, false
	}

	cands := make([]string, 0, len(candSet))
	for c := range candSet {
		cands = append(cands, c)
	}
	sort.Strings(cands)

	var badPaths []string
	var evParts []string
	docSet := make(map[string]bool)
	for _, p := range cands {
		st := auditSrcDir(p, cache)
		if !st.isDir || (!st.triggersArtList && !st.triggersBloat) {
			continue
		}
		badPaths = append(badPaths, p)
		for _, d := range st.docFiles {
			docSet[d] = true
		}
		var reasons []string
		if st.triggersArtList {
			reasons = append(reasons, "artifacts=["+strings.Join(st.artifacts, ", ")+"]")
		}
		if st.triggersBloat {
			suffix := ""
			if st.truncatedWalk {
				suffix = "+"
			}
			reasons = append(reasons, fmt.Sprintf("%d%s files (%s) alongside build files", st.fileCount, suffix, humanBytes(st.totalBytes)))
		}
		evParts = append(evParts, fmt.Sprintf("%s: %s", StoreBasename(p), strings.Join(reasons, "; ")))
	}
	if len(badPaths) == 0 {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Unfiltered source directory copied into derivation %q (%s) causes unnecessary cache invalidations",
		drv.ShortName(), strings.Join(evParts, "; "))
	sugg := "Filter src with lib.cleanSource ./. or lib.fileset.toSource to exclude .git, build artifacts, and documentation files."
	if len(docSet) > 0 {
		docs := make([]string, 0, len(docSet))
		for d := range docSet {
			docs = append(docs, d)
		}
		sort.Strings(docs)
		msg += fmt.Sprintf("; documentation files [%s] are part of the source hash", strings.Join(docs, ", "))
		sugg = "Use lib.fileset.toSource { root = ./.; fileset = lib.fileset.unions [ ./src ./Makefile ]; } (or lib.fileset.difference ./. (lib.fileset.unions [ ./README.md ./docs ])) so documentation edits do not change the .drv hash. " +
			"Note: lib.cleanSource ./. only strips .git, result* symlinks, and editor/VCS files; it does NOT remove README.md or docs/ [" + strings.Join(docs, ", ") + "]."
	}
	return newFinding("BLD001", drv, attrs, impact, msg, sugg, strings.Join(evParts, "; "), "clean_source", badPaths), true
}

// --- Rule BLD002: High-Fan-In Single-Output Derivation ---

func checkBLD002(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if impact < 20 {
		return BuildFinding{}, false
	}
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) || isTrivialDrv(drv, attrs) || isToolchainMetaDrv(drv) {
		return BuildFinding{}, false
	}
	if len(drv.Outputs) != 1 || drv.Outputs[0].Name != "out" {
		return BuildFinding{}, false
	}
	// Prebuilt-binary / asset wrappers (dontBuild = true, or stdenvNoCC) compile no
	// C/C++ code, so they have no headers/docs/man pages to split into dev/doc/man.
	if dontBuild, _ := attrs.boolVal("dontBuild"); dontBuild {
		return BuildFinding{}, false
	}
	if usesNoCCStdenv(attrs) {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("High-fan-in derivation %q (%d downstream derivations) exposes only a single [\"out\"] output", drv.ShortName(), impact)
	sugg := "Split into multiple outputs (e.g. outputs = [ \"out\" \"dev\" \"doc\" \"man\" ]) so downstream builds avoid pulling headers/docs and reduce rebuild cascades."
	ev := fmt.Sprintf("impact_drvs=%d, outputs=[out]", impact)
	return newFinding("BLD002", drv, attrs, impact, msg, sugg, ev, "", nil), true
}

// --- Rule BLD003: Local Build / Substitutes Mismatch ---

func checkBLD003(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}

	allowSubVal, allowSubPresent := attrs.boolVal("allowSubstitutes")
	preferLocalVal, _ := attrs.boolVal("preferLocalBuild")
	substitutesDisabled := allowSubPresent && !allowSubVal

	// Direction 1: heavy build derivation blocking substitutes or forcing local build.
	if isHeavyBuildDrv(drv, attrs) {
		if substitutesDisabled || preferLocalVal {
			var flags []string
			if substitutesDisabled {
				flags = append(flags, "allowSubstitutes=false")
			}
			if preferLocalVal {
				flags = append(flags, "preferLocalBuild=true")
			}
			msg := fmt.Sprintf("Heavy build derivation %q sets %s, preventing binary cache reuse", drv.ShortName(), strings.Join(flags, ", "))
			sugg := "Remove allowSubstitutes = false and preferLocalBuild = true from expensive compiled derivations so binary caches and remote builders can substitute them."
			ev := fmt.Sprintf("heavy_build=true, %s", strings.Join(flags, ", "))
			return newFinding("BLD003", drv, attrs, impact, msg, sugg, ev, "allow_substitutes", nil), true
		}
		return BuildFinding{}, false
	}

	// Direction 2: trivial tiny glue derivation missing preferLocalBuild / allowSubstitutes=false.
	if isTrivialGlueDrv(drv, attrs) && !preferLocalVal && !substitutesDisabled {
		msg := fmt.Sprintf("Trivial glue derivation %q has neither preferLocalBuild = true nor allowSubstitutes = false, causing unnecessary cache queries", drv.ShortName())
		sugg := "Add preferLocalBuild = true; allowSubstitutes = false; so Nix builds tiny text/symlink/wrapper derivations locally without substituter round-trips."
		ev := "trivial_glue=true, preferLocalBuild=unset, allowSubstitutes=default(true)"
		return newFinding("BLD003", drv, attrs, impact, msg, sugg, ev, "prefer_local_build", nil), true
	}

	return BuildFinding{}, false
}

// --- Rule BLD004: Runtime Closure & Environment Bloat ---

const bld004EnvBloatThreshold = 64 * 1024 // 64 KiB

func checkBLD004(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	var reasons []string

	if attrs.envBytes >= bld004EnvBloatThreshold {
		reasons = append(reasons, fmt.Sprintf("drv.env=%s (>= 64 KiB)", humanBytes(int64(attrs.envBytes))))
	}

	if !isToolchainMetaDrv(drv) && !isAggregateEnvDrv(drv, attrs) {
		propInputs := attrs.listVal("propagatedBuildInputs")
		disallowedRefs := attrs.listVal("disallowedReferences")
		disallowedReqs := attrs.listVal("disallowedRequisites")
		if len(propInputs) > 0 && len(disallowedRefs) == 0 && len(disallowedReqs) == 0 {
			var heavyProp []string
			for _, p := range propInputs {
				base := strings.ToLower(StoreBasename(p))
				if isHeavyDevToolPkg(base) {
					heavyProp = append(heavyProp, StoreBasename(p))
				}
			}
			if len(heavyProp) > 0 {
				sort.Strings(heavyProp)
				reasons = append(reasons, fmt.Sprintf("heavy propagatedBuildInputs=[%s] without disallowedReferences", strings.Join(heavyProp, ", ")))
			}
		}
	}

	if len(reasons) == 0 {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Derivation %q has runtime closure or ATerm environment bloat (%s)", drv.ShortName(), strings.Join(reasons, "; "))
	sugg := "Move large inline payloads into store files (builtins.toFile/writeText), move build-only compilers out of propagatedBuildInputs into nativeBuildInputs, or guard runtime closures with disallowedReferences."
	return newFinding("BLD004", drv, attrs, impact, msg, sugg, strings.Join(reasons, "; "), "", nil), true
}

// --- Rule BLD005: Missing enableParallelBuilding ---

func checkBLD005(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}
	if dontBuild, _ := attrs.boolVal("dontBuild"); dontBuild {
		return BuildFinding{}, false
	}
	if bc, _ := attrs.str("buildCommand"); strings.TrimSpace(bc) != "" {
		return BuildFinding{}, false
	}
	// buildRustPackage (cargoDeps/cargoVendorDir): cargoBuildHook already passes
	// -j $NIX_BUILD_CORES, and cmake/make in nativeBuildInputs only serve Cargo
	// build.rs scripts (cmakeConfigurePhase never runs), so enableParallelBuilding
	// is irrelevant.
	if isCargoVendoredRustDrv(attrs) {
		return BuildFinding{}, false
	}
	// Distinguish key-absent from explicit false (`""` / `"0"` / `false`).
	if attrs.has("enableParallelBuilding") {
		return BuildFinding{}, false
	}

	buildPhase, _ := attrs.str("buildPhase")
	if hasManualParallelFlag(buildPhase) {
		return BuildFinding{}, false
	}

	tool := detectParallelBuildSystem(drv, attrs)
	implicit := ""
	if tool == "" && implicitMakefileBuild(drv, attrs) {
		tool = "make"
		implicit = attrs.srcMakefile
	}
	if tool == "" {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Derivation %q uses %s with enableParallelBuilding unset, forcing single-core builds", drv.ShortName(), tool)
	sugg := "Set enableParallelBuilding = true; so Nix passes -j$NIX_BUILD_CORES to the build tool."
	ev := fmt.Sprintf("build_system=%s, enableParallelBuilding=unset", tool)
	if implicit != "" {
		msg = fmt.Sprintf("Derivation %q runs stdenv's default buildPhase (implicit make via src/%s) with enableParallelBuilding unset, forcing single-core builds", drv.ShortName(), implicit)
		ev = fmt.Sprintf("build_system=make (implicit, src/%s), enableParallelBuilding=unset", implicit)
	}
	return newFinding("BLD005", drv, attrs, impact, msg, sugg, ev, "enable_parallel_building", nil), true
}

// --- Rule BLD006: Unnecessary Full stdenv Instead of stdenvNoCC ---

func checkBLD006(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) || isToolchainMetaDrv(drv) {
		return BuildFinding{}, false
	}
	if dontBuild, _ := attrs.boolVal("dontBuild"); !dontBuild {
		return BuildFinding{}, false
	}
	if !usesFullCCStdenv(drv, attrs) {
		return BuildFinding{}, false
	}
	if hasCompilerOrCompiledToolUsage(drv, attrs) {
		return BuildFinding{}, false
	}

	stdenvPath, _ := attrs.str("stdenv")
	ev := "dontBuild=1, full CC stdenv"
	if stdenvPath != "" {
		ev = fmt.Sprintf("dontBuild=1, stdenv=%s", StoreBasename(stdenvPath))
	}
	msg := fmt.Sprintf("Derivation %q pulls full C/C++ stdenv despite dontBuild = true and no compiler usage", drv.ShortName())
	sugg := "Switch from stdenv.mkDerivation to stdenvNoCC.mkDerivation to drop the C/C++ compiler toolchain from build inputs and avoid toolchain-triggered rebuilds."
	return newFinding("BLD006", drv, attrs, impact, msg, sugg, ev, "stdenv_nocc", nil), true
}

// --- Rule BLD007: Unnecessary stdenv Phases ---

func checkBLD007(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) || isToolchainMetaDrv(drv) {
		return BuildFinding{}, false
	}
	if stdenvPath, ok := attrs.str("stdenv"); !ok || stdenvPath == "" {
		return BuildFinding{}, false
	}
	if bc, _ := attrs.str("buildCommand"); strings.TrimSpace(bc) != "" {
		return BuildFinding{}, false
	}
	installPhase, _ := attrs.str("installPhase")
	if strings.TrimSpace(installPhase) == "" {
		return BuildFinding{}, false
	}
	// If the derivation defines configure/build phases or build flags, it's not an install-only wrapper.
	for _, k := range []string{"configurePhase", "buildPhase", "configureFlags", "cmakeFlags", "mesonFlags", "makeFlags", "buildFlags", "preBuild", "postBuild", "preConfigure", "postConfigure"} {
		if v, _ := attrs.str(k); strings.TrimSpace(v) != "" {
			return BuildFinding{}, false
		}
	}
	if hasAnyBuildTool(drv, attrs) {
		return BuildFinding{}, false
	}
	// stdenv's default buildPhase runs `make` when src ships a root Makefile, so the
	// derivation is NOT install-only: setting dontBuild would break it.
	if attrs.srcMakefile != "" {
		if dontBuild, _ := attrs.boolVal("dontBuild"); !dontBuild {
			return BuildFinding{}, false
		}
	}

	dontConfigure, _ := attrs.boolVal("dontConfigure")
	dontBuild, _ := attrs.boolVal("dontBuild")
	if dontConfigure && dontBuild {
		return BuildFinding{}, false
	}

	var missing []string
	fixKind := "dont_configure"
	if !dontConfigure {
		missing = append(missing, "dontConfigure")
		fixKind = "dont_configure"
	}
	if !dontBuild {
		missing = append(missing, "dontBuild")
		if dontConfigure {
			fixKind = "dont_build"
		}
	}

	msg := fmt.Sprintf("Install-only derivation %q is missing %s, running unnecessary stdenv phases", drv.ShortName(), strings.Join(missing, " and "))
	sugg := "Set dontConfigure = true; dontBuild = true; (and dontUnpack = true; if no src archive) to skip unused stdenv phases."
	ev := fmt.Sprintf("installPhase=present, build_tools=none, missing=[%s]", strings.Join(missing, ", "))
	return newFinding("BLD007", drv, attrs, impact, msg, sugg, ev, fixKind, nil), true
}

// --- Rule BLD008: Serial checkPhase on Critical Path ---

func checkBLD008(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}
	if doCheck, _ := attrs.boolVal("doCheck"); !doCheck {
		return BuildFinding{}, false
	}
	// buildRustPackage's cargoCheckHook already runs `cargo test` with
	// -j $NIX_BUILD_CORES (and the libtest harness is multi-threaded by default)
	// independently of enableParallelChecking.
	if isCargoVendoredRustDrv(attrs) {
		return BuildFinding{}, false
	}
	// Distinguish key-absent from explicit false (`enableParallelChecking = false`).
	if attrs.has("enableParallelChecking") {
		return BuildFinding{}, false
	}
	checkPhase, _ := attrs.str("checkPhase")
	if hasManualParallelFlag(checkPhase) {
		return BuildFinding{}, false
	}

	tool := detectParallelCheckSystem(drv, attrs)
	if tool == "" {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Derivation %q runs doCheck = true (%s) without enableParallelChecking", drv.ShortName(), tool)
	if impact > 0 {
		msg += fmt.Sprintf(" (blocks %d downstream derivations)", impact)
	}
	sugg := "Set enableParallelChecking = true; so test suites run across NIX_BUILD_CORES."
	ev := fmt.Sprintf("doCheck=1, test_system=%s, enableParallelChecking=unset, impact_drvs=%d", tool, impact)
	return newFinding("BLD008", drv, attrs, impact, msg, sugg, ev, "enable_parallel_checking", nil), true
}

// --- Rule BLD009: Heavyweight nativeBuildInputs Bloat ---

func checkBLD009(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) || isAggregateEnvDrv(drv, attrs) {
		return BuildFinding{}, false
	}

	var bloatedNative []string
	for _, key := range []string{"nativeBuildInputs", "nativeCheckInputs"} {
		for _, p := range attrs.listVal(key) {
			name := StoreBasename(p)
			if isBloatedNativeMetaPkg(strings.ToLower(name)) {
				bloatedNative = append(bloatedNative, name)
			}
		}
	}

	var misplacedBuild []string
	for _, p := range attrs.listVal("buildInputs") {
		name := StoreBasename(p)
		if isBuildOnlyToolPkg(strings.ToLower(name)) {
			misplacedBuild = append(misplacedBuild, name)
		}
	}

	if len(bloatedNative) == 0 && len(misplacedBuild) == 0 {
		return BuildFinding{}, false
	}

	bloatedNative = dedupSorted(bloatedNative)
	misplacedBuild = dedupSorted(misplacedBuild)

	var parts []string
	var suggParts []string
	if len(bloatedNative) > 0 {
		parts = append(parts, fmt.Sprintf("bloated nativeBuildInputs=[%s]", strings.Join(bloatedNative, ", ")))
		suggParts = append(suggParts, "replace full metapackages (python3Full/gitFull/texlive-combined-full/pandoc) with minimal variants (python3Minimal/gitMinimal/specific texlive scheme)")
	}
	if len(misplacedBuild) > 0 {
		parts = append(parts, fmt.Sprintf("build-only tools in buildInputs=[%s]", strings.Join(misplacedBuild, ", ")))
		suggParts = append(suggParts, "move build-only tools (cmake, pkg-config, meson, ninja, autoconf, automake) from buildInputs to nativeBuildInputs")
	}

	msg := fmt.Sprintf("Derivation %q has toolchain input bloat: %s", drv.ShortName(), strings.Join(parts, "; "))
	sugg := "Tighten build inputs: " + strings.Join(suggParts, "; ") + "."
	return newFinding("BLD009", drv, attrs, impact, msg, sugg, strings.Join(parts, "; "), "", nil), true
}

// --- Rule BLD010: Slow Single-Threaded Compression ---

var (
	reParallelComp = regexp.MustCompile(`(?i)\b(pigz|zstd|pzstd|pxz|pbzip2|lbzip2)\b|(?:\bxz\b[^\n;|&]*\s(?:-T|--threads))|(?:\btar\b[^\n;|&]*(?:-I|--use-compress-program)\s*['"]?(?:pigz|zstd|pzstd|pxz|pbzip2|lbzip2))`)
	reTarCompress  = regexp.MustCompile(`(?:^|[;&|(\s])tar\s+(?:-[a-zA-Z]*c[a-zA-Z]*[zjJ][a-zA-Z]*|-[a-zA-Z]*[zjJ][a-zA-Z]*c[a-zA-Z]*|c[a-zA-Z]*[zjJ][a-zA-Z]*|[zjJ][a-zA-Z]*c[a-zA-Z]*|--(?:gzip|bzip2|xz)\b)`)
	reGzipCmd      = regexp.MustCompile(`(?:^|[;&|(\s])(?:[^\s;|&]*\/)?(gzip|xz|bzip2)(?:\s|$)`)
	reDecompFlag   = regexp.MustCompile(`(?:\s|^)(?:-[a-zA-Z]*d[a-zA-Z]*|--decompress|--uncompress|--test|-t|--list|-l)(?:\s|$)`)
)

func checkBLD010(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}

	phaseKeys := []string{"buildCommand", "buildPhase", "installPhase", "postInstall", "unpackPhase", "distPhase"}
	var hits []string
	for _, k := range phaseKeys {
		script, _ := attrs.str(k)
		if strings.TrimSpace(script) == "" {
			continue
		}
		if reParallelComp.MatchString(script) {
			continue
		}
		for _, line := range strings.Split(script, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if reParallelComp.MatchString(trimmed) {
				continue
			}
			if reTarCompress.MatchString(trimmed) {
				hits = append(hits, fmt.Sprintf("%s: single-threaded tar compression", k))
				break
			}
			if m := reGzipCmd.FindStringSubmatchIndex(trimmed); m != nil {
				cmdName := trimmed[m[2]:m[3]]
				rest := trimmed[m[1]:]
				if reDecompFlag.MatchString(rest) {
					continue
				}
				hits = append(hits, fmt.Sprintf("%s: invokes %s", k, cmdName))
				break
			}
		}
	}
	if len(hits) == 0 {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Derivation %q performs single-threaded archive compression (%s)", drv.ShortName(), strings.Join(hits, "; "))
	sugg := "Use parallel compressors (pigz for gzip, xz -T0 or pxz for xz, pbzip2 for bzip2, or zstd -T0) to saturate build cores."
	return newFinding("BLD010", drv, attrs, impact, msg, sugg, strings.Join(hits, "; "), "", nil), true
}

// --- Rule BLD011: cmake Without ninja ---

func checkBLD011(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}
	lowerName := strings.ToLower(drv.ShortName())
	if matchesPkgPrefix(lowerName, "cmake") || matchesPkgPrefix(lowerName, "ninja") {
		return BuildFinding{}, false
	}
	// dontUseCmakeConfigure, or buildRustPackage (cargoDeps/cargoVendorDir) whose
	// cmake input only serves Cargo build.rs scripts: cmakeConfigurePhase never runs,
	// so the -GNinja generator choice is irrelevant unless a phase invokes cmake.
	dontCmake, _ := attrs.boolVal("dontUseCmakeConfigure")
	if dontCmake || isCargoVendoredRustDrv(attrs) {
		cfg, _ := attrs.str("configurePhase")
		bld, _ := attrs.str("buildPhase")
		if !containsWord(cfg, "cmake") && !containsWord(bld, "cmake") {
			return BuildFinding{}, false
		}
	}

	nativeInputs := attrs.listVal("nativeBuildInputs")
	hasCmake := false
	hasNinja := false
	for _, p := range nativeInputs {
		base := strings.ToLower(StoreBasename(p))
		if isCmakePkg(base) {
			hasCmake = true
		}
		if matchesPkgPrefix(base, "ninja") {
			hasNinja = true
		}
	}
	if !hasCmake || hasNinja {
		return BuildFinding{}, false
	}

	// Check if ninja is already in inputDrvs or explicitly chosen via cmakeFlags.
	for dep := range drv.InputDrvs {
		if matchesPkgPrefix(strings.ToLower(StoreBasename(dep)), "ninja") {
			return BuildFinding{}, false
		}
	}
	if cf, _ := attrs.str("cmakeFlags"); strings.Contains(cf, "Ninja") || strings.Contains(cf, "-GNinja") {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Derivation %q uses cmake in nativeBuildInputs without ninja, falling back to slower GNU Make", drv.ShortName())
	sugg := "Add ninja to nativeBuildInputs (the Nixpkgs cmake setup hook automatically selects -GNinja when ninja is present)."
	ev := "nativeBuildInputs contains cmake, missing ninja"
	return newFinding("BLD011", drv, attrs, impact, msg, sugg, ev, "add_ninja", nil), true
}

// --- Rule BLD012: Go Build Plan Inefficiency ---

func checkBLD012(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}
	lowerName := strings.ToLower(drv.ShortName())
	if matchesPkgPrefix(lowerName, "go") || strings.HasSuffix(lowerName, "-go-modules") {
		return BuildFinding{}, false
	}
	if !isGoModuleDrv(drv, attrs) {
		return BuildFinding{}, false
	}

	var issues []string
	var suggs []string

	subPkgs := attrs.listVal("subPackages")
	if len(subPkgs) == 0 {
		issues = append(issues, "subPackages unset (builds entire module ./...)")
		suggs = append(suggs, "set subPackages = [ \"cmd/...\" ] to compile only required binaries")
	}

	cgoVal, cgoPresent := attrs.str("CGO_ENABLED")
	cgoDisabled := cgoPresent && strings.TrimSpace(cgoVal) == "0"
	if !cgoDisabled && len(attrs.listVal("buildInputs")) == 0 && !hasInputMatching(drv, attrs, "pkg-config") && !hasInputMatching(drv, attrs, "pkgconf") {
		issues = append(issues, "CGO_ENABLED not set to 0 despite no C libraries in buildInputs")
		suggs = append(suggs, "set env.CGO_ENABLED = 0 (or CGO_ENABLED = 0) to skip the C compiler/linker")
	}

	if len(issues) == 0 {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Go derivation %q has build-plan inefficiencies: %s", drv.ShortName(), strings.Join(issues, "; "))
	sugg := "Optimize buildGoModule: " + strings.Join(suggs, "; ") + "."
	return newFinding("BLD012", drv, attrs, impact, msg, sugg, strings.Join(issues, "; "), "", nil), true
}

// --- Rule BLD013: Rust Build Plan Inefficiency ---

func checkBLD013(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) {
		return BuildFinding{}, false
	}
	lowerName := strings.ToLower(drv.ShortName())
	if matchesPkgPrefix(lowerName, "rustc") || matchesPkgPrefix(lowerName, "cargo") || strings.Contains(lowerName, "-vendor") {
		return BuildFinding{}, false
	}
	if !isRustBuildDrv(drv, attrs) {
		return BuildFinding{}, false
	}

	var issues []string
	var suggs []string

	if lto, ok := attrs.str("CARGO_PROFILE_RELEASE_LTO"); ok {
		l := strings.ToLower(strings.TrimSpace(lto))
		if l == "true" || l == "fat" || l == "1" {
			issues = append(issues, fmt.Sprintf("CARGO_PROFILE_RELEASE_LTO=%s (slow serial full LTO)", lto))
			suggs = append(suggs, "prefer thin LTO (CARGO_PROFILE_RELEASE_LTO = \"thin\") or disable LTO for fast iterative builds")
		}
	}
	if cgu, ok := attrs.str("CARGO_PROFILE_RELEASE_CODEGEN_UNITS"); ok && strings.TrimSpace(cgu) == "1" {
		issues = append(issues, "CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1 (disables parallel rustc codegen)")
		suggs = append(suggs, "avoid codegen-units=1 unless benchmarking final release binaries")
	}
	if dbg, ok := attrs.str("CARGO_PROFILE_RELEASE_DEBUG"); ok {
		d := strings.ToLower(strings.TrimSpace(dbg))
		if d == "true" || d == "2" || d == "full" || d == "1" {
			issues = append(issues, fmt.Sprintf("CARGO_PROFILE_RELEASE_DEBUG=%s (heavy release debuginfo)", dbg))
			suggs = append(suggs, "disable release debug symbols (CARGO_PROFILE_RELEASE_DEBUG = false) to cut link time and memory")
		}
	}
	if rf, ok := attrs.str("RUSTFLAGS"); ok {
		if strings.Contains(rf, "lto=fat") || strings.Contains(rf, "lto=yes") || strings.Contains(rf, "codegen-units=1") {
			issues = append(issues, "RUSTFLAGS enables full LTO or codegen-units=1")
			suggs = append(suggs, "remove fat LTO / codegen-units=1 from RUSTFLAGS for parallel codegen")
		}
	}

	hasCargoDeps := attrs.has("cargoDeps") || attrs.has("cargoVendorDir") || attrs.has("cargoArtifacts")
	if !hasCargoDeps {
		issues = append(issues, "missing cargoDeps/cargoVendorDir separation")
		suggs = append(suggs, "separate Cargo crate vendoring/dependencies with cargoDeps (buildRustPackage) or crane buildDepsOnly")
	}

	if len(issues) == 0 {
		return BuildFinding{}, false
	}

	msg := fmt.Sprintf("Rust derivation %q has build-plan inefficiencies: %s", drv.ShortName(), strings.Join(issues, "; "))
	sugg := "Optimize Rust build: " + strings.Join(suggs, "; ") + "."
	return newFinding("BLD013", drv, attrs, impact, msg, sugg, strings.Join(issues, "; "), "", nil), true
}

// --- Rule BLD014: Monolithic Multi-Toolchain Derivation ---

func checkBLD014(drv *Derivation, attrs *drvAttrs, impact int) (BuildFinding, bool) {
	if drv.IsFixedOutput() || isBuiltinBuilder(drv) || isAggregateEnvDrv(drv, attrs) {
		return BuildFinding{}, false
	}

	families := make(map[string]bool)
	inspectPath := func(p string) {
		base := strings.ToLower(StoreBasename(p))
		if fam := classifyToolchainFamily(base); fam != "" {
			families[fam] = true
		}
	}

	for _, key := range []string{"nativeBuildInputs", "buildInputs", "propagatedBuildInputs"} {
		for _, p := range attrs.listVal(key) {
			inspectPath(p)
		}
	}
	for dep := range drv.InputDrvs {
		inspectPath(dep)
	}

	if len(families) < 3 {
		return BuildFinding{}, false
	}

	list := make([]string, 0, len(families))
	for f := range families {
		list = append(list, f)
	}
	sort.Strings(list)

	msg := fmt.Sprintf("Monolithic derivation %q pulls %d heavy language toolchains (%s) into one build unit",
		drv.ShortName(), len(list), strings.Join(list, ", "))
	sugg := "Split independent language components (e.g. frontend assets, Go/Rust backend, Python tooling) into separate cached derivations so edits in one stack do not rebuild the others."
	ev := fmt.Sprintf("toolchains=[%s] (%d families)", strings.Join(list, ", "), len(list))
	return newFinding("BLD014", drv, attrs, impact, msg, sugg, ev, "", nil), true
}

// --- Classification & Package Matching Helpers ---

func isBuiltinBuilder(d *Derivation) bool {
	return strings.HasPrefix(d.Builder, "builtin:")
}

func isToolchainMetaDrv(d *Derivation) bool {
	name := strings.ToLower(d.ShortName())
	for _, pat := range []string{
		"stdenv", "bootstrap-", "cc-wrapper", "binutils-wrapper", "gcc-wrapper", "clang-wrapper",
		"-setup-hook", "-hook", "nix-shell", "devshell",
	} {
		if strings.Contains(name, pat) {
			return true
		}
	}
	return false
}

func isAggregateEnvDrv(d *Derivation, attrs *drvAttrs) bool {
	name := strings.ToLower(d.ShortName())
	for _, pat := range []string{"devshell", "nix-shell", "system-path", "nixos-system", "home-manager-path", "user-environment", "buildenv"} {
		if strings.Contains(name, pat) {
			return true
		}
	}
	if attrs.has("paths") && (attrs.has("pathsToLink") || strings.Contains(name, "symlink") || strings.Contains(name, "env")) {
		return true
	}
	if bc, _ := attrs.str("buildCommand"); strings.Contains(bc, "lndir") || strings.Contains(bc, "buildEnv") {
		return true
	}
	return false
}

func isTrivialDrv(d *Derivation, attrs *drvAttrs) bool {
	if isTrivialGlueDrv(d, attrs) {
		return true
	}
	name := strings.ToLower(d.ShortName())
	if strings.HasSuffix(name, ".sh") || strings.HasSuffix(name, ".txt") || strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".conf") {
		if len(d.InputDrvs) <= 3 {
			return true
		}
	}
	return false
}

func isTrivialGlueDrv(d *Derivation, attrs *drvAttrs) bool {
	if isToolchainMetaDrv(d) {
		return false
	}
	if isHeavyBuildDrv(d, attrs) {
		return false
	}
	// writeShellApplication runs ShellCheck in checkPhase: a real lint build step
	// (and a ShellCheck input closure), not a millisecond writeText copy.
	if runsShellcheck(d, attrs) {
		return false
	}
	// Check for writeText / symlinkJoin / tiny passAsFile / tiny runCommand wrapper.
	paf, _ := attrs.str("passAsFile")
	if attrs.has("text") && (attrs.has("destination") || strings.Contains(paf, "text")) {
		return true
	}
	if attrs.has("paths") && attrs.has("buildCommand") {
		return true
	}
	bc, hasBC := attrs.str("buildCommand")
	if hasBC && strings.TrimSpace(bc) != "" && len(bc) <= 2048 {
		// Ensure it doesn't invoke compilers or build tools.
		if !hasAnyBuildTool(d, attrs) && !scriptInvokesCompiler(bc) {
			if len(attrs.listVal("nativeBuildInputs")) == 0 && len(attrs.listVal("buildInputs")) == 0 {
				return true
			}
		}
	}
	if paf, ok := attrs.str("passAsFile"); ok && paf != "" && len(d.InputDrvs) <= 3 && !hasAnyBuildTool(d, attrs) {
		if bc, _ := attrs.str("buildCommand"); len(bc) <= 2048 && !scriptInvokesCompiler(bc) {
			return true
		}
	}
	return false
}

// runsShellcheck reports whether the derivation lints a script with ShellCheck
// (writeShellApplication's default checkPhase), either via a phase script or a
// ShellCheck input derivation.
func runsShellcheck(d *Derivation, attrs *drvAttrs) bool {
	for _, k := range []string{"checkPhase", "buildCommand", "installCheckPhase"} {
		if s, _ := attrs.str(k); containsWord(strings.ToLower(s), "shellcheck") {
			return true
		}
	}
	for dep := range d.InputDrvs {
		if matchesPkgPrefix(strings.ToLower(StoreBasename(dep)), "shellcheck") {
			return true
		}
	}
	return false
}

// isCargoVendoredRustDrv reports whether the derivation is a buildRustPackage-style
// build with vendored crates (cargoDeps / cargoVendorDir), whose cargo build/check
// hooks parallelise via $NIX_BUILD_CORES and skip cmakeConfigurePhase.
func isCargoVendoredRustDrv(attrs *drvAttrs) bool {
	return attrs.has("cargoDeps") || attrs.has("cargoVendorDir")
}

// usesNoCCStdenv reports whether the derivation's stdenv is stdenvNoCC
// (`stdenv-linux-no-cc`, `stdenv-darwin-nocc`, ...).
func usesNoCCStdenv(attrs *drvAttrs) bool {
	stdenvPath, ok := attrs.str("stdenv")
	if !ok || stdenvPath == "" {
		return false
	}
	lower := strings.ToLower(StoreBasename(stdenvPath))
	return strings.Contains(lower, "no-cc") || strings.Contains(lower, "nocc")
}

func isHeavyBuildDrv(d *Derivation, attrs *drvAttrs) bool {
	if dontBuild, _ := attrs.boolVal("dontBuild"); dontBuild {
		return false
	}
	if attrs.has("cargoDeps") || attrs.has("cargoHash") || attrs.has("vendorHash") || attrs.has("goModules") {
		return true
	}
	for _, p := range attrs.listVal("nativeBuildInputs") {
		base := strings.ToLower(StoreBasename(p))
		if isHeavyCompilerOrBuilderPkg(base) {
			return true
		}
	}
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		if isHeavyCompilerOrBuilderPkg(base) {
			return true
		}
	}
	bp, _ := attrs.str("buildPhase")
	bc, _ := attrs.str("buildCommand")
	if scriptInvokesCompiler(bp) || scriptInvokesCompiler(bc) {
		return true
	}
	return false
}

func isHeavyCompilerOrBuilderPkg(base string) bool {
	for _, pkg := range []string{
		"cmake", "meson", "ninja", "cargo", "rustc", "ghc", "go", "llvm", "clang", "gcc",
		"autoconf", "automake", "bazel", "scons", "qmake", "zig", "dotnet-sdk", "maven", "gradle", "sbt",
	} {
		if pkg == "cmake" && isCmakePkg(base) {
			return true
		}
		if matchesPkgPrefix(base, pkg) {
			return true
		}
	}
	return false
}

func isHeavyDevToolPkg(base string) bool {
	for _, pkg := range []string{
		"gcc", "clang", "llvm", "rustc", "cargo", "ghc", "cmake", "meson", "ninja",
		"pkg-config", "pkgconf", "autoconf", "automake", "binutils", "gdb", "go",
		"openjdk", "jdk", "nodejs", "zig",
	} {
		if pkg == "cmake" && isCmakePkg(base) {
			return true
		}
		if matchesPkgPrefix(base, pkg) {
			return true
		}
	}
	return false
}

func isBloatedNativeMetaPkg(base string) bool {
	if strings.Contains(base, "texlive") && strings.Contains(base, "full") {
		return true
	}
	if strings.Contains(base, "python3full") || strings.Contains(base, "python3-full") || strings.Contains(base, "python-full") {
		return true
	}
	if strings.Contains(base, "gitfull") || strings.Contains(base, "git-full") || strings.HasPrefix(base, "git-with-svn") {
		return true
	}
	if matchesPkgPrefix(base, "pandoc") || matchesPkgPrefix(base, "pandoc-cli") {
		return true
	}
	return false
}

func isBuildOnlyToolPkg(base string) bool {
	if isCmakePkg(base) {
		return true
	}
	for _, pkg := range []string{
		"pkg-config", "pkgconf", "meson", "ninja", "autoconf", "automake",
		"bison", "flex", "nasm", "yasm", "make-wrapper", "make-shell-wrapper-hook",
		"make-binary-wrapper-hook", "auto-patchelf-hook",
	} {
		if matchesPkgPrefix(base, pkg) {
			return true
		}
	}
	return false
}

func isCmakePkg(base string) bool {
	if base == "cmake" || base == "cmake-minimal" {
		return true
	}
	if strings.HasPrefix(base, "cmake-minimal-") {
		return true
	}
	return matchesVersionedPkg(base, "cmake")
}

// matchesPkgPrefix checks whether a lowercased store basename represents package pkg
// (exact match, versioned `<pkg>-<digit>...`, `<pkg>_<digit>...`, or `<pkg>-wrapper...`).
func matchesPkgPrefix(base, pkg string) bool {
	if base == pkg {
		return true
	}
	if matchesVersionedPkg(base, pkg) {
		return true
	}
	if strings.HasPrefix(base, pkg+"-wrapper") || strings.HasPrefix(base, pkg+"-unwrapped") || strings.HasPrefix(base, pkg+"-minimal") {
		return true
	}
	if strings.HasPrefix(base, pkg+"_") && len(base) > len(pkg)+1 {
		c := base[len(pkg)+1]
		if c >= '0' && c <= '9' {
			return true
		}
	}
	return false
}

func matchesVersionedPkg(base, pkg string) bool {
	if !strings.HasPrefix(base, pkg+"-") {
		return false
	}
	rest := base[len(pkg)+1:]
	if rest == "" {
		return false
	}
	return rest[0] >= '0' && rest[0] <= '9'
}

func usesFullCCStdenv(d *Derivation, attrs *drvAttrs) bool {
	if stdenvPath, ok := attrs.str("stdenv"); ok && stdenvPath != "" {
		lower := strings.ToLower(StoreBasename(stdenvPath))
		if strings.Contains(lower, "no-cc") || strings.Contains(lower, "nocc") {
			return false
		}
		if strings.Contains(lower, "stdenv") {
			return true
		}
	}
	hasNoCC := false
	hasFull := false
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		if strings.Contains(base, "no-cc") || strings.Contains(base, "nocc") {
			hasNoCC = true
			continue
		}
		if strings.Contains(base, "stdenv") || matchesPkgPrefix(base, "gcc") || matchesPkgPrefix(base, "clang") || strings.Contains(base, "cc-wrapper") {
			hasFull = true
		}
	}
	return hasFull && !hasNoCC
}

func hasCompilerOrCompiledToolUsage(d *Derivation, attrs *drvAttrs) bool {
	for _, k := range []string{"configurePhase", "buildPhase", "installPhase", "buildCommand", "preBuild", "postBuild"} {
		if s, _ := attrs.str(k); scriptInvokesCompiler(s) {
			return true
		}
	}
	for _, key := range []string{"nativeBuildInputs", "buildInputs"} {
		for _, p := range attrs.listVal(key) {
			base := strings.ToLower(StoreBasename(p))
			if isCompiledToolchainPkg(base) {
				return true
			}
		}
	}
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		if strings.Contains(base, "stdenv") || matchesPkgPrefix(base, "gcc") || matchesPkgPrefix(base, "clang") || strings.Contains(base, "cc-wrapper") {
			continue
		}
		if isCompiledToolchainPkg(base) {
			return true
		}
	}
	return false
}

func isCompiledToolchainPkg(base string) bool {
	if isCmakePkg(base) {
		return true
	}
	for _, pkg := range []string{"meson", "cargo", "rustc", "go", "ghc", "autoconf", "automake", "nasm", "yasm", "cython", "swig", "bison", "flex", "zig"} {
		if matchesPkgPrefix(base, pkg) {
			return true
		}
	}
	return false
}

func hasAnyBuildTool(d *Derivation, attrs *drvAttrs) bool {
	if attrs.has("cargoDeps") || attrs.has("vendorHash") || attrs.has("goModules") {
		return true
	}
	for _, p := range attrs.listVal("nativeBuildInputs") {
		base := strings.ToLower(StoreBasename(p))
		if isHeavyCompilerOrBuilderPkg(base) || matchesPkgPrefix(base, "gnumake") || matchesPkgPrefix(base, "python3") || matchesPkgPrefix(base, "nodejs") {
			return true
		}
	}
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		if strings.Contains(base, "stdenv") || matchesPkgPrefix(base, "bash") || matchesPkgPrefix(base, "coreutils") {
			continue
		}
		if isCompiledToolchainPkg(base) || matchesPkgPrefix(base, "gnumake") {
			return true
		}
	}
	return false
}

var reCompilerInvoke = regexp.MustCompile(`(?m)(?:^|[;&|(\s])(?:\$CC|\$\{CC\}|\$CXX|\$\{CXX\}|gcc|g\+\+|clang|clang\+\+|c\+\+|cc|cmake|meson|cargo|rustc|go\s+build|cgo|make|ninja)(?:$|[;&|)\s])`)

func scriptInvokesCompiler(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	return reCompilerInvoke.MatchString(s)
}

var reParallelFlag = regexp.MustCompile(`(?:^|\s)(?:-j\s*(?:\$\{?NIX_BUILD_CORES\}?|\d+)|--jobs(?:=|\s)|-n\s+auto)`)

func hasManualParallelFlag(script string) bool {
	return reParallelFlag.MatchString(script)
}

func detectParallelBuildSystem(d *Derivation, attrs *drvAttrs) string {
	for _, p := range attrs.listVal("nativeBuildInputs") {
		base := strings.ToLower(StoreBasename(p))
		switch {
		case isCmakePkg(base):
			return "cmake"
		case matchesPkgPrefix(base, "meson"):
			return "meson"
		case matchesPkgPrefix(base, "autoconf") || matchesPkgPrefix(base, "automake") || strings.Contains(base, "autoreconf"):
			return "autoconf"
		case matchesPkgPrefix(base, "gnumake"):
			return "make"
		}
	}
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		switch {
		case isCmakePkg(base):
			return "cmake"
		case matchesPkgPrefix(base, "meson"):
			return "meson"
		case matchesPkgPrefix(base, "autoconf") || matchesPkgPrefix(base, "automake") || strings.Contains(base, "autoreconf"):
			return "autoconf"
		}
	}
	bp, _ := attrs.str("buildPhase")
	cp, _ := attrs.str("configurePhase")
	switch {
	case containsWord(bp, "cmake") || containsWord(cp, "cmake"):
		return "cmake"
	case containsWord(bp, "meson") || containsWord(cp, "meson"):
		return "meson"
	case containsWord(bp, "make"):
		return "make"
	}
	if mf, _ := attrs.str("makeFlags"); strings.TrimSpace(mf) != "" {
		return "make"
	}
	if cf, _ := attrs.str("configureFlags"); strings.TrimSpace(cf) != "" && usesFullCCStdenv(d, attrs) {
		return "make/configure"
	}
	return ""
}

// implicitMakefileBuild reports whether a plain `stdenv.mkDerivation` derivation will run
// GNU make through stdenv's default buildPhase because its readable `src` directory ships a
// root Makefile (gnumake is part of stdenv, so it never shows up in nativeBuildInputs).
func implicitMakefileBuild(d *Derivation, attrs *drvAttrs) bool {
	if attrs.srcMakefile == "" {
		return false
	}
	if stdenvPath, ok := attrs.str("stdenv"); !ok || stdenvPath == "" {
		return false
	}
	// A custom buildPhase / buildCommand / explicit phases list bypasses the default `make`.
	for _, k := range []string{"buildPhase", "buildCommand", "phases"} {
		if v, _ := attrs.str(k); strings.TrimSpace(v) != "" {
			return false
		}
	}
	if dontBuild, _ := attrs.boolVal("dontBuild"); dontBuild {
		return false
	}
	// Language ecosystems install their own buildPhase hooks.
	if attrs.has("cargoDeps") || attrs.has("vendorHash") || attrs.has("goModules") || isGoModuleDrv(d, attrs) || isRustBuildDrv(d, attrs) {
		return false
	}
	for _, p := range attrs.listVal("nativeBuildInputs") {
		base := strings.ToLower(StoreBasename(p))
		if strings.Contains(base, "hook") && strings.Contains(base, "build") {
			return false
		}
		for _, pkg := range []string{"ninja", "scons", "waf", "bazel", "zig", "dune", "cargo", "go", "python3", "nodejs", "meson", "cmake"} {
			if matchesPkgPrefix(base, pkg) {
				return false
			}
		}
	}
	return true
}

func detectParallelCheckSystem(d *Derivation, attrs *drvAttrs) string {
	for _, key := range []string{"nativeBuildInputs", "nativeCheckInputs", "checkInputs"} {
		for _, p := range attrs.listVal(key) {
			base := strings.ToLower(StoreBasename(p))
			switch {
			case isCmakePkg(base):
				return "cmake"
			case matchesPkgPrefix(base, "meson"):
				return "meson"
			case matchesPkgPrefix(base, "cargo"):
				return "cargo"
			case strings.Contains(base, "pytest"):
				return "pytest"
			case matchesPkgPrefix(base, "autoconf") || matchesPkgPrefix(base, "automake") || matchesPkgPrefix(base, "gnumake"):
				return "make"
			}
		}
	}
	for dep := range d.InputDrvs {
		base := strings.ToLower(StoreBasename(dep))
		switch {
		case isCmakePkg(base):
			return "cmake"
		case matchesPkgPrefix(base, "meson"):
			return "meson"
		case matchesPkgPrefix(base, "cargo"):
			return "cargo"
		case strings.Contains(base, "pytest"):
			return "pytest"
		case matchesPkgPrefix(base, "autoconf") || matchesPkgPrefix(base, "automake"):
			return "make"
		}
	}
	if attrs.has("cargoDeps") {
		return "cargo"
	}
	cp, _ := attrs.str("checkPhase")
	bp, _ := attrs.str("buildPhase")
	switch {
	case containsWord(cp, "pytest"):
		return "pytest"
	case containsWord(cp, "cargo"):
		return "cargo"
	case containsWord(cp, "ctest") || containsWord(cp, "cmake"):
		return "cmake"
	case containsWord(cp, "meson"):
		return "meson"
	case containsWord(cp, "make") || containsWord(bp, "make"):
		return "make"
	}
	if usesFullCCStdenv(d, attrs) && (attrs.has("configureFlags") || attrs.has("makeFlags")) {
		return "make"
	}
	return ""
}

func isGoModuleDrv(d *Derivation, attrs *drvAttrs) bool {
	if attrs.has("vendorHash") || attrs.has("goModules") || attrs.has("proxyVendor") {
		return true
	}
	if hasInputMatching(d, attrs, "go") {
		if attrs.has("subPackages") || attrs.has("CGO_ENABLED") || attrs.has("ldflags") {
			return true
		}
		if bp, _ := attrs.str("buildPhase"); strings.Contains(bp, "go build") || strings.Contains(bp, "go install") {
			return true
		}
	}
	return false
}

func isRustBuildDrv(d *Derivation, attrs *drvAttrs) bool {
	if attrs.has("cargoDeps") || attrs.has("cargoHash") || attrs.has("cargoVendorDir") || attrs.has("cargoBuildType") {
		return true
	}
	if hasInputMatching(d, attrs, "cargo") || hasInputMatching(d, attrs, "rustc") {
		if bp, _ := attrs.str("buildPhase"); strings.Contains(bp, "cargo ") {
			return true
		}
	}
	return false
}

func hasInputMatching(d *Derivation, attrs *drvAttrs, pkg string) bool {
	for _, key := range []string{"nativeBuildInputs", "buildInputs"} {
		for _, p := range attrs.listVal(key) {
			if matchesPkgPrefix(strings.ToLower(StoreBasename(p)), pkg) {
				return true
			}
		}
	}
	for dep := range d.InputDrvs {
		if matchesPkgPrefix(strings.ToLower(StoreBasename(dep)), pkg) {
			return true
		}
	}
	return false
}

func classifyToolchainFamily(base string) string {
	switch {
	case matchesPkgPrefix(base, "nodejs") || matchesPkgPrefix(base, "bun") || matchesPkgPrefix(base, "deno"):
		return "nodejs"
	case matchesPkgPrefix(base, "rustc") || matchesPkgPrefix(base, "cargo"):
		return "rust"
	case matchesPkgPrefix(base, "go"):
		return "go"
	case matchesPkgPrefix(base, "python3") || matchesPkgPrefix(base, "python2") || matchesPkgPrefix(base, "pypy"):
		return "python"
	case matchesPkgPrefix(base, "openjdk") || matchesPkgPrefix(base, "jdk") || matchesPkgPrefix(base, "temurin") || matchesPkgPrefix(base, "graalvm"):
		return "jdk"
	case matchesPkgPrefix(base, "ghc") || matchesPkgPrefix(base, "cabal-install"):
		return "ghc"
	case matchesPkgPrefix(base, "dotnet-sdk"):
		return "dotnet"
	case matchesPkgPrefix(base, "ruby"):
		return "ruby"
	case matchesPkgPrefix(base, "zig"):
		return "zig"
	case matchesPkgPrefix(base, "ocaml"):
		return "ocaml"
	case matchesPkgPrefix(base, "erlang") || matchesPkgPrefix(base, "elixir"):
		return "beam"
	default:
		return ""
	}
}

func containsWord(s, word string) bool {
	if s == "" || word == "" {
		return false
	}
	idx := 0
	for {
		pos := strings.Index(s[idx:], word)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(word)
		leftOK := start == 0 || !isIdentByte(s[start-1])
		rightOK := end == len(s) || !isIdentByte(s[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// --- Report Formatters ---

// FormatPlanAuditJSON serializes PlanAuditReport as indented JSON using internal/report.MarshalJSON.
func FormatPlanAuditJSON(rep *PlanAuditReport) (string, error) {
	if rep == nil {
		return "{}\n", nil
	}
	return report.MarshalJSON(rep)
}

// FormatPlanAuditLLM renders a concise, token-efficient Markdown build-plan audit report.
func FormatPlanAuditLLM(rep *PlanAuditReport) string {
	if rep == nil {
		return "# Nix Build-Plan Audit Report\n\nNo audit data.\n"
	}
	var b strings.Builder
	b.WriteString("# Nix Build-Plan Audit Report\n\n")
	fmt.Fprintf(&b, "- **Derivations Audited**: %d / %d\n", rep.AuditedDrvs, rep.TotalDrvs)
	fmt.Fprintf(&b, "- **Findings**: %d total (%d auto-fixable)\n", rep.TotalFindings, rep.AutoFixable)

	if len(rep.BySeverity) > 0 {
		var sevParts []string
		for _, sev := range []string{"error", "warning", "info"} {
			if n := rep.BySeverity[sev]; n > 0 {
				sevParts = append(sevParts, fmt.Sprintf("%s: %d", sev, n))
			}
		}
		if len(sevParts) > 0 {
			fmt.Fprintf(&b, "- **By Severity**: %s\n", strings.Join(sevParts, ", "))
		}
	}
	if len(rep.ByRule) > 0 {
		rules := make([]string, 0, len(rep.ByRule))
		for r := range rep.ByRule {
			rules = append(rules, r)
		}
		sort.Strings(rules)
		ruleParts := make([]string, 0, len(rules))
		for _, r := range rules {
			ruleParts = append(ruleParts, fmt.Sprintf("`%s`: %d", r, rep.ByRule[r]))
		}
		fmt.Fprintf(&b, "- **By Rule**: %s\n", strings.Join(ruleParts, ", "))
	}
	b.WriteString("\n")

	if len(rep.Findings) == 0 {
		b.WriteString("No build-plan inefficiencies detected.\n")
		return b.String()
	}

	if len(rep.Findings) < rep.TotalFindings {
		fmt.Fprintf(&b, "## Top %d of %d Findings\n\n", len(rep.Findings), rep.TotalFindings)
	} else {
		b.WriteString("## Findings\n\n")
	}

	b.WriteString("| Rule | Severity | Category | Derivation | Impact | Auto-Fix | Summary |\n")
	b.WriteString("| --- | --- | --- | --- | ---: | --- | --- |\n")
	for _, f := range rep.Findings {
		fix := "no"
		if f.AutoFixable {
			fix = "`" + f.FixKind + "`"
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | `%s` | %d | %s | %s |\n",
			f.RuleID, f.Severity, f.Category, escapeMarkdownCell(f.DrvName),
			f.ImpactDrvs, fix, escapeMarkdownCell(f.Message))
	}
	b.WriteString("\n## Recommendations\n\n")
	for i, f := range rep.Findings {
		fmt.Fprintf(&b, "%d. **[%s %s] `%s`**", i+1, strings.ToUpper(f.Severity), f.RuleID, f.DrvName)
		if f.Evidence != "" {
			fmt.Fprintf(&b, " (`%s`)", escapeMarkdownCell(f.Evidence))
		}
		fmt.Fprintf(&b, " — %s\n", f.Suggestion)
	}
	return b.String()
}
